// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry // Consolidated test coverage for the runtime domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_completion_wake_test.go (issue #13610). ---

// TestCompletionWakeContract pins the closed outcome value set of
// eshu_dp_reducer_completion_wake_total (#8294) and that NewInstruments
// registers the counter.
func TestCompletionWakeContract(t *testing.T) {
	t.Parallel()

	if got, want := []string{
		CompletionWakeOutcomeReopened,
		CompletionWakeOutcomeNoop,
		CompletionWakeOutcomeContention,
		CompletionWakeOutcomeError,
	}, []string{"reopened", "noop", "contention", "error"}; !slices.Equal(got, want) {
		t.Fatalf("completion wake outcomes = %v, want the closed set %v", got, want)
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ReducerCompletionWake == nil {
		t.Fatal("ReducerCompletionWake counter not registered")
	}
}

// --- Consolidated from instruments_operator_retirement_test.go (issue #13610). ---

func TestNewInstrumentsRegistersRepositoryRetirementRunnerCounters(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	if inst.RepositoryRetirementRunnerClaims == nil || inst.RepositoryRetirementRunnerHeartbeats == nil ||
		inst.RepositoryRetirementRunnerStages == nil {
		t.Fatal("repository retirement runner counters were not registered")
	}
	ctx := context.Background()
	inst.RepositoryRetirementRunnerClaims.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "claimed")))
	inst.RepositoryRetirementRunnerHeartbeats.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "renewed")))
	inst.RepositoryRetirementRunnerStages.Add(ctx, 1, metric.WithAttributes(
		attribute.String("stage", "quiesce"), attribute.String("outcome", "advanced")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"eshu_dp_repository_retirement_runner_claims_total",
		"eshu_dp_repository_retirement_runner_heartbeats_total",
		"eshu_dp_repository_retirement_runner_stages_total",
	} {
		if !seen[name] {
			t.Fatalf("metric %q not collected; saw %v", name, seen)
		}
	}
}

// --- Consolidated from instruments_own_gate_wake_test.go (issue #13610). ---

// TestOwnGateWakeContract pins the closed site and outcome value sets of
// eshu_dp_reducer_own_gate_wake_total (#7597), its site dimension key, and
// that NewInstruments registers the counter.
func TestOwnGateWakeContract(t *testing.T) {
	t.Parallel()

	if got, want := []string{OwnGateWakeSiteActivation, OwnGateWakeSiteFail}, []string{"activation", "fail"}; !slices.Equal(got, want) {
		t.Fatalf("own-gate wake sites = %v, want the closed set %v", got, want)
	}
	if got, want := []string{OwnGateWakeOutcomeReopened, OwnGateWakeOutcomeNoop, OwnGateWakeOutcomeError},
		[]string{"reopened", "noop", "error"}; !slices.Equal(got, want) {
		t.Fatalf("own-gate wake outcomes = %v, want the closed set %v", got, want)
	}
	if MetricDimensionSite != "site" {
		t.Fatalf("MetricDimensionSite = %q, want %q", MetricDimensionSite, "site")
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionSite) {
		t.Fatalf("MetricDimensionKeys() missing %q", MetricDimensionSite)
	}
	if attr := AttrOwnGateWakeSite(OwnGateWakeSiteFail); string(attr.Key) != "site" || attr.Value.AsString() != "fail" {
		t.Fatalf("AttrOwnGateWakeSite = %v, want site=fail", attr)
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ReducerOwnGateWake == nil {
		t.Fatal("ReducerOwnGateWake counter not registered")
	}
}

// --- Consolidated from instruments_runtime_invariant_test.go (issue #13610). ---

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
