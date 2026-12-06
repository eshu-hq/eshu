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

// Closed target and outcome labels for #11943 Stage 2B-1 catalog/asset index
// sync, invalidation, and evaluation-mode telemetry.
const (
	SupplyChainImpactCatalogIndexTargetVulnCatalog = "vuln_catalog"
	SupplyChainImpactCatalogIndexTargetAssetKeys   = "asset_keys"

	SupplyChainImpactCatalogIndexSyncOutcomeWritten = "written"
	SupplyChainImpactCatalogIndexSyncOutcomeDeleted = "deleted"
	SupplyChainImpactCatalogIndexSyncOutcomeError   = "error"

	SupplyChainImpactAssetInvalidationSourcePackageIndex    = "package_index"
	SupplyChainImpactAssetInvalidationSourceCPEIndex        = "cpe_index"
	SupplyChainImpactAssetInvalidationSourceWinnersCVEOwner = "winners_cve_owner"
	SupplyChainImpactAssetInvalidationSourceTotal           = "total"

	SupplyChainImpactEvalModeLegacy                  = "legacy"
	SupplyChainImpactEvalModeAssetOwned              = "asset_owned"
	SupplyChainImpactEvalModeVulnIntelCutover        = "vuln_intel_cutover"
	SupplyChainImpactEvalModeVulnIntelCutoverRefused = "vuln_intel_cutover_refused"
)

// registerSupplyChainImpactAssetDirtyTriggerInstruments registers the #11943
// Stage 1 coalesced asset dirty-trigger and Stage 2B-1 catalog/asset index
// signals on inst. No label carries a scope, repository, or CVE id.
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
	if inst.SupplyChainImpactCatalogIndexSyncDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds",
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60),
		metric.WithDescription("Wall-clock duration of normalized vulnerability catalog and asset key index sync transactions, by target (vuln_catalog, asset_keys) (#11943 Stage 2B-1)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactCatalogIndexSyncDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactCatalogIndexSyncRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_catalog_index_sync_rows_total",
		metric.WithDescription("Rows written or deleted during normalized catalog and asset key index syncs, by target and outcome (#11943 Stage 2B-1)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactCatalogIndexSyncRows counter: %w", err)
	}
	if inst.SupplyChainImpactAssetInvalidationTargets, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_invalidation_targets_total",
		metric.WithDescription("Impacted asset scopes identified by set-based catalog-to-asset invalidation, by source (package_index, cpe_index, winners_cve_owner, total) (#11943 Stage 2B-1)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetInvalidationTargets counter: %w", err)
	}
	if inst.SupplyChainImpactEvaluationMode, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_evaluation_mode_total",
		metric.WithDescription("Supply-chain impact reducer passes executed, by closed evaluation mode (legacy, asset_owned, vuln_intel_cutover, vuln_intel_cutover_refused) (#11943 Stage 2B-1)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactEvaluationMode counter: %w", err)
	}
	if inst.SupplyChainImpactAssetIndexBackfillComplete, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_asset_index_backfill_complete",
		metric.WithDescription("Whether the Stage 2B-1 catalog and asset key index backfill markers have converged (1=complete, 0=incomplete) (#11943 Stage 2B-1)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetIndexBackfillComplete gauge: %w", err)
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

// RecordSupplyChainImpactCatalogIndexSyncDuration records the duration of a
// normalized catalog or asset key index sync transaction. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactCatalogIndexSyncDuration(ctx context.Context, target string, d time.Duration) {
	if i == nil || i.SupplyChainImpactCatalogIndexSyncDuration == nil || d < 0 {
		return
	}
	i.SupplyChainImpactCatalogIndexSyncDuration.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("target", target)))
}

// RecordSupplyChainImpactCatalogIndexSyncRows counts rows synced in a catalog
// or asset key index transaction under closed target and outcome labels. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactCatalogIndexSyncRows(ctx context.Context, target, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactCatalogIndexSyncRows == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactCatalogIndexSyncRows.Add(ctx, count, metric.WithAttributes(
		attribute.String("target", target),
		AttrOutcome(outcome),
	))
}

// RecordSupplyChainImpactAssetInvalidationTargets counts impacted asset scopes
// matched by set-based catalog-to-asset invalidation under source. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetInvalidationTargets(ctx context.Context, source string, count int64) {
	if i == nil || i.SupplyChainImpactAssetInvalidationTargets == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetInvalidationTargets.Add(ctx, count, metric.WithAttributes(AttrSource(source)))
}

// RecordSupplyChainImpactEvaluationMode counts one supply_chain_impact pass
// under its closed evaluation mode. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactEvaluationMode(ctx context.Context, mode string) {
	if i == nil || i.SupplyChainImpactEvaluationMode == nil {
		return
	}
	i.SupplyChainImpactEvaluationMode.Add(ctx, 1, metric.WithAttributes(attribute.String("mode", mode)))
}

// RecordSupplyChainImpactAssetIndexBackfillComplete sets the Stage 2B-1 index
// backfill readiness gauge (1=complete, 0=incomplete). Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetIndexBackfillComplete(ctx context.Context, complete bool) {
	if i == nil || i.SupplyChainImpactAssetIndexBackfillComplete == nil {
		return
	}
	var value int64
	if complete {
		value = 1
	}
	i.SupplyChainImpactAssetIndexBackfillComplete.Record(ctx, value)
}
