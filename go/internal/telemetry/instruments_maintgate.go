// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MetricDimensionLoop labels eshu_dp_reducer_maintenance_gate_pauses_total
// with the maintenance loop that was paused. Values are the closed loop
// names passed to maintgate.Gate.Acquire by cmd/reducer.
const MetricDimensionLoop = "loop"

// Maintenance gate pause reasons (#12922), recorded on MetricDimensionReason.
const (
	// MaintenanceGatePauseConcurrencyLimit means all gate slots were held.
	MaintenanceGatePauseConcurrencyLimit = "concurrency_limit"
	// MaintenanceGatePauseIndexBuild means an index build was active.
	MaintenanceGatePauseIndexBuild = "index_build"
	// MaintenanceGatePauseReplayLag means replica replay lag was too high.
	MaintenanceGatePauseReplayLag = "replay_lag"
	// MaintenanceGatePauseProbeError means the health probe failed closed.
	MaintenanceGatePauseProbeError = "probe_error"
)

// AttrLoop returns a loop attribute for maintenance-gate pause recording.
func AttrLoop(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionLoop, v)
}

// RecordMaintenanceGatePause counts one maintgate pause by loop and reason.
// It is nil-safe so gates constructed without instruments keep working.
func (inst *Instruments) RecordMaintenanceGatePause(ctx context.Context, loop, reason string) {
	if inst == nil || inst.ReducerMaintenanceGatePauses == nil {
		return
	}
	switch loop {
	case "package_manifest_backfill", "security_alert_key_backfill", "relationship_reference_key_backfill", "argocd_manifest_scope_index", "relationship_maintenance_backstop", "search_document_sweeper", "config_state_drift_catchup_sweeper", "secret_lines_repair", "infra_resource_entity_backfill", "cloud_resource_stamp_backfill", "cloud_resource_origin_backfill", "changed_since_link", "infra_inventory_reconcile", "config_artifact_walker", "graph_orphan_sweep", "code_value_flow_stale_cleanup", "search_vector_build", "collector_evidence_summary":
	default:
		return
	}
	switch reason {
	case MaintenanceGatePauseConcurrencyLimit, MaintenanceGatePauseIndexBuild,
		MaintenanceGatePauseReplayLag, MaintenanceGatePauseProbeError:
	default:
		return
	}
	inst.ReducerMaintenanceGatePauses.Add(ctx, 1, metric.WithAttributes(
		AttrLoop(loop),
		attribute.String(MetricDimensionReason, reason),
	))
}

func registerMaintenanceGateInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerMaintenanceGatePauses, err = meter.Int64Counter(
		"eshu_dp_reducer_maintenance_gate_pauses_total",
		metric.WithDescription("Reducer maintenance gate pauses by loop and reason (concurrency_limit, index_build, replay_lag, probe_error) (#12922); alert on a sustained probe_error rate"),
	); err != nil {
		return fmt.Errorf("register ReducerMaintenanceGatePauses counter: %w", err)
	}
	return nil
}

func registerMaintenanceGate() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionLoop)
}
