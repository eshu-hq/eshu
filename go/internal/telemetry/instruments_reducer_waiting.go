// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MetricDimensionWaitingWakeSite labels eshu_dp_reducer_waiting_wake_total
// with where the #10876 waiting wake ran. The value set is closed:
// in-tx provider saves, the audit, the #11104 exact-phase wake inside and
// after the phase publish, the #11228 projector Ack re-wake after its
// commit, the #11250 winners, relationship-activation, and coarse-phase
// post-commit re-wakes, and the #11256 park rendezvous. On eshu_dp_reducer_waiting_fallback_resolved_total it carries the
// reason's registered wake site from the waiting registry instead (in_tx,
// completion_event, audit, or unregistered), also a closed set (#11228).
const MetricDimensionWaitingWakeSite = "wake_site"

// Waiting wake sites (#10876).
const (
	// WaitingWakeSiteInTx is a wake inside a providing save's transaction.
	WaitingWakeSiteInTx = "in_tx"
	// WaitingWakeSiteAudit is the 5-minute slow audit reopening a wait whose
	// provider already committed.
	WaitingWakeSiteAudit = "audit"
	// WaitingWakeSitePhaseExactInTx is the exact-key phase_committed wake
	// inside the phase publish's transaction (#11104): it reopens waits on
	// one generation's own (keyspace, phase) row, today the cross-repo
	// backward-evidence deferral.
	WaitingWakeSitePhaseExactInTx = "phase_exact_in_tx"
	// WaitingWakeSitePhaseExactPostCommit is the exact-key re-wake after the
	// phase publish committed (#11104), covering a waiter that parked inside
	// the publisher's open window.
	WaitingWakeSitePhaseExactPostCommit = "phase_exact_post_commit"
	// WaitingWakeSiteParkRendezvous is a generation-activation wait that
	// found an activation of its provider scope in flight while parking
	// (#11256). The park stood behind that activation's commit before its
	// satisfaction check, so the activation's wake could not miss it. Outcomes
	// are WaitingWakeOutcomeWaited, WaitingWakeOutcomeTimeout and
	// WaitingWakeOutcomeError; an uncontended park records nothing.
	WaitingWakeSiteParkRendezvous = "park_rendezvous"
	// WaitingWakeSiteAckPostCommit is the projector Ack's re-wake after its
	// transaction committed (#11228), covering a waiter that parked inside
	// the Ack's open window: the generation_active, producer-terminal, and
	// terminal-generation wakes run again on the pool connection.
	WaitingWakeSiteAckPostCommit = "ack_post_commit"
	// WaitingWakeSiteWinnersPostCommit is the winners-watermark re-wake after
	// a keyed, sharded, or full winners resweep commits (#11250).
	WaitingWakeSiteWinnersPostCommit = "winners_post_commit"
	// WaitingWakeSiteRelationshipPostCommit is the coarse and narrowed
	// relationship_generation_active re-wake after activateWithConsumerWake
	// commits (#11250).
	WaitingWakeSiteRelationshipPostCommit = "relationship_post_commit"
	// WaitingWakeSitePhaseCoarsePostCommit is the coarse {scope_id,
	// generation_id} phase_committed re-wake after a tx-backed phase publish
	// commits (#11250).
	WaitingWakeSitePhaseCoarsePostCommit = "phase_coarse_post_commit"
)

// Waiting wake outcomes (#10876), recorded on the existing outcome dimension.
const (
	// WaitingWakeOutcomeReopened means the wake statement reopened at least
	// one parked queue row.
	WaitingWakeOutcomeReopened = "reopened"
	// WaitingWakeOutcomeNoop means the wake statement ran and reopened nobody.
	WaitingWakeOutcomeNoop = "noop"
	// WaitingWakeOutcomeError means the wake statement failed; the providing
	// save rolls back (in-tx), the post-commit caller logs and keeps the
	// committed outcome (#11016), or the audit logs and retries next cycle. On
	// the park_rendezvous site it means a rendezvous statement failed; the park
	// proceeds to its satisfaction check and the audit bounds a missed wake.
	WaitingWakeOutcomeError = "error"
	// WaitingWakeOutcomeWaited means a parking wait stood behind an in-flight
	// activation of its provider scope and proceeded after it committed.
	WaitingWakeOutcomeWaited = "waited"
	// WaitingWakeOutcomeTimeout means the park stopped waiting for the
	// activation at its bound and parked as before; the audit and the backstop
	// bound the wake.
	WaitingWakeOutcomeTimeout = "timeout"
)

// Outcomes of eshu_dp_reducer_waiting_fallback_resolved_total (#11228), the
// count of parked waits a fallback resolved instead of a wake. The
// audit-reopened outcome reuses WaitingWakeOutcomeReopened.
const (
	// WaitingAuditOutcomeReconciled labels a wait whose queue row had
	// already left the parked state through another path (a completion
	// fanout, a replay, a supersede sweep, a wake on a sibling key, or the
	// backstop claim counted earlier as WaitingResolvedOutcomeBackstop), so
	// the audit only dropped its wait row.
	WaitingAuditOutcomeReconciled = "reconciled"
	// WaitingResolvedOutcomeBackstop labels a wait the reducer claimed at
	// its 10-minute backstop with its wait row still present: no wake and
	// no audit reopened it in time.
	WaitingResolvedOutcomeBackstop = "backstop"
)

// Reasons on eshu_dp_reducer_waiting_reconcile_skipped_total (closed set,
// #12621).
const (
	// WaitingReconcileSkipRowUnavailable means the wait row's lock was not
	// free: a re-park, a wake, or another auditor holds it, or it is already
	// gone.
	WaitingReconcileSkipRowUnavailable = "wait_row_unavailable"
	// WaitingReconcileSkipRowParked means the queue row, re-read under the
	// wait row's lock, is parked again: a re-park adopted the wait row.
	WaitingReconcileSkipRowParked = "queue_row_parked"
)

// AttrWaitingWakeSite returns a wake_site attribute. v must be one of the
// WaitingWakeSite* constants.
func AttrWaitingWakeSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionWaitingWakeSite, v)
}

// registerReducerWaitingInstruments registers the #10876 waiting set-aside
// signals on inst: one counter per wake statement by site and outcome, one
// counter for audit reopens that an earlier pass should have caught
// (missed wakes), one counter of waits a fallback (the audit or the
// backstop) resolved instead of a wake, by reason, the reason's registered
// wake site, and outcome (#11228), one counter of audit reconciles skipped to
// protect a wait row (#12621), and two gauges the audit records per reason
// (failure_class): parked-wait count and oldest-wait age in seconds. The
// gauges have no callback: the audit is the only writer and it already
// holds the database handle the counts come from.
func registerReducerWaitingInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerWaitingWake, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_wake_total",
		metric.WithDescription("Reducer waiting-set-aside wake statements by site (in_tx: inside a providing save's transaction; audit: the 5-minute slow audit; phase_exact_in_tx and phase_exact_post_commit: the #11104 exact-phase wake inside and after the phase publish; ack_post_commit: the #11228 projector Ack re-wake after its commit; winners_post_commit, relationship_post_commit, and phase_coarse_post_commit: the #11250 post-commit re-wakes for winners resweeps, relationship activations, and tx-backed coarse phase publishes; park_rendezvous: a generation-activation wait that stood behind an in-flight activation of its provider while parking, #11256) and outcome (reopened, noop, error; waited, timeout, error for park_rendezvous) (#10876)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingWake counter: %w", err)
	}
	if inst.ReducerWaitingMissedWake, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_missed_wake_total",
		metric.WithDescription("Reducer waits the audit reopened a full audit interval after they parked, meaning an earlier pass should have caught them (#10876)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingMissedWake counter: %w", err)
	}
	if inst.ReducerWaitingKeyBounded, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_key_bounded_total",
		metric.WithDescription("Narrowed corpus waits whose key could not carry the full blocking or read scope set inside the reducer_waiting_items primary-key btree row limit, by reason (cut: parked with a sorted prefix; unrepresentable: nothing parked and the queue's 10-minute backstop retries; index_row_rejected: Postgres still rejected the park INSERT with SQLSTATE 54000 and Fail logged it and returned nil). A parked wait still wakes on its retained scopes and the retried handler re-checks the full fence (#11297)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingKeyBounded counter: %w", err)
	}
	if inst.ReducerWaitingParkDeadlockRetries, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_park_deadlock_retries_total",
		metric.WithDescription("Atomic waiting-park attempts Postgres aborted with a deadlock (SQLSTATE 40P01) that ReducerQueue.Fail is about to retry, by phase (park_transaction: the whole park transaction re-runs; recheck: only the post-commit satisfaction re-check re-runs) and failure_class (deadlock). Bounded by the shared claim-conflict attempt bound with jittered backoff (#12143, #12617)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingParkDeadlockRetries counter: %w", err)
	}
	if inst.ReducerWaitingFallbackResolved, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_fallback_resolved_total",
		metric.WithDescription("Parked reducer waits a fallback resolved instead of a wake, by reason (failure_class), the reason's registered wake site (wake_site: in_tx, completion_event, audit, or unregistered) and outcome (reopened: the slow audit reopened a satisfied wait; backstop: the reducer claimed the row at its 10-minute backstop with its wait row still present; reconciled: the queue row had already left the parked state and the audit dropped its wait row). A reopened or backstop count on a reason whose wake_site is not audit is a lost wake (#11228)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingFallbackResolved counter: %w", err)
	}
	if inst.ReducerWaitingReconcileSkipped, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_reconcile_skipped_total",
		metric.WithDescription("Wait-row reconciles the waiting audit skipped for a later pass instead of deleting, by failure_class and reason (wait_row_unavailable: a re-park, wake, or other auditor holds the wait row or it is already gone; queue_row_parked: the queue row re-read under the wait row's lock is parked again) (#12621)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingReconcileSkipped counter: %w", err)
	}
	if inst.ReducerWaitingCount, err = meter.Int64Gauge(
		"eshu_dp_reducer_waiting_items",
		metric.WithDescription("Parked reducer waits by reason (failure_class), recorded by the waiting audit each cycle (#10876)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingCount gauge: %w", err)
	}
	if inst.ReducerWaitingOldestAge, err = meter.Int64Gauge(
		"eshu_dp_reducer_waiting_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest parked reducer wait by reason (failure_class), recorded by the waiting audit each cycle (#10876)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingOldestAge gauge: %w", err)
	}
	return nil
}

// registerReducerWaiting appends the waiting wake-site dimension (#10876).
// reason is already in the root registry.
func registerReducerWaiting() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionWaitingWakeSite)
}
