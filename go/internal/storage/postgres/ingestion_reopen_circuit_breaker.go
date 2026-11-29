// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"log"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Maintenance-reopen storm bound: a bounded reopen wave over a durable owed
// set (#11593, #11728).
//
// The deferred-maintenance reopen is conservative by design: a partition the
// pass cannot prove redundant is reopened. That design inverts when the
// redundancy SIGNAL collapses fleet-wide: a catalog-fingerprint flip under a
// withheld fan-in publication turns every pass into a near-total miss (eshu
// QA, Nov 27: 64→3→50→442→670 reopen waves on pass cadence while the reducer
// could not drain them).
//
// The #11593 breaker parked such a pass whole and relied on the next pass to
// re-list the parked rows. That dropped the replay (#11728): the pass's
// fan-in had already published the partition memo rows, so the next pass saw
// every parked partition as a memo hit with no new evidence and skipped it.
//
// The wave replaces the park (planMaintenanceReopenWave). Per domain, in the
// one reopen transaction: wanted = gate misses UNION listed items whose
// partition is owed, so a memo hit never skips an owed partition. Wanted
// items are admitted by whole partition, owed partitions first and oldest
// first, under budget = max(0, floor(maintenanceReopenBreakerMaxMissFraction
// x pool) - inflight), where pool = listed + inflight and inflight counts the
// domain's reducer rows a maintenance reopen put back to work that have not
// finished. A wanted partition the budget does not reach is written to
// deferred_maintenance_reopen_owed in the same commit, so every wanted item
// either transitions or stays owed; a rollback changes neither. The whole
// pass also writes the owed rows before its fan-in can publish a memo row
// (#11728 F2, backfill/reopen_owed.go): every partition the fan-in may
// publish is owed on autocommit first, and each evidence batch owes the
// partitions it inserted rows under in its own transaction. A failure after
// a memo commits (this transaction, a later fan-in partition, or the
// process) therefore leaves the replay owed for the next pass. That covers
// the whole periodic pass only: the targeted pass and bootstrap-index still
// publish memos before their own reopen with no owed rows. A pool below
// maintenanceReopenBreakerMinCandidates admits everything.
//
// Scope: the wave applies to EVERY periodic maintenance pass
// (RunDeferredRelationshipMaintenance), never to a one-shot. The backfill
// engine returns a nil skip-set whenever its memo gate never ran (a memo
// lookup error, zero active partitions, no catalog anchor); that pass
// normalizes nil to an authoritative EMPTY non-nil set (nothing proven
// redundant, every candidate a miss) before the reopen, so the bounded wave
// and the owed set apply on those paths too (#11593). Only a caller that
// hands the reopen a nil skip-set runs unbounded: bootstrap-index's Reopen*
// phases, a standalone one-shot with no periodic loop behind it, which
// reopens every candidate and never reads or writes the owed set.
const (
	// maintenanceReopenBreakerMinCandidates floors the wave: below this
	// pool (listed + inflight) every wanted item reopens, so tiny corpora
	// never stall on the budget.
	maintenanceReopenBreakerMinCandidates = 20
	// maintenanceReopenBreakerMaxMissFraction is the largest fraction of
	// the pool that may be reopen-attributable in flight at once.
	maintenanceReopenBreakerMaxMissFraction = 0.5
)

// reportReopenCircuitBreakerOpen emits the storm-bound operator signals for
// one domain whose wave deferred wanted items into the owed set: the
// alertable maintenance_reopen_circuit_breaker_open log line and the
// eshu_dp_maintenance_reopen_parked_by_breaker_total counter (items deferred
// this pass). The reopen block span carries parked_by_breaker through the
// caller's ReopenBlockAttrs.
func reportReopenCircuitBreakerOpen(
	ctx context.Context,
	domain string,
	candidates int,
	plan maintenanceReopenWavePlan,
	instruments *telemetry.Instruments,
) {
	missFraction := 0.0
	if candidates > 0 {
		missFraction = float64(plan.Wanted) / float64(candidates)
	}
	log.Printf(
		"maintenance_reopen_circuit_breaker_open domain=%s candidates=%d parked=%d miss_fraction=%.4f threshold=%.2f pool_min=%d admitted=%d budget=%d inflight=%d owed_total=%d",
		domain, candidates, plan.Deferred, missFraction,
		maintenanceReopenBreakerMaxMissFraction, maintenanceReopenBreakerMinCandidates,
		len(plan.Admitted), plan.Budget, plan.Inflight, len(plan.OwedAfter),
	)
	if instruments != nil {
		instruments.MaintenanceReopenParkedByBreaker.Add(ctx, int64(plan.Deferred),
			metric.WithAttributes(attribute.String("domain", domain)))
	}
}
