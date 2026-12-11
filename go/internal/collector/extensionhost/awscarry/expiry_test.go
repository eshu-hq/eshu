// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// expiryNow is the host clock the expiry tests run against.
var expiryNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// expiryCarrier builds a carrier bounded at maxAge against expiryNow.
func expiryCarrier(t *testing.T, store Store, maxAge time.Duration, inst *telemetry.Instruments, logger *slog.Logger) *Carrier {
	t.Helper()
	carrier, err := NewCarrier(CarrierConfig{
		Store: store, ComponentID: testComponentID, Instruments: inst, Logger: logger,
		MaxAge: maxAge, Now: func() time.Time { return expiryNow },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	return carrier
}

// serviceRows returns a finding and a resource row for service observed at
// observedAt, both for slice sliceIndex.
func serviceRows(service string, sliceIndex int, observedAt time.Time) []StoredFact {
	return []StoredFact{
		{
			SliceIndex: sliceIndex, FactKind: "cloud_security_finding", StableFactKey: service + "-finding",
			SchemaVersion: "1.0.0", ObservedAt: observedAt,
			Payload: map[string]any{"source_service": service, "region": "us-east-1"},
		},
		{
			SliceIndex: sliceIndex, FactKind: "aws_resource", StableFactKey: service + "-resource",
			SchemaVersion: "1.0.0", ObservedAt: observedAt,
			Payload: map[string]any{"service_kind": service, "region": "us-east-1"},
		},
	}
}

func assertNothingCarried(t *testing.T, result Result, store *fakeStore) {
	t.Helper()
	if len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() = %d facts, writer armed %v; want no facts and a nil StateWriter",
			len(result.Facts), result.StateWriter != nil)
	}
	if len(store.verifications) != 0 {
		t.Fatalf("verification writers built = %d, want none for an expired slice", len(store.verifications))
	}
}

// TestCarryExpiresSliceOlderThanMaxAge is proof P1: a slice whose rows were
// last observed more than MaxAge ago carries nothing and arms no writer, for
// the AWS collector's throttled and claim-budget-exhausted goldens alike. The
// carry never branches on the provider error code.
func TestCarryExpiresSliceOlderThanMaxAge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		file      string
		wantClass string
	}{
		{file: "aws_warning_loader_failed_throttled.json", wantClass: awsv1.ErrorClassThrottled},
		{file: "aws_warning_loader_failed_budget_exhausted.json", wantClass: awsv1.ErrorClassNetworkTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("carry-expiry"))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			store := &fakeStore{source: Source{
				GenerationID: "gen-old",
				Facts:        serviceRows("inspector2", 0, expiryNow.Add(-testMaxAge-time.Hour)),
			}}
			carrier := expiryCarrier(t, store, testMaxAge, inst, nil)
			result, err := carrier.Carry(context.Background(), testItem(),
				[]facts.Envelope{goldenWarning(t, tc.file)}, nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			assertNothingCarried(t, result, store)
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeExpired); got != 1 {
				t.Fatalf("slices_total{outcome=expired} = %d, want 1", got)
			}
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeExpired); got != 2 {
				t.Fatalf("facts_total{outcome=expired} = %d, want the 2 dropped rows", got)
			}
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeCarried); got != 0 {
				t.Fatalf("facts_total{outcome=carried} = %d, want 0 for an expired slice", got)
			}
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeCarried); got != 0 {
				t.Fatalf("slices_total{outcome=carried} = %d, want 0 for an expired slice", got)
			}
		})
	}
}

// TestCarryAgeBoundaryIsStrictlyGreaterThanMaxAge is proof P2: a slice exactly
// MaxAge old still carries, one nanosecond older expires, and a zero
// observed_at (age unknowable) expires. The oldest carryable row decides for
// the whole slice.
func TestCarryAgeBoundaryIsStrictlyGreaterThanMaxAge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		observedAt time.Time
		wantCarry  bool
	}{
		{name: "equal to max age carries", observedAt: expiryNow.Add(-testMaxAge), wantCarry: true},
		{name: "max age plus one nanosecond expires", observedAt: expiryNow.Add(-testMaxAge - time.Nanosecond)},
		{name: "one nanosecond inside max age carries", observedAt: expiryNow.Add(-testMaxAge + time.Nanosecond), wantCarry: true},
		{name: "zero observed_at expires", observedAt: time.Time{}},
		{name: "future observed_at carries", observedAt: expiryNow.Add(time.Hour), wantCarry: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: serviceRows("guardduty", 0, tc.observedAt)}}
			result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(), guardDutyThrottled(t), nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if !tc.wantCarry {
				assertNothingCarried(t, result, store)
				return
			}
			if len(result.Facts) != 2 || result.StateWriter == nil {
				t.Fatalf("Carry() = %d facts writer %v, want both rows carried", len(result.Facts), result.StateWriter != nil)
			}
		})
	}
}

// TestCarryOldestCarryableRowDecidesTheWholeSlice proves the bound is per
// slice, all rows or none: one stale row expires its fresh sibling, while a
// stale row that is not carryable (own fact wins, or the live grant is
// revoked) does not count.
func TestCarryOldestCarryableRowDecidesTheWholeSlice(t *testing.T) {
	t.Parallel()
	stale := expiryNow.Add(-testMaxAge - time.Hour)
	fresh := expiryNow.Add(-time.Hour)

	t.Run("stale carryable row expires fresh sibling", func(t *testing.T) {
		t.Parallel()
		rows := serviceRows("guardduty", 0, fresh)
		rows[0].ObservedAt = stale
		store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: rows}}
		result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(), guardDutyThrottled(t), nil)
		if err != nil {
			t.Fatalf("Carry() error = %v", err)
		}
		assertNothingCarried(t, result, store)
	})
	t.Run("stale row the admitter denies does not count", func(t *testing.T) {
		t.Parallel()
		rows := serviceRows("guardduty", 0, fresh)
		rows[0].ObservedAt = stale
		store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: rows}}
		admit := func(kind, _ string) (bool, error) { return kind != "cloud_security_finding", nil }
		result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(), guardDutyThrottled(t), admit)
		if err != nil {
			t.Fatalf("Carry() error = %v", err)
		}
		if len(result.Facts) != 1 || result.Facts[0].FactKind != "aws_resource" {
			t.Fatalf("Carry() = %+v, want only the fresh admitted resource", result.Facts)
		}
	})
}

// TestCarryMixedSlicesCarryFreshAndExpireStale is proof P3: of two failed
// slices only the fresh one carries, and the verification writer is armed for
// that slice alone.
func TestCarryMixedSlicesCarryFreshAndExpireStale(t *testing.T) {
	t.Parallel()
	rows := append(serviceRows("guardduty", 0, expiryNow.Add(-time.Hour)),
		serviceRows("securityhub", 1, expiryNow.Add(-testMaxAge-time.Hour))...)
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: rows}}
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		warningFact(t, "securityhub", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
	}
	result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 2 {
		t.Fatalf("carried %d facts, want the 2 fresh guardduty rows: %+v", len(result.Facts), result.Facts)
	}
	for _, envelope := range result.Facts {
		if envelope.StableFactKey != "guardduty-finding" && envelope.StableFactKey != "guardduty-resource" {
			t.Fatalf("carried %s from the expired securityhub slice", envelope.StableFactKey)
		}
	}
	if result.StateWriter == nil || len(store.verifications) != 1 {
		t.Fatalf("writer armed %v verifications %d, want exactly one", result.StateWriter != nil, len(store.verifications))
	}
	markers := store.verifications[0].Markers
	if len(markers) != 1 || markers[0].ServiceKind != "guardduty" || markers[0].CarriedFacts != 2 {
		t.Fatalf("markers = %+v, want a single guardduty marker with 2 carried facts", markers)
	}
}

// carryHistogram returns the count and sum of the age histogram points whose
// outcome and failure_class match; the second result reports whether any
// point matched.
func carryHistogram(t *testing.T, reader *sdkmetric.ManualReader, outcome, failureClass string) (uint64, float64, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var count uint64
	var sum float64
	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if m.Name != "eshu_dp_aws_carry_forward_age_seconds" || !ok {
				continue
			}
			for _, point := range hist.DataPoints {
				got, _ := point.Attributes.Value("outcome")
				class, _ := point.Attributes.Value("failure_class")
				if got.AsString() == outcome && class.AsString() == failureClass {
					count += point.Count
					sum += point.Sum
					found = true
				}
			}
		}
	}
	return count, sum, found
}

// TestCarryObservesAgeForCarriedAndExpiredSlices is the carrier half of P8:
// one age observation per slice that had carryable rows, labeled by outcome,
// and an expired slice adds nothing to the carried counters.
func TestCarryObservesAgeForCarriedAndExpiredSlices(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("carry-age"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	rows := append(serviceRows("guardduty", 0, expiryNow.Add(-2*time.Hour)),
		serviceRows("securityhub", 1, expiryNow.Add(-100*time.Hour))...)
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: rows}}
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		warningFact(t, "securityhub", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
	}
	if _, err := expiryCarrier(t, store, testMaxAge, inst, nil).Carry(context.Background(), testItem(), own, nil); err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	count, sum, ok := carryHistogram(t, reader, OutcomeCarried, awsv1.ErrorClassThrottled)
	if !ok || count != 1 || sum != (2*time.Hour).Seconds() {
		t.Fatalf("age{carried,throttled} = count %d sum %v found %v, want one 7200 s observation", count, sum, ok)
	}
	count, sum, ok = carryHistogram(t, reader, OutcomeExpired, awsv1.ErrorClassNetworkTimeout)
	if !ok || count != 1 || sum != (100*time.Hour).Seconds() {
		t.Fatalf("age{expired,network_timeout} = count %d sum %v found %v, want one 360000 s observation", count, sum, ok)
	}
	if _, _, ok := carryHistogram(t, reader, OutcomeCarried, awsv1.ErrorClassNetworkTimeout); ok {
		t.Fatal("expired network_timeout slice also observed under outcome=carried")
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeCarried); got != 2 {
		t.Fatalf("facts_total{outcome=carried} = %d, want only the 2 fresh rows", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeExpired); got != 2 {
		t.Fatalf("facts_total{outcome=expired} = %d, want the 2 dropped rows", got)
	}
}

// TestCarrySliceLogNamesAgeBoundAndErrorCode proves the per-slice log line
// carries the age the decision used, the bound, and the provider error code,
// for an expired slice (the alert-triage case).
func TestCarrySliceLogNamesAgeBoundAndErrorCode(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	store := &fakeStore{source: Source{
		GenerationID: "gen-old", Facts: serviceRows("inspector2", 0, expiryNow.Add(-100*time.Hour)),
	}}
	_, err := expiryCarrier(t, store, testMaxAge, nil, logger).Carry(context.Background(), testItem(),
		[]facts.Envelope{goldenWarning(t, "aws_warning_loader_failed_budget_exhausted.json")}, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	var record map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var candidate map[string]any
		if err := json.Unmarshal(line, &candidate); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if candidate["msg"] == "aws carry-forward slice decided" {
			record = candidate
		}
	}
	if record == nil {
		t.Fatalf("no slice decided log in %s", buf.String())
	}
	if record["outcome"] != OutcomeExpired || record["error_code"] != "ClaimBudgetExhausted" ||
		record["carried_age_seconds"] != (100*time.Hour).Seconds() || record["max_age_seconds"] != testMaxAge.Seconds() {
		t.Fatalf("slice log = %v, want expired, ClaimBudgetExhausted, age 360000 s, bound 259200 s", record)
	}
}
