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
//     sweep transaction stays at or under 60 s; p99 near 20 s is the
//     adaptive budget at its target.
//   - ..._full_sweep_lock_wait_seconds: time one sweep step spent retrying
//     the resweep advisory lock before it claimed it or gave the tick back,
//     by outcome (claimed, busy).
//   - ..._full_sweep_starts_total by restart (true when a running sweep of an
//     older contract or the other side of the gate was replaced), and
//     ..._full_sweep_finishes_total.
func registerSupplyChainImpactWinnersFullSweepInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersFullSweepBatchDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds",
		metric.WithDescription("Wall time of one committed bounded full winners sweep batch transaction (#11119): staging fold, range probe, rank, apply, cursor advance and commit. Every sweep transaction must stay at or under 60 s; the copies budget adapts toward 20 s per batch."),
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
		metric.WithDescription("Bounded full winners sweeps started (#11119), by restart: true when a running sweep of an older contract or of the other side of the supports-ready gate was replaced, which discards its cursor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepStarts counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepFinishes, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_finishes_total",
		metric.WithDescription("Bounded full winners sweeps whose final transaction committed the watermark and contract stamp (#11119)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepFinishes counter: %w", err)
	}
	return nil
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
