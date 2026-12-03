// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Scope pair outcome label values for
// eshu_dp_supply_chain_impact_winners_scope_pairs_total (#11836). They are
// the closed set of the outcome label on that counter.
const (
	// SupplyChainImpactWinnersScopePairExpanded is an admitted scope pair the
	// keyed tick expanded and that held at least one supports row.
	SupplyChainImpactWinnersScopePairExpanded = "expanded"
	// SupplyChainImpactWinnersScopePairEmpty is an admitted scope pair the
	// tick expanded that held no supports row.
	SupplyChainImpactWinnersScopePairEmpty = "empty"
	// SupplyChainImpactWinnersScopePairDeferred is an admitted scope pair the
	// tick left queued because the supports-row budget was spent.
	SupplyChainImpactWinnersScopePairDeferred = "deferred"
)

// supplyChainImpactWinnersScopeMarks holds the last queued scope-mark count a
// tick sampled, for the observable gauge to report at scrape time.
type supplyChainImpactWinnersScopeMarks struct {
	marks   atomic.Int64
	sampled atomic.Bool
}

// registerSupplyChainImpactWinnersScopeBudgetInstruments registers the
// budgeted keyed scope expansion and sweep prefold signals (#11836, #11964):
//
//   - eshu_dp_supply_chain_impact_winners_scope_pairs_total{outcome}: admitted
//     scope pairs per keyed tick, by expanded, empty or deferred. Under sharded
//     execution (ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16) only shard 0
//     emits this counter so K-way scope fan-out preserves 1x logical
//     scope-pair conservation; a scope whose supports rows hash solely to
//     shards 1..15 (such as a single-finding scope) holds zero rows on shard 0
//     and increments outcome="empty" while the owning shard(s) still expand
//     the rows and increment ..._scope_rows_expanded_total. Off-shard-0
//     deferrals are reported on ..._shard_scope_pairs_deferred_total instead.
//     A steady deferred rate is the scope backlog draining over bounded ticks;
//     the queued-marks gauge falling beside it is a healthy drain.
//   - ..._shard_scope_pairs_deferred_total: scope pairs deferred by the
//     per-tick supports-row budget across every shard (0..K-1) under sharded
//     execution (#11964), with zero labels so off-shard-0 deferrals are never
//     silent.
//   - ..._scope_rows_expanded_total: supports rows the expanded pairs held,
//     the I/O the budget bounds (conserved across all shards).
//   - ..._dirty_log_scope_marks: scope rows queued in the dirty log at the
//     last sample.
//   - ..._full_sweep_prefold_steps_total: sweep starts that committed a
//     budget-truncated staging collapse instead of starting, so the start
//     records every pre-start mark.
//
// No label carries a shard, scope, generation, key, repository or CVE.
func registerSupplyChainImpactWinnersScopeBudgetInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersScopePairs, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scope_pairs_total",
		metric.WithDescription("Supply-chain impact winners scope pairs (scope, generation) a keyed tick admitted, by outcome: expanded (held supports rows), empty (held none) or deferred (left queued because the per-tick supports-row budget was spent). Under ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16 only shard 0 records this counter to preserve 1x logical scope-pair conservation across K-way fan-out: a scope whose supports rows hash solely to shards 1..15 increments outcome=empty on shard 0 while the owning shard(s) still increment scope_rows_expanded_total, and deferrals across all shards 0..K-1 are recorded on eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total. A steady deferred rate with a falling dirty_log_scope_marks gauge is a scope backlog draining over bounded ticks."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScopePairs counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersShardScopePairsDeferred, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total",
		metric.WithDescription("Supply-chain impact winners scope pairs (scope, generation) left queued by the per-tick supports-row budget across every shard (0..K-1) under sharded winners execution (ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16). Unlike scope_pairs_total (which samples shard 0 only to preserve 1x logical scope-pair conservation), every shard increments this counter whenever its tick defers pairs, so off-shard-0 scope-budget deferrals are never silent."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersShardScopePairsDeferred counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersScopeRowsExpanded, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total",
		metric.WithDescription("Supply-chain impact winners supports rows the keyed tick's expanded scope pairs held: the read the per-tick scope budget (50,000 rows by default) bounds. One tick reads at most the budget plus its largest admitted pair."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScopeRowsExpanded counter: %w", err)
	}
	inst.supplyChainImpactWinnersScopeMarks = new(supplyChainImpactWinnersScopeMarks)
	marks := inst.supplyChainImpactWinnersScopeMarks
	if inst.SupplyChainImpactWinnersDirtyLogScopeMarks, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks",
		metric.WithDescription("Scope marks queued in the supply-chain impact winners dirty log at the last tick this process sampled. A count that does not fall over three reads ten minutes apart means the keyed ticks are not draining the scope backlog."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if marks.sampled.Load() {
				o.Observe(float64(marks.marks.Load()))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersDirtyLogScopeMarks gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepPrefolds, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total",
		metric.WithDescription("Bounded full winners sweep starts (contract, supports-ready or keyed-cap) whose own staging collapse was cut by the per-transaction budget, so the transaction committed that collapse as a prefold step instead of starting. A sweep starts only once its collapse folded every staged mark it saw, so the start records every pre-start scope mark."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepPrefolds counter: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactWinnersScopeExpansion counts one keyed tick's scope
// expansion: pairs expanded with rows, empty pairs, deferred pairs, and the
// supports rows read. Zero counts record nothing. It is safe on a nil
// receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersScopeExpansion(ctx context.Context, expanded, empty, deferred, rows int64) {
	if i == nil {
		return
	}
	if i.SupplyChainImpactWinnersScopePairs != nil {
		for outcome, n := range map[string]int64{
			SupplyChainImpactWinnersScopePairExpanded: expanded,
			SupplyChainImpactWinnersScopePairEmpty:    empty,
			SupplyChainImpactWinnersScopePairDeferred: deferred,
		} {
			if n > 0 {
				i.SupplyChainImpactWinnersScopePairs.Add(ctx, n, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
			}
		}
	}
	if i.SupplyChainImpactWinnersScopeRowsExpanded != nil && rows > 0 {
		i.SupplyChainImpactWinnersScopeRowsExpanded.Add(ctx, rows)
	}
}

// RecordSupplyChainImpactWinnersShardScopePairsDeferred counts scope pairs
// deferred by the per-tick supports-row budget on any shard (0..K-1) under
// sharded execution (#11964). Zero or negative counts record nothing. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx context.Context, deferred int64) {
	if i == nil || i.SupplyChainImpactWinnersShardScopePairsDeferred == nil || deferred <= 0 {
		return
	}
	i.SupplyChainImpactWinnersShardScopePairsDeferred.Add(ctx, deferred)
}

// RecordSupplyChainImpactWinnersDirtyLogScopeMarks sets the queued scope-mark
// count the gauge reports. It is safe on a nil receiver and from any
// goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersDirtyLogScopeMarks(marks int64) {
	if i == nil || i.supplyChainImpactWinnersScopeMarks == nil {
		return
	}
	i.supplyChainImpactWinnersScopeMarks.marks.Store(marks)
	i.supplyChainImpactWinnersScopeMarks.sampled.Store(true)
}

// RecordSupplyChainImpactWinnersFullSweepPrefold counts one prefold step. It
// is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepPrefold(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepPrefolds == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepPrefolds.Add(ctx, 1)
}
