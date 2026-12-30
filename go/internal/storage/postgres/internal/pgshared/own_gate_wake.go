// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/metric"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SQLStringList renders compile-time constant names as a SQL literal list. It
// is only for constants owned by this repository, never input.
func SQLStringList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "'"+strings.ReplaceAll(value, "'", "''")+"'")
	}
	return strings.Join(quoted, ", ")
}

// OwnGateConsumerDomainStrings renders crossrepo.OwnGateConsumerDomains.
func OwnGateConsumerDomainStrings() []string {
	domains := crossrepo.OwnGateConsumerDomains[reducercontract.Domain]()
	out := make([]string, 0, len(domains))
	for _, domain := range domains {
		out = append(out, string(domain))
	}
	return out
}

// OwnGateCountingClasses is every own-gate counting class: the consumers
// dead-lettered because their producer was dead-lettered or missing. An
// activation satisfies the wait of both, so the wake reopens both.
func OwnGateCountingClasses() []string {
	return append(crossrepo.ProducerDeadLetteredFailureClasses(), crossrepo.ProducerMissingFailureClasses()...)
}

// WakeProducerTerminalConsumersSQL reopens the own-gate consumers of one scope
// generation that dead-lettered in an own-gate counting class
// (ownGateCountingClasses) once its relationship generation is active
// (#7597). It runs inside every activation transaction (after the
// generation write, which the EXISTS then sees) and after a consumer's own
// producer-terminal dead letter. The scan uses fact_work_items_scope_generation_idx
// (scope_id, generation_id, status) and touches zero rows in the common case.
// Dead-lettered rows are locked SKIP LOCKED: their only other writers reopen
// or retire them (recovery and admin replay, the claim-time supersede sweep, a
// concurrent wake), so the wake never waits on them. $1 timestamp, $2 scope,
// $3 generation.
var WakeProducerTerminalConsumersSQL = `
UPDATE fact_work_items
SET ` + ActivationWakeSetClause + `
WHERE status = 'dead_letter'
  AND work_item_id IN (
    SELECT consumer.work_item_id
    FROM fact_work_items AS consumer
    WHERE consumer.scope_id = $2
      AND consumer.generation_id = $3
      AND consumer.stage = 'reducer'
      AND consumer.status = 'dead_letter'
      AND consumer.failure_class IN (` + SQLStringList(OwnGateCountingClasses()) + `)
      AND EXISTS (
        SELECT 1 FROM relationship_generations AS rg
        WHERE rg.generation_id = $3 AND rg.scope = $2 AND rg.status = 'active'
      )
    ORDER BY consumer.work_item_id COLLATE "C"
    FOR UPDATE OF consumer SKIP LOCKED
  )
`

// ActivationWakeSetClause is the SET list of the #7597 consumer wake: the
// recovery replay reset list (replayFailedWorkItemsTemplate, kept in lockstep
// by TestActivationWakeSetClauseMatchesReplayReset), reopened_at included, so
// a woken consumer keeps its retry evidence and its elapsed-time readiness
// bounds start a fresh window. $1 is the wake timestamp. It carries the
// shared replay allowance fragment, never a copy, so a woken reducer row gets
// a new row's retries (#11184) without lowering attempt_count, the claim
// fence. The fragment is the last assignment, after the requeue reason the
// #9320 source guard reads past.
const ActivationWakeSetClause = `status = 'pending',
        attempt_count = GREATEST(attempt_count, 1),
        container_image_identity_v2_authorized_status = CASE
            WHEN container_image_identity_v2_required THEN 'pending'
            ELSE ''
        END,
        container_image_identity_v3_authorized_status = CASE
            WHEN container_image_identity_v3_required THEN 'pending'
            ELSE ''
        END,
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = $1,
        next_attempt_at = NULL,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        updated_at = $1,
        reopened_at = $1,
        last_requeue_reason = 'producer_activation_settle',
        ` + queuestore.ReplayRetryAllowanceAssignments

// RecordOwnGateWake counts one wake statement on
// eshu_dp_reducer_own_gate_wake_total (#7597). Nil instruments are a no-op.
func RecordOwnGateWake(ctx context.Context, instruments *telemetry.Instruments, site, outcome string) {
	if instruments == nil || instruments.ReducerOwnGateWake == nil {
		return
	}
	instruments.ReducerOwnGateWake.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrOwnGateWakeSite(site), telemetry.AttrOutcome(outcome),
	))
}

// WakeOutcome maps a wake statement's affected rows to its outcome label.
func WakeOutcome(reopened int64) string {
	if reopened > 0 {
		return telemetry.OwnGateWakeOutcomeReopened
	}
	return telemetry.OwnGateWakeOutcomeNoop
}
