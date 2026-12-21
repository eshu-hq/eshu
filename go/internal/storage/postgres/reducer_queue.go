// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres //nolint:filelength // 637 lines: the #10565 funnel gate column and its scan wiring stay next to the claim statement they describe; #11228 adds one line for the backstop-exit probe hook; #11159/#11173 keep the four fail/retry statements beside the queue they serve.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	reducerEnqueueBatchSize  = 500
	columnsPerReducerEnqueue = 8
)

const enqueueReducerBatchCTEPrefix = `WITH ordered_scopes AS MATERIALIZED (
    SELECT s.scope_id FROM unnest( $%d::text[] ) AS s(scope_id) ORDER BY s.scope_id COLLATE "C"
),
enqueue_scope_fence AS MATERIALIZED (
    SELECT pg_advisory_xact_lock_shared(hashtext('` + lockstore.ReducerWorkItemScopeFenceLockNamespace + `'), hashtext(ordered_scopes.scope_id))
    FROM ordered_scopes
)
`

const enqueueReducerBatchPrefix = `INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    conflict_domain, conflict_key,
    attempt_count, lease_owner, claim_until, visible_at, last_attempt_at,
    next_attempt_at, failure_class, failure_message, failure_details,
    payload, created_at, updated_at
)
SELECT v.*
FROM (VALUES `

const enqueueReducerBatchSuffix = `) AS v(
    work_item_id, scope_id, generation_id, stage, domain, status,
    conflict_domain, conflict_key,
    attempt_count, lease_owner, claim_until, visible_at, last_attempt_at,
    next_attempt_at, failure_class, failure_message, failure_details,
    payload, created_at, updated_at
)
WHERE (SELECT count(*) FROM enqueue_scope_fence) >= 0
ON CONFLICT (work_item_id) DO NOTHING
`

// failSafeReopenPredSQL renders the #11159 Option C safe-reopen predicate for
// a fail UPDATE: the row carries replay debt (the pre-UPDATE flag; Postgres
// SET right-hand sides read the old tuple) and the incoming failure class
// ($2) is not in the unsafe-replay set (unsafeArrayParam, bound from
// recovery.UnsafeReplayFailureClasses, the one source of that set). An empty
// or NULL class counts as safe, so a flagged row that failed without a class
// still gets its owed rerun instead of dead-lettering.
func failSafeReopenPredSQL(unsafeArrayParam string) string {
	return `cross_scope_replay_required AND NOT (COALESCE($2, '') = ANY(` + unsafeArrayParam + `::text[]))`
}

// failUnsafePreservePredSQL renders the #11159 Option C unsafe-preserve
// predicate: the flagged row failed in an unsafe class, so it dead-letters
// with the flag kept for its owed force-replay.
func failUnsafePreservePredSQL(unsafeArrayParam string) string {
	return `cross_scope_replay_required AND (COALESCE($2, '') = ANY(` + unsafeArrayParam + `::text[]))`
}

// failReducerWorkQuery dead-letters one claimed reducer work item, or reopens
// it when it carries replay debt and failed safe (#11159 Option C). By prior
// flag and incoming class ($2): an unflagged row dead-letters exactly as
// before; a flagged safe row reopens to pending at fail time with the full
// reopen reset (attempts and replay baseline zeroed per #11184, flag
// consumed, lease cleared, failure evidence cleared, visible_at advanced,
// requeue reason cross_scope_replay); a flagged unsafe row dead-letters with
// its failure evidence kept and the flag preserved for a later force-replay.
// Both flagged arms strip payload.fanout_origin (#11173), so a future replay
// runs the full pass instead of reviving a one hop. NEW.status 'pending'
// skips the 093 trigger's WHEN list, so the UPDATE owns the whole safe reset;
// NEW.status 'dead_letter' fires it, and migration 542's leading arm returns
// the row untouched so the preserved flag survives. The outer SELECT reports
// post-update truth (matched, post_status, post_flag) so failIntent counts
// only true dead letters and requeues the safe reopen. $8 is the unsafe
// array; every other placeholder keeps its historic meaning.
var failReducerWorkQuery = `
WITH done AS (
UPDATE fact_work_items
SET status = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN 'pending' ELSE 'dead_letter' END,
    attempt_count = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN 0 ELSE attempt_count END,
    replay_attempt_baseline = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN 0 ELSE replay_attempt_baseline END,
    cross_scope_replay_required = CASE WHEN ` + failUnsafePreservePredSQL("$8") + ` THEN TRUE ELSE FALSE END,
    provenance_edge_identity_upgrade_required = FALSE,
    container_image_identity_v2_authorized_status = CASE
        WHEN ` + failSafeReopenPredSQL("$8") + ` AND container_image_identity_v2_required THEN 'pending'
        WHEN ` + failSafeReopenPredSQL("$8") + ` THEN ''
        ELSE container_image_identity_v2_authorized_status
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN ` + failSafeReopenPredSQL("$8") + ` AND container_image_identity_v3_required THEN 'pending'
        WHEN ` + failSafeReopenPredSQL("$8") + ` THEN ''
        ELSE container_image_identity_v3_authorized_status
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN $1 ELSE NULL::timestamptz END,
    next_attempt_at = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN NULL ELSE next_attempt_at END,
    updated_at = $1,
    reopened_at = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN $1 ELSE reopened_at END,
    last_requeue_reason = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN ` + telemetry.RequeueReasonCrossScopeReplay.SQLLiteral() + ` ELSE last_requeue_reason END,
    failure_class = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN NULL ELSE $2 END,
    failure_message = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN NULL ELSE $3 END,
    failure_details = CASE WHEN ` + failSafeReopenPredSQL("$8") + ` THEN NULL ELSE $4 END,
    payload = CASE WHEN cross_scope_replay_required THEN payload - '` + supplychaincore.PayloadKeyFanOutOrigin + `' ELSE payload END
WHERE work_item_id = $5
  AND stage = 'reducer'
  AND lease_owner = $6
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $7
    RETURNING work_item_id, status, cross_scope_replay_required
)
SELECT (SELECT count(*) FROM done) AS matched,
    COALESCE((SELECT status FROM done), '') AS post_status,
    COALESCE((SELECT cross_scope_replay_required FROM done), FALSE) AS post_flag
`

// failContainerImageIdentityReducerWorkQuery is failReducerWorkQuery for the
// container-image-identity lane: the same #11159 arms plus the epoch fence
// ($7), with the dead-letter arm arming the v2/v3 authorization columns to
// 'dead_letter' exactly as before. $8 is last_attempt_at, $9 the unsafe array.
var failContainerImageIdentityReducerWorkQuery = `
WITH done AS (
UPDATE fact_work_items
SET status = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN 'pending' ELSE 'dead_letter' END,
    attempt_count = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN 0 ELSE attempt_count END,
    replay_attempt_baseline = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN 0 ELSE replay_attempt_baseline END,
    cross_scope_replay_required = CASE WHEN ` + failUnsafePreservePredSQL("$9") + ` THEN TRUE ELSE FALSE END,
    provenance_edge_identity_upgrade_required = FALSE,
    container_image_identity_v2_authorized_status = CASE
        WHEN ` + failSafeReopenPredSQL("$9") + ` AND container_image_identity_v2_required THEN 'pending'
        WHEN ` + failSafeReopenPredSQL("$9") + ` THEN ''
        WHEN container_image_identity_v2_required THEN 'dead_letter'
        ELSE ''
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN ` + failSafeReopenPredSQL("$9") + ` AND container_image_identity_v3_required THEN 'pending'
        WHEN ` + failSafeReopenPredSQL("$9") + ` THEN ''
        WHEN container_image_identity_v3_required THEN 'dead_letter'
        ELSE ''
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN $1 ELSE NULL::timestamptz END,
    next_attempt_at = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN NULL ELSE next_attempt_at END,
    updated_at = $1,
    reopened_at = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN $1 ELSE reopened_at END,
    last_requeue_reason = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN ` + telemetry.RequeueReasonCrossScopeReplay.SQLLiteral() + ` ELSE last_requeue_reason END,
    failure_class = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN NULL ELSE $2 END,
    failure_message = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN NULL ELSE $3 END,
    failure_details = CASE WHEN ` + failSafeReopenPredSQL("$9") + ` THEN NULL ELSE $4 END,
    payload = CASE WHEN cross_scope_replay_required THEN payload - '` + supplychaincore.PayloadKeyFanOutOrigin + `' ELSE payload END
WHERE work_item_id = $5
  AND stage = 'reducer'
  AND lease_owner = $6
  AND status IN ('claimed', 'running')
  AND container_image_identity_claim_epoch = $7
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $8
    RETURNING work_item_id, status, cross_scope_replay_required
)
SELECT (SELECT count(*) FROM done) AS matched,
    COALESCE((SELECT status FROM done), '') AS post_status,
    COALESCE((SELECT cross_scope_replay_required FROM done), FALSE) AS post_flag
`

// retryReasonArg documents the trailing last_requeue_reason bind parameter
// both retry queries carry: $9 for retryReducerWorkQuery, $10 for the
// container-identity twin. It is a parameter (not an embedded literal) so
// failIntent can choose retry_backoff for a counting retry and
// readiness_wait for a non-counting park without rebuilding the statement.
// retryReducerWorkQuery retries one claimed reducer work item. A retry on a
// flagged row consumes the flag as before and also strips
// payload.fanout_origin gated on the pre-UPDATE flag (#11173): the owed rerun
// the flag promised is now this retry, so the next claim must run the full
// genuine pass instead of the one hop the stamp would trigger. fanout_owed,
// fanout_remaining, and every other payload key pass through untouched, and
// an unflagged row keeps its stamp intact. Placeholders keep their historic
// meaning (see retryReasonArg).
var retryReducerWorkQuery = `
WITH done AS (
UPDATE fact_work_items
SET status = 'retrying',
    cross_scope_replay_required = FALSE,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = $5,
    next_attempt_at = $5,
    updated_at = $1,
    last_requeue_reason = $9,
    failure_class = $2,
    failure_message = $3,
    failure_details = $4,
    payload = CASE WHEN cross_scope_replay_required THEN payload - '` + supplychaincore.PayloadKeyFanOutOrigin + `' ELSE payload END
WHERE work_item_id = $6
  AND stage = 'reducer'
  AND lease_owner = $7
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $8
    RETURNING work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

// retryContainerImageIdentityReducerWorkQuery is retryReducerWorkQuery for
// the container-image-identity lane: the same #11173 flag-gated stamp strip
// plus the epoch fence ($8) and the v2/v3 'retrying' arming.
var retryContainerImageIdentityReducerWorkQuery = `
WITH done AS (
UPDATE fact_work_items
SET status = 'retrying',
    cross_scope_replay_required = FALSE,
    container_image_identity_v2_authorized_status = CASE
        WHEN container_image_identity_v2_required THEN 'retrying'
        ELSE ''
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN container_image_identity_v3_required THEN 'retrying'
        ELSE ''
    END,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = $5,
    next_attempt_at = $5,
    updated_at = $1,
    last_requeue_reason = $10,
    failure_class = $2,
    failure_message = $3,
    failure_details = $4,
    payload = CASE WHEN cross_scope_replay_required THEN payload - '` + supplychaincore.PayloadKeyFanOutOrigin + `' ELSE payload END
WHERE work_item_id = $6
  AND stage = 'reducer'
  AND lease_owner = $7
  AND status IN ('claimed', 'running')
  AND container_image_identity_claim_epoch = $8
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $9
    RETURNING work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

// ReducerQueue provides reducer-stage queue behavior over fact_work_items.
type ReducerQueue struct {
	database      db.ExecQueryer
	LeaseOwner    string
	LeaseDuration time.Duration
	RetryDelay    time.Duration
	MaxAttempts   int
	Now           func() time.Time

	// MaxRetryDelay caps the exponential-backoff retry term computed by
	// failIntent. Zero/unset falls back to
	// queuestore.DefaultRetryMaxDelayFallback (1 hour), matching
	// runtime.RetryPolicyConfig's default.
	MaxRetryDelay time.Duration
	// JitterFraction scales the random jitter added on top of the
	// exponential backoff term, relative to RetryDelay: jitter is drawn
	// uniformly from [0, RetryDelay*JitterFraction). Zero means no jitter
	// (legacy fixed-delay behavior); callers wired through
	// runtime.LoadRetryPolicyConfig get 0.1 by default (#4450).
	JitterFraction float64
	// JitterSource draws jitter in [0, 1); nil defaults to
	// queuestore.DefaultJitterSource (math/rand/v2). Tests inject a seeded or
	// fixed source for deterministic, non-flaky assertions.
	JitterSource func() float64
	// Instruments records operator-facing retry telemetry
	// (eshu_dp_reducer_retry_surge_total, #4450). Nil is safe (no-op) so
	// existing callers that do not wire it keep working.
	Instruments *telemetry.Instruments
	// FunnelTelemetryEnabled records the ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED
	// opt-in for the reducer's periodic async SampleClaimBatchFunnel snapshot
	// source (#12919). Zero value is off; ClaimBatch never runs the funnel
	// query synchronously regardless of this flag.
	FunnelTelemetryEnabled bool
	// Logger receives the #8169 service catalog re-trigger log line written
	// when a workload_materialization ACK reopens or flags a catalog row. Nil
	// falls back to slog.Default().
	Logger *slog.Logger

	// ClaimDomain optionally restricts this queue instance to one reducer domain.
	// Prefer ClaimDomains for new multi-domain reducer lanes.
	ClaimDomain reducercontract.Domain

	// ClaimDomains optionally restricts this queue instance to a reducer domain
	// allowlist. Empty keeps the default all-domain reducer behavior.
	ClaimDomains []reducercontract.Domain

	// RequireProjectorDrainBeforeClaim is a retained no-op compatibility field
	// from the removed NornicDB local-authoritative drain gate (#12918);
	// scheduled for removal in a follow-up cleanup PR.
	RequireProjectorDrainBeforeClaim bool

	// ExpectedSourceLocalProjectors is a retained no-op compatibility field
	// from the removed NornicDB local-authoritative drain gate (#12918);
	// scheduled for removal in a follow-up cleanup PR.
	ExpectedSourceLocalProjectors int

	// SemanticEntityClaimLimit is a retained no-op compatibility field from
	// the removed NornicDB local-authoritative semantic cap (#12918);
	// scheduled for removal in a follow-up cleanup PR.
	SemanticEntityClaimLimit int

	// ClaimConflictBackoff is the base delay between Claim and ClaimBatch
	// attempts after a Postgres deadlock (40P01) or serialization failure
	// (40001); each retry waits attempt*base plus up to one base of jitter.
	// Zero uses defaultReducerClaimConflictBackoff.
	ClaimConflictBackoff time.Duration
}

// ErrReducerClaimRejected means the claimed reducer work item no longer belongs
// to the current lease owner, so heartbeat/ack/fail must stop.
var ErrReducerClaimRejected = fmt.Errorf(
	"reducer work claim rejected: %w",
	reducer.ErrExecutionClaimRejected,
)

// NewReducerQueue constructs a Postgres-backed reducer work queue.
func NewReducerQueue(
	database db.ExecQueryer,
	leaseOwner string,
	leaseDuration time.Duration,
) ReducerQueue {
	return ReducerQueue{
		database:      database,
		LeaseOwner:    leaseOwner,
		LeaseDuration: leaseDuration,
	}
}

// Enqueue implements runtime.ReducerIntentWriter over fact_work_items.
// Uses batched multi-row INSERT to reduce round trips from N to N/500.
func (q ReducerQueue) Enqueue(
	ctx context.Context,
	intents []runtime.ReducerIntent,
) (runtime.IntentResult, error) {
	if err := q.validateEnqueue(); err != nil {
		return runtime.IntentResult{}, err
	}

	if len(intents) == 0 {
		return runtime.IntentResult{Count: 0}, nil
	}

	// Validate all intents before batching
	for _, intent := range intents {
		if err := intent.Domain.Validate(); err != nil {
			return runtime.IntentResult{}, fmt.Errorf("enqueue reducer intent: %w", err)
		}
	}

	now := q.now()

	// Enqueue in batches, summing each batch's actual RowsAffected -- not
	// len(intents) -- so the returned Count reflects what the DB really
	// admitted through ON CONFLICT (work_item_id) DO NOTHING (issue #5593;
	// see IntentResult's doc comment in internal/projector/runtime/projection.go).
	var inserted int64
	domains := make([]string, 0, len(intents))
	for i := 0; i < len(intents); i += reducerEnqueueBatchSize {
		end := i + reducerEnqueueBatchSize
		if end > len(intents) {
			end = len(intents)
		}
		batchInserted, err := q.enqueueReducerBatch(ctx, intents[i:end], now)
		if err != nil {
			return runtime.IntentResult{}, err
		}
		inserted += batchInserted
	}
	if inserted > 0 {
		for _, intent := range intents {
			domains = append(domains, string(intent.Domain))
		}
		if err := wake.NotifyReducerDomains(ctx, q.database, domains...); err != nil {
			return runtime.IntentResult{}, fmt.Errorf("notify reducer work: %w", err)
		}
	}

	return runtime.IntentResult{Count: int(inserted)}, nil
}

// enqueueReducerBatch inserts one batch of reducer intents using a multi-row
// INSERT and returns the number of rows the DB actually inserted (excluding
// rows skipped by ON CONFLICT (work_item_id) DO NOTHING), read from the
// ExecContext result's RowsAffected -- not the batch size, which is only an
// attempt count (issue #5593).
func (q ReducerQueue) enqueueReducerBatch(
	ctx context.Context,
	batch []runtime.ReducerIntent,
	now time.Time,
) (int64, error) {
	if len(batch) == 0 {
		return 0, nil
	}

	var args []any
	scopeIDs := make([]string, 0, len(batch))
	var values strings.Builder

	for i, intent := range batch {
		scopeIDs = append(scopeIDs, intent.ScopeID)
		payload := make(map[string]any, len(intent.Payload)+4)
		for key, value := range intent.Payload {
			payload[key] = value
		}
		payload["entity_key"] = intent.EntityKey
		payload["reason"] = intent.Reason
		payload["fact_id"] = intent.FactID
		payload["source_system"] = intent.SourceSystem
		payloadJSON, err := payloadstore.MarshalPayload(payload)
		if err != nil {
			return 0, fmt.Errorf("marshal reducer payload: %w", err)
		}

		if i > 0 {
			values.WriteString(", ")
		}
		conflictDomain, conflictKey := reducerConflictDomainKey(intent)
		offset := i * columnsPerReducerEnqueue
		fmt.Fprintf(
			&values,
			"($%d::text, $%d::text, $%d::text, 'reducer'::text, $%d::text, 'pending'::text, $%d::text, $%d::text, 0::integer, NULL::text, NULL::timestamptz, $%d::timestamptz, NULL::timestamptz, NULL::timestamptz, NULL::text, NULL::text, NULL::text, $%d::jsonb, $%d::timestamptz, $%d::timestamptz)",
			offset+1, offset+2, offset+3, offset+4, offset+5, offset+6, offset+7, offset+8, offset+7, offset+7,
		)

		args = append(
			args,
			reducerWorkItemID(intent),
			intent.ScopeID,
			intent.GenerationID,
			string(intent.Domain),
			conflictDomain,
			conflictKey,
			now,
			payloadJSON,
		)
	}

	sortedScopes := lockstore.SortedUniqueScopeIDs(scopeIDs)
	scopeParamIdx := len(args) + 1
	args = append(args, sortedScopes)

	var query strings.Builder
	fmt.Fprintf(&query, enqueueReducerBatchCTEPrefix, scopeParamIdx)
	query.WriteString(enqueueReducerBatchPrefix)
	query.WriteString(values.String())
	query.WriteString(enqueueReducerBatchSuffix)

	result, err := q.database.ExecContext(ctx, query.String(), args...)
	if err != nil {
		return 0, fmt.Errorf("enqueue reducer batch (%d intents): %w", len(batch), err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("enqueue reducer batch (%d intents): rows affected: %w", len(batch), err)
	}
	return resolveEnqueueShortfall(ctx, q.database, batch, inserted)
}

// Claim implements reducer.WorkSource over fact_work_items.
//
// Since #12918 the single-item claim delegates to ClaimBatch with limit 1,
// so one claim statement owns every gate, fence, and fairness rule. The
// bounded deadlock and serialization retry, the conflict telemetry, and the
// failure.ErrWorkClaimConflict wrap on exhaustion all come from ClaimBatch
// (#12143). An empty batch reads as no claimable work, exactly as the old
// single-claim statement reported an empty result.
func (q ReducerQueue) Claim(ctx context.Context) (reducercontract.Intent, bool, error) {
	intents, err := q.ClaimBatch(ctx, 1)
	if err != nil {
		return reducercontract.Intent{}, false, err
	}
	if len(intents) == 0 {
		return reducercontract.Intent{}, false, nil
	}
	return intents[0], true, nil
}

// Heartbeat extends the claim on one reducer work item owned by this queue.
func (q ReducerQueue) Heartbeat(ctx context.Context, intent reducercontract.Intent) error {
	if err := q.validateClaim(); err != nil {
		return err
	}

	now := q.now()
	result, err := q.database.ExecContext(
		ctx,
		heartbeatReducerWorkQuery,
		now.Add(q.LeaseDuration),
		now,
		intent.IntentID,
		q.LeaseOwner,
		claimedAtValue(intent),
	)
	if err != nil {
		return fmt.Errorf("heartbeat reducer work: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("heartbeat reducer work: rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrReducerClaimRejected
	}
	return nil
}

// Ack marks one claimed reducer work item as succeeded. Refresh-producer
// domains (issue #6785) always take the emitting ACK statement with the gate
// outcome as $6: a passing gate emits the completion event in the same
// statement, a suppressed one still succeeds without an event. Routing both
// through one statement keeps the epoch bump unconditional, so the
// rolling-upgrade fallback trigger never double-emits a new-path ACK.
func (q ReducerQueue) Ack(ctx context.Context, intent reducercontract.Intent, result reducercontract.Result) error {
	if err := q.validateClaim(); err != nil {
		return err
	}

	var query string
	switch intent.Domain {
	case reducer.DomainContainerImageIdentity:
		query = ackContainerImageIdentityReducerWorkQuery
	case reducer.DomainCICDRunCorrelation:
		query = ackCICDRunCorrelationReducerWorkQuery
	default:
		query = ackReducerWorkQuery
	}
	args := []any{q.now(), intent.IntentID, q.LeaseOwner}
	if intent.Domain == reducer.DomainContainerImageIdentity {
		args = append(args, intent.ClaimEpoch)
	}
	args = append(args, claimedAtValue(intent))
	args = append(args, completionEmitArgs(intent, result)...)
	if isValueFlowRefreshProducer(intent.Domain) {
		if intent.Domain == reducer.DomainAWSResourceMaterialization {
			query = ackAWSResourceMaterializationReducerWorkQuery
			args = append(args, string(intent.Domain), shouldEmitAWSResourceCompletion(result), shouldEmitValueFlowRefresh(result))
		} else {
			query = ackValueFlowRefreshProducerReducerWorkQuery
			args = append(args, string(intent.Domain), shouldEmitValueFlowRefresh(result))
		}
	} else if isCrossScopeCloudCompletionProducer(intent.Domain) {
		query = ackValueFlowRefreshProducerReducerWorkQuery
		args = append(args, string(intent.Domain), shouldEmitCloudResourceCompletion(result))
	}
	if intent.Domain == reducer.DomainWorkloadMaterialization {
		// #8169: the workload ACK also re-triggers the service catalog
		// correlation rows whose decisions name this repository.
		matched, retrigger, err := q.ackWorkloadMaterialization(ctx, args)
		if err != nil {
			return err
		}
		if !matched {
			return ErrReducerClaimRejected
		}
		q.recordServiceCatalogRetrigger(ctx, intent.Domain, intent.ScopeID, 1, retrigger)
		// #10876: a terminal producer Ack reopens the waits that named it.
		if err := wakeProducerTerminalAfterAck(ctx, q.database, q.Instruments,
			[]reducercontract.Intent{intent}, q.now()); err != nil {
			return fmt.Errorf("wake waiting items after ack: %w", err)
		}
		return nil
	}
	if intent.Domain == reducer.DomainSupplyChainImpact && result.CrossScopeInterest != nil {
		if err := q.ackSupplyChainImpactSingle(ctx, intent, result.CrossScopeInterest); err != nil {
			return err
		}
	} else if query == ackReducerWorkQuery {
		// The base ACK reports its main-table match count (phase 1,
		// #10879): success depends only on the fence matching, never on
		// mirror presence, so hand-inserted live rows and version-skewed
		// writers ACK exactly like claimed ones.
		matched, err := queryTerminalMatchCount(ctx, q.database, "ack reducer work", query, args...)
		if err != nil {
			return err
		}
		if matched != 1 {
			return ErrReducerClaimRejected
		}
	} else {
		execResult, err := q.database.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("ack reducer work: %w", err)
		}
		rowsAffected, rowsErr := execResult.RowsAffected()
		if rowsErr != nil {
			return fmt.Errorf("ack reducer work: rows affected: %w", rowsErr)
		}
		if rowsAffected != 1 {
			return ErrReducerClaimRejected
		}
	}

	// #10876: a terminal producer Ack reopens the waits that named it.
	if err := wakeProducerTerminalAfterAck(ctx, q.database, q.Instruments,
		[]reducercontract.Intent{intent}, q.now()); err != nil {
		return fmt.Errorf("wake waiting items after ack: %w", err)
	}

	return nil
}

// Fail marks one claimed reducer work item as failed.
func (q ReducerQueue) Fail(ctx context.Context, intent reducercontract.Intent, cause error) error {
	if err := q.validateClaim(); err != nil {
		return err
	}
	if cause == nil {
		return errors.New("reducer failure cause is required")
	}

	if err := q.failIntent(ctx, intent, cause); err != nil {
		return err
	}

	return nil
}
