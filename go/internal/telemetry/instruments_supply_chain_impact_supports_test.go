// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestRecordSupplyChainImpactFactWriteRejected proves the rejected-write
// counter counts one per call with no label (no scope, generation or fact id
// can reach it) and is safe on a nil receiver and on a bare Instruments.
func TestRecordSupplyChainImpactFactWriteRejected(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactFactWriteRejected(ctx)
	inst.RecordSupplyChainImpactFactWriteRejected(ctx)

	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactFactWriteRejected(ctx)
	(&Instruments{}).RecordSupplyChainImpactFactWriteRejected(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_fact_write_rejected_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_fact_write_rejected_total is not registered")
	}
	if total != 2 || attributes != 0 {
		t.Fatalf("rejected counter = %d with %d attributes, want 2 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactStoredKeyMissing proves the stored-key-missing
// counter adds the rows it is given with no label, ignores zero and negative
// counts, and is safe on a nil receiver and on an unregistered Instruments.
func TestRecordSupplyChainImpactStoredKeyMissing(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 3)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 2)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, 0)
	inst.RecordSupplyChainImpactStoredKeyMissing(ctx, -4)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactStoredKeyMissing(ctx, 9)
	(&Instruments{}).RecordSupplyChainImpactStoredKeyMissing(ctx, 9)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_stored_key_missing_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_stored_key_missing_total is not registered")
	}
	if total != 5 || attributes != 0 {
		t.Fatalf("stored key missing counter = %d with %d attributes, want 5 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactStoredKeyFallback proves the cold pre-350 read meter
// (#11415) adds the rows it is given with no label, ignores zero and negative
// counts, and is safe on a nil receiver and on an unregistered Instruments.
func TestRecordSupplyChainImpactStoredKeyFallback(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 14000)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 6)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 0)
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, -4)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactStoredKeyFallback(ctx, 9)
	(&Instruments{}).RecordSupplyChainImpactStoredKeyFallback(ctx, 9)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	var attributes int
	var found bool
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_stored_key_fallback_total" {
				continue
			}
			found = true
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += point.Value
				attributes += point.Attributes.Len()
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_supply_chain_impact_stored_key_fallback_total is not registered")
	}
	if total != 14006 || attributes != 0 {
		t.Fatalf("stored key fallback counter = %d with %d attributes, want 14006 with none", total, attributes)
	}
}

// TestRecordSupplyChainImpactFactWriteStopArmed pins the armed gauge: 1 while the trigger reads
// enabled, 0 after it reads disabled, no attributes (so no scope or generation id can reach it), and
// safe on a nil receiver and an Instruments that did not register it.
func TestRecordSupplyChainImpactFactWriteStopArmed(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactFactWriteStopArmed(ctx, true)
	(&Instruments{}).RecordSupplyChainImpactFactWriteStopArmed(ctx, true)

	read := func() (value int64, attributes int) {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("collect: %v", err)
		}
		found := false
		for _, scope := range rm.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != "eshu_dp_supply_chain_impact_fact_write_stop_armed" {
					continue
				}
				found = true
				for _, point := range m.Data.(metricdata.Gauge[int64]).DataPoints {
					value, attributes = point.Value, point.Attributes.Len()
				}
			}
		}
		if !found {
			t.Fatal("eshu_dp_supply_chain_impact_fact_write_stop_armed was not recorded")
		}
		return value, attributes
	}
	inst.RecordSupplyChainImpactFactWriteStopArmed(ctx, true)
	if value, attributes := read(); value != 1 || attributes != 0 {
		t.Fatalf("armed gauge = %d with %d attributes, want 1 with none", value, attributes)
	}
	inst.RecordSupplyChainImpactFactWriteStopArmed(ctx, false)
	if value, _ := read(); value != 0 {
		t.Fatalf("armed gauge = %d after the trigger read disabled, want 0", value)
	}
}

func TestSupplyChainImpactSupportsFallbackRegistrationAndRetiredFillAbsence(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactStoredKeyFallback(ctx, 1)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	seen := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		"eshu_dp_supply_chain_impact_stored_key_fallback_total",
	} {
		if !seen[want] {
			t.Fatalf("expected metric %q to be registered", want)
		}
	}
	for _, retired := range []string{
		"eshu_dp_supply_chain_impact_stable_key_fill_steps_total",
		"eshu_dp_supply_chain_impact_key_presence_fill_steps_total",
		"eshu_dp_supply_chain_impact_owner_scope_fill_steps_total",
		// The Gen-1 supports backfill signals, retired in #12921.
		"eshu_dp_supply_chain_impact_supports_backfill_steps_total",
		"eshu_dp_supply_chain_impact_supports_backfill_step_duration_seconds",
		"eshu_dp_supply_chain_impact_supports_backfill_ready",
		"eshu_dp_supply_chain_impact_supports_dirty_scopes",
		"eshu_dp_supply_chain_impact_supports_backfill_last_success_timestamp_seconds",
		"eshu_dp_supply_chain_impact_supports_backfill_verify_slices_total",
		"eshu_dp_supply_chain_impact_supports_backfill_verify_slice_duration_seconds",
	} {
		if seen[retired] {
			t.Fatalf("retired metric %q must not be registered", retired)
		}
	}
}
