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

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// sliceDecidedLog returns the one "aws carry-forward slice decided" record.
func sliceDecidedLog(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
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
	return record
}

func ageInstruments(t *testing.T) (*sdkmetric.ManualReader, *telemetry.Instruments) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("carry-age-clamp"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return reader, inst
}

// TestCarryZeroObservedAtExpiresWithoutAgeObservation pins the unknown-age
// case: a zero observed_at expires the slice, but now minus the zero time is
// about 9.2e9 seconds and is not an age. The histogram gets no observation and
// the log says the age is unknown instead of carrying a fabricated number.
func TestCarryZeroObservedAtExpiresWithoutAgeObservation(t *testing.T) {
	t.Parallel()
	reader, inst := ageInstruments(t)
	var buf bytes.Buffer
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: serviceRows("guardduty", 0, time.Time{})}}
	result, err := expiryCarrier(t, store, testMaxAge, inst, slog.New(slog.NewJSONHandler(&buf, nil))).
		Carry(context.Background(), testItem(), guardDutyThrottled(t), nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	assertNothingCarried(t, result, store)
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeExpired); got != 1 {
		t.Fatalf("slices_total{outcome=expired} = %d, want 1", got)
	}
	if count, sum, ok := carryHistogram(t, reader, OutcomeExpired, awsv1.ErrorClassThrottled); ok {
		t.Fatalf("age histogram observed count=%d sum=%v for a zero observed_at, want no observation", count, sum)
	}
	record := sliceDecidedLog(t, &buf)
	if _, present := record["carried_age_seconds"]; present {
		t.Fatalf("slice log = %v, want no carried_age_seconds for an unknown age", record)
	}
	if record["age_unknown"] != true || record["outcome"] != OutcomeExpired {
		t.Fatalf("slice log = %v, want outcome expired with age_unknown true", record)
	}
}

// TestCarryZeroObservedAtExpiresUnderAnyClock pins the explicit zero check:
// the age arithmetic alone would call a zero observed_at young when the clock
// is also near the zero time, so the slice must expire because its age cannot
// be known, not because the subtraction happened to overflow.
func TestCarryZeroObservedAtExpiresUnderAnyClock(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: serviceRows("guardduty", 0, time.Time{})}}
	carrier, err := NewCarrier(CarrierConfig{
		Store: store, ComponentID: testComponentID, MaxAge: testMaxAge,
		Now: func() time.Time { return time.Time{}.Add(time.Hour) },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	result, err := carrier.Carry(context.Background(), testItem(), guardDutyThrottled(t), nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	assertNothingCarried(t, result, store)
}

// TestCarryFutureObservedAtRecordsZeroAge pins the clamp: a row observed after
// the host clock (clock skew) carries, and its age is observed and logged as 0,
// never negative.
func TestCarryFutureObservedAtRecordsZeroAge(t *testing.T) {
	t.Parallel()
	reader, inst := ageInstruments(t)
	var buf bytes.Buffer
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: serviceRows("guardduty", 0, expiryNow.Add(3*time.Hour))}}
	result, err := expiryCarrier(t, store, testMaxAge, inst, slog.New(slog.NewJSONHandler(&buf, nil))).
		Carry(context.Background(), testItem(), guardDutyThrottled(t), nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 2 {
		t.Fatalf("Carry() carried %d facts, want both rows", len(result.Facts))
	}
	count, sum, ok := carryHistogram(t, reader, OutcomeCarried, awsv1.ErrorClassThrottled)
	if !ok || count != 1 || sum != 0 {
		t.Fatalf("age histogram carried = (count %d, sum %v, found %v), want one observation of 0", count, sum, ok)
	}
	record := sliceDecidedLog(t, &buf)
	if record["carried_age_seconds"] != float64(0) {
		t.Fatalf("slice log = %v, want carried_age_seconds 0", record)
	}
	if _, present := record["age_unknown"]; present {
		t.Fatalf("slice log = %v, want no age_unknown for a known age", record)
	}
}
