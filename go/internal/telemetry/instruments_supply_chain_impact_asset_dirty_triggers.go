// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Closed outcome labels for eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total.
const (
	// SupplyChainImpactAssetDirtyTriggerOutcomeInserted counts a newly created
	// coalesced dirty-trigger row for an asset scope.
	SupplyChainImpactAssetDirtyTriggerOutcomeInserted = "inserted"
	// SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced counts a trigger folded
	// into an existing dirty-trigger row (either in-batch or via ON CONFLICT).
	SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced = "coalesced"
	// SupplyChainImpactAssetDirtyTriggerOutcomeError counts a failed enqueue call.
	SupplyChainImpactAssetDirtyTriggerOutcomeError = "error"
)

// Closed outcome labels for eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total.
const (
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted counts a CAS
	// delete that matched the observed dirty_version and removed the row.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted = "completed"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued counts a CAS
	// delete that matched 0 rows because a concurrent update bumped dirty_version
	// while the worker still owned the claim lease (preserving the wake for a
	// follow-up pass after ReleaseAssetDirtyTriggerClaim succeeded).
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued = "requeued"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost counts a claimed
	// CAS delete that matched 0 rows because the worker no longer owned the lease
	// (expired/taken over or completed+reinserted ABA), confirmed when
	// ReleaseAssetDirtyTriggerClaim also matched 0 rows.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost = "lease_lost"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError counts a failed CAS
	// delete or post-miss lease release call.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError = "error"
)

// registerSupplyChainImpactAssetDirtyTriggerInstruments registers the #11943
// Stage 1 coalesced asset dirty-trigger signals on inst. No label carries a
// scope, repository, or CVE id.
func registerSupplyChainImpactAssetDirtyTriggerInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactAssetDirtyTriggersEnqueued, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		metric.WithDescription("Supply-chain impact coalesced asset dirty triggers enqueued, by outcome (inserted, coalesced, error) (#11943)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersEnqueued counter: %w", err)
	}
	if inst.SupplyChainImpactAssetDirtyTriggersCompleted, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		metric.WithDescription("Supply-chain impact asset dirty-trigger CAS completion attempts, by outcome (completed, requeued, lease_lost, error) (#11943)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersCompleted counter: %w", err)
	}
	if inst.SupplyChainImpactAssetDirtyTriggersBacklogDepth, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
		metric.WithDescription("Current number of pending coalesced rows in supply_chain_impact_asset_dirty_triggers (#11943)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersBacklogDepth gauge: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactAssetDirtyTriggersEnqueued records count enqueued or
// coalesced asset dirty triggers under outcome. Nil-safe and ignores non-positive counts.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx context.Context, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersEnqueued == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersEnqueued.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactAssetDirtyTriggersCompleted records count CAS delete
// outcomes (completed, requeued, lease_lost, error) for asset dirty triggers. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx context.Context, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersCompleted == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersCompleted.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth records the current
// pending row count in supply_chain_impact_asset_dirty_triggers. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx context.Context, depth int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersBacklogDepth == nil || depth < 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersBacklogDepth.Record(ctx, depth)
}
