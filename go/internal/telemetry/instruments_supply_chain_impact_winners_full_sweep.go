// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// supplyChainImpactWinnersFullSweepBuckets cover a bounded full sweep batch:
// the copies budget targets 20 s per batch and the statement guard is 60 s.
var supplyChainImpactWinnersFullSweepBuckets = []float64{0.1, 0.5, 1, 2.5, 5, 10, 15, 20, 25, 30, 45, 60, 120}

// registerSupplyChainImpactWinnersFullSweepInstruments registers the bounded
// full winners sweep's signals (#11119):
//
//   - eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds:
//     wall time of one committed batch transaction (fold, range probe,
//     rank, apply, cursor advance, commit). The acceptance bar is that every
//     sweep transaction stays at or under 60 s; the budget doubles under 5 s,
//     holds up to 20 s and halves above it, so batches settle between 5 s and
//     20 s.
//   - ..._full_sweep_lock_wait_seconds: time one sweep step spent retrying
//     the resweep advisory lock before it claimed it or gave the tick back,
//     by outcome (claimed, busy).
//   - ..._full_sweep_starts_total by restart (true when a running sweep of an
//     older contract or the other side of the gate was replaced), and
//     ..._full_sweep_finishes_total.
//   - ..._full_sweep_budget_halvings_total by cause (statement_timeout,
//     step_deadline): a batch aborted and retried the same cursor at half
//     the copies budget.
//   - ..._full_sweep_skips_total by reason: a sweep call that ran no step
//     (lock_busy, contract_current, stood_down, supports_not_ready,
//     full_not_needed, no_running_sweep, restart_not_proven).
//   - ..._full_sweep_aborts_total by cause: a running sweep a step ended
//     without a stamp (supports_not_ready, full_not_needed,
//     restart_not_proven); the next start is a new sweep from a NULL cursor.
//   - ..._full_sweep_in_progress, ..._full_sweep_batches_done and
//     ..._full_sweep_copies_scanned: the persisted sweep row as this process
//     last read it, set after each sweep commit and sampled on every
//     maintainer contract read, so every pod reports the shared sweep.
//   - ..._scanned_volume_escapes_total: keyed ticks whose first admitted
//     identifier alone held more pre-filter copies than twice the
//     scanned-copies budget (#11442), handing off to the bounded full sweep
//     (reason scanned_volume) instead of probing past the statement guard.
func registerSupplyChainImpactWinnersFullSweepInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersFullSweepBatchDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds",
		metric.WithDescription("Wall time of one committed bounded full winners sweep batch transaction (#11119): staging fold, range probe, rank, apply, cursor advance and commit. Every sweep transaction must stay at or under 60 s; the copies budget doubles under 5 s, holds up to 20 s and halves above 20 s."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersFullSweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepBatchDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepLockWait, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_full_sweep_lock_wait_seconds",
		metric.WithDescription("Time one bounded full winners sweep call spent retrying the resweep advisory lock (#11119), by outcome: claimed (a step ran after the wait) or busy (the call gave the tick back; the persisted cursor resumes on the next tick)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersFullSweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepLockWait histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepStarts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_starts_total",
		metric.WithDescription("Bounded full winners sweeps started (#11119), by restart: true when a running sweep of an older contract or pinned not-ready by an older binary was replaced, which discards its cursor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepStarts counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepFinishes, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_finishes_total",
		metric.WithDescription("Bounded full winners sweeps whose final transaction committed the watermark and contract stamp (#11119)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepFinishes counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepHalvings, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_budget_halvings_total",
		metric.WithDescription("Bounded full winners sweep batches (#11119) that aborted and retried the same cursor at half the copies budget, by cause: statement_timeout (SQLSTATE 57014) or step_deadline (the 55 s per-step transaction deadline). At the 2,500-copy floor the abort is the call's error instead."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepHalvings counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepSkips, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_skips_total",
		metric.WithDescription("Bounded full winners sweep calls (#11119) that ran no step, by reason: lock_busy (the resweep lock stayed busy; the cursor resumes next tick), contract_current, stood_down, supports_not_ready (a closed gate writes nothing), full_not_needed (the supports-ready start re-read full_needed false under the lock), no_running_sweep and restart_not_proven (a continue-only call never starts a sweep)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepSkips counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepAborts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_aborts_total",
		metric.WithDescription("Running bounded full winners sweeps (#11119) a step ended without a stamp, by cause: supports_not_ready (the gate closed mid-sweep), full_not_needed or restart_not_proven (a restart the call could not prove its start reason for). The aborted sweep's batches stay committed; the next start is a new sweep from a NULL cursor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepAborts counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepInProgress, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_in_progress",
		metric.WithDescription("1 while the persisted bounded full winners sweep row (#11119) has a sweep running, 0 when none, as this process last read it (after each sweep commit and on every maintainer contract read)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepInProgress gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepBatchesDone, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_batches_done",
		metric.WithDescription("Batches the running bounded full winners sweep (#11119) has committed, from the persisted sweep row as this process last read it; 0 when no sweep runs. It survives pod rolls because the row does."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepBatchesDone gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepCopiesScanned, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_copies_scanned",
		metric.WithDescription("covering_winner_idx entries the running bounded full winners sweep (#11119) has read, from the persisted sweep row as this process last read it; 0 when no sweep runs. Compare it with the supports row estimate to read progress."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepCopiesScanned gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersScannedVolumeEscapes, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total",
		metric.WithDescription("Keyed winners ticks (#11442) whose first admitted identifier alone held more pre-filter copies than twice the scanned-copies budget, so the tick admitted nothing and started or deferred to the bounded full sweep with reason scanned_volume instead of wedging on the probe. The hot copy count rides the tick log and span, never a metric label."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScannedVolumeEscapes counter: %w", err)
	}
	return registerSupplyChainImpactWinnersScopeBudgetInstruments(meter, inst)
}

// SupplyChainImpactWinnersFullReasonScannedVolume is a keyed tick whose
// first admitted identifier alone holds more pre-filter copies than the
// scanned-volume escape threshold (#11442), so it admitted nothing and
// handed off to the bounded full sweep instead of wedging on the probe.
const SupplyChainImpactWinnersFullReasonScannedVolume = "scanned_volume"

// RecordSupplyChainImpactWinnersScannedVolumeEscape counts one keyed tick
// that took the #11442 scanned-volume escape. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersScannedVolumeEscapes == nil {
		return
	}
	i.SupplyChainImpactWinnersScannedVolumeEscapes.Add(ctx, 1)
}

// SupplyChainImpactWinnersFullSweepHalvingCause* are the closed cause values
// of the budget halvings counter.
const (
	// SupplyChainImpactWinnersFullSweepHalvingStatementTimeout is a batch
	// statement aborted with SQLSTATE 57014.
	SupplyChainImpactWinnersFullSweepHalvingStatementTimeout = "statement_timeout"
	// SupplyChainImpactWinnersFullSweepHalvingStepDeadline is the per-step
	// transaction deadline expiring.
	SupplyChainImpactWinnersFullSweepHalvingStepDeadline = "step_deadline"
)

// SupplyChainImpactWinnersFullSweepSkip* are the closed reason values of the
// skips counter; the abort causes reuse supports_not_ready, full_not_needed
// and restart_not_proven.
const (
	// SupplyChainImpactWinnersFullSweepSkipLockBusy is the resweep lock
	// staying busy through every retry.
	SupplyChainImpactWinnersFullSweepSkipLockBusy = "lock_busy"
	// SupplyChainImpactWinnersFullSweepSkipContractCurrent is the guard
	// finding the stored contract current.
	SupplyChainImpactWinnersFullSweepSkipContractCurrent = "contract_current"
	// SupplyChainImpactWinnersFullSweepSkipStoodDown is a newer binary's
	// contract or sweep target.
	SupplyChainImpactWinnersFullSweepSkipStoodDown = "stood_down"
	// SupplyChainImpactWinnersFullSweepSkipFullNotNeeded is the supports-ready
	// start re-reading full_needed false under the lock.
	SupplyChainImpactWinnersFullSweepSkipFullNotNeeded = "full_not_needed"
	// SupplyChainImpactWinnersFullSweepSkipNoRunningSweep is a continue-only
	// call that found no sweep running.
	SupplyChainImpactWinnersFullSweepSkipNoRunningSweep = "no_running_sweep"
	// SupplyChainImpactWinnersFullSweepSkipRestartNotProven is a continue-only
	// call that found a running sweep needing a restart it may not start.
	SupplyChainImpactWinnersFullSweepSkipRestartNotProven = "restart_not_proven"
)

// RecordSupplyChainImpactWinnersFullSweepSkipped counts one sweep call that
// ran no step under reason, a SupplyChainImpactWinnersFullSweepSkip* value.
// It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepSkipped(ctx context.Context, reason string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepSkips == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepSkips.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordSupplyChainImpactWinnersFullSweepAbort counts one running sweep a
// step ended without a stamp under cause. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepAbort(ctx context.Context, cause string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepAborts == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepAborts.Add(ctx, 1, metric.WithAttributes(attribute.String("cause", cause)))
}

// RecordSupplyChainImpactWinnersFullSweepHalving counts one abort-and-retry
// at half the budget under cause, one of the
// SupplyChainImpactWinnersFullSweepHalving* constants. It is safe on a nil
// receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepHalving(ctx context.Context, cause string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepHalvings == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepHalvings.Add(ctx, 1, metric.WithAttributes(attribute.String("cause", cause)))
}

// RecordSupplyChainImpactWinnersFullSweepProgress sets the three sweep-row
// gauges: running, committed batches and copies scanned. A sweep that is not
// running records 0 batches and 0 copies, whatever the row's last counts. It
// is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepProgress(ctx context.Context, running bool, batchesDone, copiesScanned int64) {
	if i == nil {
		return
	}
	inProgress := int64(0)
	if running {
		inProgress = 1
	} else {
		batchesDone, copiesScanned = 0, 0
	}
	if i.SupplyChainImpactWinnersFullSweepInProgress != nil {
		i.SupplyChainImpactWinnersFullSweepInProgress.Record(ctx, inProgress)
	}
	if i.SupplyChainImpactWinnersFullSweepBatchesDone != nil {
		i.SupplyChainImpactWinnersFullSweepBatchesDone.Record(ctx, batchesDone)
	}
	if i.SupplyChainImpactWinnersFullSweepCopiesScanned != nil {
		i.SupplyChainImpactWinnersFullSweepCopiesScanned.Record(ctx, copiesScanned)
	}
}

// RecordSupplyChainImpactWinnersFullSweepBatch records one committed batch's
// wall time. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepBatch(ctx context.Context, elapsed time.Duration) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepBatchDuration == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepBatchDuration.Record(ctx, elapsed.Seconds())
}

// RecordSupplyChainImpactWinnersFullSweepLockWait records one sweep call's
// lock retry wait; claimed is false when the call gave the tick back. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepLockWait(ctx context.Context, waited time.Duration, claimed bool) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepLockWait == nil {
		return
	}
	outcome := "claimed"
	if !claimed {
		outcome = "busy"
	}
	i.SupplyChainImpactWinnersFullSweepLockWait.Record(ctx, waited.Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
}

// RecordSupplyChainImpactWinnersFullSweepStart counts one sweep start. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepStart(ctx context.Context, restart bool) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepStarts == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepStarts.Add(ctx, 1, metric.WithAttributes(attribute.Bool("restart", restart)))
}

// RecordSupplyChainImpactWinnersFullSweepFinish counts one committed final
// stamp. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepFinish(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepFinishes == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepFinishes.Add(ctx, 1)
}
