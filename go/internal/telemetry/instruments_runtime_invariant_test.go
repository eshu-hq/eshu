// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectInvariantSums(t *testing.T, reader sdkmetric.Reader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	sums := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_runtime_invariant_violations_total" {
				continue
			}
			data, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("invariant violations data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range data.DataPoints {
				name := ""
				for _, attr := range point.Attributes.ToSlice() {
					if string(attr.Key) == MetricDimensionInvariant {
						name = attr.Value.String()
					}
				}
				if name == "" {
					t.Fatalf("invariant violation point has no %q attribute", MetricDimensionInvariant)
				}
				sums[name] += point.Value
			}
		}
	}
	return sums
}

// TestRecordInvariantViolation_CountsByAssertionName is the #12388 emission
// gate: each recorded name lands on its own invariant series, so an operator
// can tell which boundary broke without opening logs.
func TestRecordInvariantViolation_CountsByAssertionName(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	ctx := context.Background()
	RecordInvariantViolation(ctx, inst, "repositoryidentity.canonical_remote_key_valid")
	RecordInvariantViolation(ctx, inst, "repositoryidentity.canonical_remote_key_valid")
	RecordInvariantViolation(ctx, inst, "activation.lease_token_positive")

	sums := collectInvariantSums(t, reader)
	if sums["repositoryidentity.canonical_remote_key_valid"] != 2 {
		t.Fatalf("canonical_remote_key_valid sum = %v, want 2", sums["repositoryidentity.canonical_remote_key_valid"])
	}
	if sums["activation.lease_token_positive"] != 1 {
		t.Fatalf("lease_token_positive sum = %v, want 1", sums["activation.lease_token_positive"])
	}
}

// TestRecordInvariantViolation_NilSafe keeps lanes without a built registry
// running: a nil Instruments or a zero Instruments records nothing instead
// of panicking.
func TestRecordInvariantViolation_NilSafe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	RecordInvariantViolation(ctx, nil, "invariant.test_nil")
	RecordInvariantViolation(ctx, &Instruments{}, "invariant.test_nil")
}

// TestInvariantReporter_ForwardsName proves the production wiring constructor
// counts the reported assertion on the supplied instruments: the closure it
// returns is what runtimes hand to invariant.SetViolationReporter.
func TestInvariantReporter_ForwardsName(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	report := InvariantReporter(inst)
	report("repositoryidentity.canonical_remote_key_valid", "remote_present", true)

	sums := collectInvariantSums(t, reader)
	if sums["repositoryidentity.canonical_remote_key_valid"] != 1 {
		t.Fatalf("canonical_remote_key_valid sum = %v, want 1", sums["repositoryidentity.canonical_remote_key_valid"])
	}
}

// TestInvariantReporter_NilInstrumentsIsNoOp keeps a runtime whose
// instruments failed to build from crashing on the first violation: the
// reporter drops the report, leaving the invariant log record.
func TestInvariantReporter_NilInstrumentsIsNoOp(t *testing.T) {
	t.Parallel()
	report := InvariantReporter(nil)
	report("invariant.test_nil_reporter")
}

func TestRuntimeInvariantCounterDescriptionReferencesContractInvariant(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	RecordInvariantViolation(context.Background(), inst, "invariant.test_description")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_runtime_invariant_violations_total" {
				if !strings.Contains(m.Description, "go/internal/contract/invariant") {
					t.Fatalf("description = %q, want reference to go/internal/contract/invariant", m.Description)
				}
				return
			}
		}
	}
	t.Fatal("eshu_dp_runtime_invariant_violations_total metric not found")
}
