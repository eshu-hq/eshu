// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

type collectorCursorDecisionKey struct {
	collectorKind string
	outcome       string
}

func newCollectorCursorInstruments(t *testing.T) (*Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("collector-cursor"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func readCollectorCursorDecisions(t *testing.T, reader *sdkmetric.ManualReader) map[collectorCursorDecisionKey]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := make(map[collectorCursorDecisionKey]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_collector_cursor_decisions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("data type = %T, want Int64 sum", m.Data)
			}
			for _, point := range sum.DataPoints {
				key := collectorCursorDecisionKey{}
				for _, kv := range point.Attributes.ToSlice() {
					switch string(kv.Key) {
					case MetricDimensionCollectorKind:
						key.collectorKind = kv.Value.AsString()
					case MetricDimensionOutcome:
						key.outcome = kv.Value.AsString()
					default:
						t.Fatalf("unexpected label %q on collector cursor decisions counter", kv.Key)
					}
				}
				out[key] += point.Value
			}
		}
	}
	return out
}

func TestCollectorCursorOutcomeIsClosed(t *testing.T) {
	t.Parallel()

	outcomes := CollectorCursorOutcomes()
	want := []string{
		CollectorCursorOutcomeInjected,
		CollectorCursorOutcomeMiss,
		CollectorCursorOutcomeAdvanced,
		CollectorCursorOutcomeUnchangedShortCircuit,
		CollectorCursorOutcomeHeld,
		CollectorCursorOutcomeCASConflict,
		CollectorCursorOutcomeInvalidCursor,
		CollectorCursorOutcomeOther,
	}
	if len(outcomes) != len(want) {
		t.Fatalf("len(CollectorCursorOutcomes()) = %d, want %d", len(outcomes), len(want))
	}
	for i := range want {
		if outcomes[i] != want[i] {
			t.Fatalf("CollectorCursorOutcomes()[%d] = %q, want %q", i, outcomes[i], want[i])
		}
		if got := CollectorCursorOutcome(outcomes[i]); got != outcomes[i] {
			t.Fatalf("CollectorCursorOutcome(%q) = %q, want unchanged", outcomes[i], got)
		}
	}
	for _, unknown := range []string{"", "INJECTED", "scope-1", "W/\"etag\""} {
		if got := CollectorCursorOutcome(unknown); got != CollectorCursorOutcomeOther {
			t.Fatalf("CollectorCursorOutcome(%q) = %q, want %q", unknown, got, CollectorCursorOutcomeOther)
		}
	}
	outcomes[0] = "mutated"
	if CollectorCursorOutcomes()[0] == "mutated" {
		t.Fatal("CollectorCursorOutcomes returned backing array, want a copy")
	}
}

func TestCollectorCursorKindMatchesAllScopeKinds(t *testing.T) {
	t.Parallel()

	for _, kind := range scope.AllCollectorKinds() {
		if got := CollectorCursorKind(string(kind)); got != string(kind) {
			t.Fatalf("CollectorCursorKind(%q) = %q, want %q", kind, got, kind)
		}
	}
	for _, unknown := range []string{"", "repo", "hosted_vendor", "scope://arbitrary", "instance-1"} {
		if got := CollectorCursorKind(unknown); got != GenerationCollectorKindOther {
			t.Fatalf("CollectorCursorKind(%q) = %q, want %q", unknown, got, GenerationCollectorKindOther)
		}
	}
}

func TestRecordCollectorCursorDecisionEmitsClosedLabels(t *testing.T) {
	t.Parallel()

	inst, reader := newCollectorCursorInstruments(t)
	ctx := context.Background()

	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorTerraformState), CollectorCursorOutcomeInjected)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorTerraformState), CollectorCursorOutcomeUnchangedShortCircuit)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeMiss)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeAdvanced)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeHeld)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeCASConflict)
	inst.RecordCollectorCursorDecision(ctx, string(scope.CollectorJira), CollectorCursorOutcomeInvalidCursor)

	got := readCollectorCursorDecisions(t, reader)
	want := map[collectorCursorDecisionKey]int64{
		{"terraform_state", CollectorCursorOutcomeInjected}:              1,
		{"terraform_state", CollectorCursorOutcomeUnchangedShortCircuit}: 1,
		{"jira", CollectorCursorOutcomeMiss}:                             1,
		{"jira", CollectorCursorOutcomeAdvanced}:                         1,
		{"jira", CollectorCursorOutcomeHeld}:                             1,
		{"jira", CollectorCursorOutcomeCASConflict}:                      1,
		{"jira", CollectorCursorOutcomeInvalidCursor}:                    1,
	}
	if len(got) != len(want) {
		t.Fatalf("series = %v, want %v", got, want)
	}
	for key, wantVal := range want {
		if got[key] != wantVal {
			t.Fatalf("%+v = %d, want %d (all: %v)", key, got[key], wantVal, got)
		}
	}
}

func TestRecordCollectorCursorDecisionLabelSetIsBounded(t *testing.T) {
	t.Parallel()

	inst, reader := newCollectorCursorInstruments(t)
	ctx := context.Background()
	for i := range 500 {
		inst.RecordCollectorCursorDecision(
			ctx,
			fmt.Sprintf("scope-id-%d", i),
			fmt.Sprintf("W/\"etag-%d\"", i),
		)
	}

	got := readCollectorCursorDecisions(t, reader)
	wantKey := collectorCursorDecisionKey{
		collectorKind: GenerationCollectorKindOther,
		outcome:       CollectorCursorOutcomeOther,
	}
	if len(got) != 1 || got[wantKey] != 500 {
		t.Fatalf("hostile inputs produced %v, want single folded series {%+v: 500}", got, wantKey)
	}
}

func TestRecordCollectorCursorDecisionNilSafe(t *testing.T) {
	t.Parallel()

	var nilInst *Instruments
	nilInst.RecordCollectorCursorDecision(context.Background(), "jira", CollectorCursorOutcomeInjected)
	(&Instruments{}).RecordCollectorCursorDecision(context.Background(), "jira", CollectorCursorOutcomeInjected)
}
