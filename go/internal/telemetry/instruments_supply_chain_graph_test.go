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

// TestSupplyChainGraphWritesContract pins the closed outcome set of
// eshu_dp_supply_chain_graph_writes_total (#12258), that NewInstruments
// registers it, and that a record lands with its family and outcome labels.
func TestSupplyChainGraphWritesContract(t *testing.T) {
	t.Parallel()
	if got, want := []string{
		SupplyChainGraphOutcomeEdgesDesired, SupplyChainGraphOutcomeAmbiguousSkipped,
		SupplyChainGraphOutcomeUndecodableSkipped, SupplyChainGraphOutcomeUnresolvedSkipped, SupplyChainGraphOutcomeNodesCreated,
		SupplyChainGraphOutcomeNodesDeleted, SupplyChainGraphOutcomeEdgesCreated,
		SupplyChainGraphOutcomeEdgesDeleted, SupplyChainGraphOutcomeFenceRejected, SupplyChainGraphOutcomeFailed,
	}, []string{
		"edges_desired", "ambiguous_skipped", "undecodable_skipped", "unresolved_skipped",
		"nodes_created", "nodes_deleted", "edges_created", "edges_deleted", "fence_rejected", "failed",
	}; !slices.Equal(got, want) {
		t.Fatalf("outcomes = %v, want the closed set %v", got, want)
	}

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.SupplyChainGraphWrites == nil {
		t.Fatal("SupplyChainGraphWrites counter not registered")
	}
	instruments.RecordSupplyChainGraphWrites(context.Background(), "cicd_graph", SupplyChainGraphOutcomeEdgesCreated, 3)
	instruments.RecordSupplyChainGraphWrites(context.Background(), "cicd_graph", SupplyChainGraphOutcomeEdgesDeleted, 0)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_graph_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				family, _ := point.Attributes.Value(MetricDimensionOwnershipFamily)
				outcome, _ := point.Attributes.Value(MetricDimensionOutcome)
				if family.AsString() != "cicd_graph" || outcome.AsString() != SupplyChainGraphOutcomeEdgesCreated {
					t.Fatalf("unexpected point labels family=%q outcome=%q", family.AsString(), outcome.AsString())
				}
				total += point.Value
			}
		}
	}
	if total != 3 {
		t.Fatalf("recorded total = %d, want 3 (a zero count must not record)", total)
	}
}

// TestGraphBridgeWritesContract pins that NewInstruments registers the
// #12263 graph bridge counter and that a record lands with its family and
// outcome labels.
func TestGraphBridgeWritesContract(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.GraphBridgeWrites == nil {
		t.Fatal("GraphBridgeWrites counter not registered")
	}
	if got, want := []string{GraphBridgeOutcomeExact, GraphBridgeOutcomeDerived, GraphBridgeOutcomeUnlinked}, []string{"exact", "derived", "unlinked"}; !slices.Equal(got, want) {
		t.Fatalf("bridge outcomes = %v, want %v", got, want)
	}
	instruments.RecordGraphBridgeWrites(context.Background(), "work_item_graph", SupplyChainGraphOutcomeAmbiguousSkipped, 2)
	instruments.RecordGraphBridgeWrites(context.Background(), "work_item_graph", SupplyChainGraphOutcomeFailed, 0)
	instruments.RecordGraphBridgeWrites(context.Background(), "incident_security_finding", GraphBridgeOutcomeExact, 3)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	gotByKey := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_graph_bridge_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				family, _ := point.Attributes.Value(MetricDimensionOwnershipFamily)
				outcome, _ := point.Attributes.Value(MetricDimensionOutcome)
				gotByKey[family.AsString()+"|"+outcome.AsString()] += point.Value
			}
		}
	}
	if gotByKey["work_item_graph|"+SupplyChainGraphOutcomeAmbiguousSkipped] != 2 ||
		gotByKey["incident_security_finding|"+GraphBridgeOutcomeExact] != 3 ||
		len(gotByKey) != 2 {
		t.Fatalf("recorded bridge counts = %v, want only work_item_graph=2 and incident_security_finding/exact=3", gotByKey)
	}
}
