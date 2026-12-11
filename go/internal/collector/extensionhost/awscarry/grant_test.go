// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"errors"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// guardDutyStore returns one guardduty slice's finding and detector rows.
func guardDutyStore() *fakeStore {
	return &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		{
			SliceIndex: 0, FactKind: "cloud_security_finding", StableFactKey: "gd-1", SchemaVersion: "1.0.0",
			ObservedAt: testObservedAt, Payload: map[string]any{"source_service": "guardduty", "region": "us-east-1"},
		},
		{
			SliceIndex: 0, FactKind: "aws_resource", StableFactKey: "detector-1", SchemaVersion: "1.0.0",
			ObservedAt: testObservedAt, Payload: map[string]any{"service_kind": "guardduty", "region": "us-east-1"},
		},
	}}}
}

func guardDutyThrottled(t *testing.T) []facts.Envelope {
	t.Helper()
	return []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}
}

// carryCounter sums one carry counter's points whose outcome matches.
func carryCounter(t *testing.T, reader *sdkmetric.ManualReader, name, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				if value, _ := point.Attributes.Value("outcome"); value.AsString() == outcome {
					total += point.Value
				}
			}
		}
	}
	return total
}

// TestCarryRecordsGrantDeniedOutcome proves a slice whose every source row
// lost its live producer grant is reported as grant_denied, not as a slice
// with no source rows, and that the denied rows are counted.
func TestCarryRecordsGrantDeniedOutcome(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("carry-grant"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	carrier, err := NewCarrier(CarrierConfig{
		Store: guardDutyStore(), ComponentID: testComponentID, Instruments: inst,
		MaxAge: testMaxAge, Now: func() time.Time { return testObservedAt },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	denyAll := func(string, string) (bool, error) { return false, nil }
	result, err := carrier.Carry(context.Background(), testItem(), guardDutyThrottled(t), denyAll)
	if err != nil || len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() = %+v, %v, want nothing carried", result, err)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeGrantDenied); got != 1 {
		t.Fatalf("slices_total{outcome=grant_denied} = %d, want 1", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeNoSourceRows); got != 0 {
		t.Fatalf("slices_total{outcome=no_source_rows} = %d, want 0", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeGrantDenied); got != 2 {
		t.Fatalf("facts_total{outcome=grant_denied} = %d, want 2", got)
	}
}

// TestCarryGrantReadErrorIsRetryableAndTyped proves an unreadable grant set
// fails the carry with a typed, retryable error instead of silently
// carrying nothing.
func TestCarryGrantReadErrorIsRetryableAndTyped(t *testing.T) {
	t.Parallel()
	cause := errors.New("grant store unavailable")
	failing := func(string, string) (bool, error) { return false, cause }
	result, err := newTestCarrier(t, guardDutyStore()).Carry(context.Background(), testItem(), guardDutyThrottled(t), failing)
	if !errors.Is(err, cause) {
		t.Fatalf("Carry() error = %v, want the wrapped grant read cause", err)
	}
	var grantErr *GrantReadError
	if !errors.As(err, &grantErr) || grantErr.FailureClass() != FailureClassGrantRead || grantErr.TerminalFailure() {
		t.Fatalf("Carry() error = %#v, want retryable *GrantReadError", err)
	}
	if len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() result = %+v, want empty on error", result)
	}
}
