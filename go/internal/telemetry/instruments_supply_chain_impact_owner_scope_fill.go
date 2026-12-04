// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Step outcomes of eshu_dp_supply_chain_impact_owner_scope_fill_steps_total (#11943 Stage 2A).
// The value set is closed.
const (
	// SupplyChainImpactOwnerScopeFillStepChunk is a step that filled (or skipped)
	// one chunk of supports whose owner_scope_id disagreed with the attribution expression.
	SupplyChainImpactOwnerScopeFillStepChunk = "chunk"
	// SupplyChainImpactOwnerScopeFillStepVerify is a step that ran a clean
	// verification slice that did not complete the marker.
	SupplyChainImpactOwnerScopeFillStepVerify = "verify"
	// SupplyChainImpactOwnerScopeFillStepGap is a verification slice that found a
	// support whose stored owner_scope_id disagreed with the attribution expression
	// and restarted the sweep.
	SupplyChainImpactOwnerScopeFillStepGap = "gap"
	// SupplyChainImpactOwnerScopeFillStepComplete is the step that set the marker.
	SupplyChainImpactOwnerScopeFillStepComplete = "complete"
	// SupplyChainImpactOwnerScopeFillStepFailed is a step that returned an error.
	SupplyChainImpactOwnerScopeFillStepFailed = "failed"
)

// Row outcomes of eshu_dp_supply_chain_impact_owner_scope_fill_rows_total.
const (
	// SupplyChainImpactOwnerScopeFillRowsFilled counts supports whose owner_scope_id
	// was updated by the fill.
	SupplyChainImpactOwnerScopeFillRowsFilled = "filled"
	// SupplyChainImpactOwnerScopeFillRowsSkipped counts supports a chunk left alone
	// because a concurrent writer already filled them.
	SupplyChainImpactOwnerScopeFillRowsSkipped = "skipped"
)

// Pause reasons of eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total.
// The value set is closed.
const (
	// SupplyChainImpactOwnerScopeFillPauseReplayLag is a pause because replica
	// replay lag was over the limit.
	SupplyChainImpactOwnerScopeFillPauseReplayLag = "replay_lag"
	// SupplyChainImpactOwnerScopeFillPauseFreeDisk is a pause because free disk
	// was under the limit.
	SupplyChainImpactOwnerScopeFillPauseFreeDisk = "free_disk"
	// SupplyChainImpactOwnerScopeFillPauseDiskUnreadable is a pause because a free
	// disk limit is set and no reading is available.
	SupplyChainImpactOwnerScopeFillPauseDiskUnreadable = "disk_unreadable"
	// SupplyChainImpactOwnerScopeFillPauseIndexBuild is a pause because an index
	// build was running (pg_stat_progress_create_index not empty).
	SupplyChainImpactOwnerScopeFillPauseIndexBuild = "index_build"
	// SupplyChainImpactOwnerScopeFillPauseProbeError is a pause because a pause
	// condition could not be read; an unreadable condition is never taken as clear.
	SupplyChainImpactOwnerScopeFillPauseProbeError = "probe_error"
)

func registerSupplyChainImpactOwnerScopeFillInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactOwnerScopeFillSteps, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_owner_scope_fill_steps_total",
		metric.WithDescription("Owner-scope fill steps by outcome (chunk, verify, gap, complete, failed) (#11943 Stage 2A). Each chunk step updates at most 500 supports of one scope generation under its conflict-domain lock."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactOwnerScopeFillSteps counter: %w", err)
	}
	if inst.SupplyChainImpactOwnerScopeFillRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_owner_scope_fill_rows_total",
		metric.WithDescription("Supports the owner-scope fill updated (filled) or left alone because a concurrent writer already filled them (skipped) (#11943 Stage 2A)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactOwnerScopeFillRows counter: %w", err)
	}
	if inst.SupplyChainImpactOwnerScopeFillPauses, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total",
		metric.WithDescription("Owner-scope fill passes held back by a pause condition, by reason (replay_lag, free_disk, disk_unreadable, index_build, probe_error) (#11943 Stage 2A)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactOwnerScopeFillPauses counter: %w", err)
	}
	if inst.SupplyChainImpactOwnerScopeFillComplete, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_owner_scope_fill_complete",
		metric.WithDescription("1 once the owner-scope fill marker is set (a clean verification found no support whose stored owner_scope_id disagrees with its attribution expression), else 0 (#11943 Stage 2A)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactOwnerScopeFillComplete gauge: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactOwnerScopeFillStep counts one fill step under outcome
// (one of the SupplyChainImpactOwnerScopeFillStep* constants). Nil-safe.
func (i *Instruments) RecordSupplyChainImpactOwnerScopeFillStep(ctx context.Context, outcome string) {
	if i == nil || i.SupplyChainImpactOwnerScopeFillSteps == nil {
		return
	}
	i.SupplyChainImpactOwnerScopeFillSteps.Add(ctx, 1, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactOwnerScopeFillRows counts rows under outcome (filled or
// skipped); a zero or negative count records nothing. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactOwnerScopeFillRows(ctx context.Context, outcome string, rows int64) {
	if i == nil || i.SupplyChainImpactOwnerScopeFillRows == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactOwnerScopeFillRows.Add(ctx, rows, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactOwnerScopeFillPause counts one held-back pass under reason
// (one of the SupplyChainImpactOwnerScopeFillPause* constants). Nil-safe.
func (i *Instruments) RecordSupplyChainImpactOwnerScopeFillPause(ctx context.Context, reason string) {
	if i == nil || i.SupplyChainImpactOwnerScopeFillPauses == nil {
		return
	}
	i.SupplyChainImpactOwnerScopeFillPauses.Add(ctx, 1, metric.WithAttributes(AttrReason(reason)))
}

// RecordSupplyChainImpactOwnerScopeFillComplete sets the marker-complete gauge.
// Nil-safe.
func (i *Instruments) RecordSupplyChainImpactOwnerScopeFillComplete(ctx context.Context, complete bool) {
	if i == nil || i.SupplyChainImpactOwnerScopeFillComplete == nil {
		return
	}
	var value int64
	if complete {
		value = 1
	}
	i.SupplyChainImpactOwnerScopeFillComplete.Record(ctx, value)
}
