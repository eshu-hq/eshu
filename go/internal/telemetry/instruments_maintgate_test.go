// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestMaintenanceGatePauseContract(t *testing.T) {
	t.Parallel()
	if MetricDimensionLoop != "loop" {
		t.Fatalf("MetricDimensionLoop = %q, want loop", MetricDimensionLoop)
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionLoop) {
		t.Fatalf("MetricDimensionKeys() missing %q", MetricDimensionLoop)
	}
	reasons := []string{MaintenanceGatePauseConcurrencyLimit, MaintenanceGatePauseIndexBuild, MaintenanceGatePauseReplayLag, MaintenanceGatePauseProbeError}
	if want := []string{"concurrency_limit", "index_build", "replay_lag", "probe_error"}; !slices.Equal(reasons, want) {
		t.Fatalf("reasons = %v, want %v", reasons, want)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.ReducerMaintenanceGatePauses == nil {
		t.Fatal("ReducerMaintenanceGatePauses not registered")
	}
	inst.RecordMaintenanceGatePause(context.Background(), "search_document_sweeper", MaintenanceGatePauseProbeError)
	inst.RecordMaintenanceGatePause(context.Background(), "search_document_sweeper", "bogus")
	var nilInst *Instruments
	nilInst.RecordMaintenanceGatePause(context.Background(), "x", MaintenanceGatePauseProbeError)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var found int64 = -1
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_maintenance_gate_pauses_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) != 1 {
				t.Fatalf("points = %d, want 1 (bogus reason dropped)", len(sum.DataPoints))
			}
			found = sum.DataPoints[0].Value
			loop, _ := sum.DataPoints[0].Attributes.Value(MetricDimensionLoop)
			reason, _ := sum.DataPoints[0].Attributes.Value(MetricDimensionReason)
			if loop.AsString() != "search_document_sweeper" || reason.AsString() != "probe_error" {
				t.Fatalf("attrs loop=%q reason=%q", loop.AsString(), reason.AsString())
			}
		}
	}
	if found != 1 {
		t.Fatalf("counter = %d, want 1", found)
	}
}

func TestMaintenanceGatePauseLoopAllowlist(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	valid := []string{"package_manifest_backfill", "security_alert_key_backfill", "relationship_reference_key_backfill", "argocd_manifest_scope_index", "relationship_maintenance_backstop", "search_document_sweeper", "config_state_drift_catchup_sweeper", "secret_lines_repair", "infra_resource_entity_backfill", "cloud_resource_stamp_backfill", "cloud_resource_origin_backfill", "changed_since_link", "infra_inventory_reconcile", "config_artifact_walker", "graph_orphan_sweep", "code_value_flow_stale_cleanup", "search_vector_build", "collector_evidence_summary"}
	for _, loop := range valid {
		inst.RecordMaintenanceGatePause(context.Background(), loop, MaintenanceGatePauseReplayLag)
	}
	for _, loop := range []string{"", "bogus", "search_document_sweeper ", "SEARCH_DOCUMENT_SWEEPER", "loop_index"} {
		inst.RecordMaintenanceGatePause(context.Background(), loop, MaintenanceGatePauseReplayLag)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_maintenance_gate_pauses_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				loop, _ := dp.Attributes.Value(MetricDimensionLoop)
				got[loop.AsString()] = dp.Value
			}
		}
	}
	if len(got) != len(valid) {
		t.Fatalf("recorded loops = %v, want exactly %v", got, valid)
	}
	for _, loop := range valid {
		if got[loop] != 1 {
			t.Fatalf("loop %q = %d, want 1 (all: %v)", loop, got[loop], got)
		}
	}
}
