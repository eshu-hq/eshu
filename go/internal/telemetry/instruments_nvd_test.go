// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated test coverage for the nvd domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_nvd_baseline_test.go (issue #13610). ---

func testBaselineInstruments(t *testing.T) (*Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

func collectedCounterNames(t *testing.T, reader *sdkmetric.ManualReader) map[string]bool {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	names := make(map[string]bool)
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			names[metric.Name] = true
		}
	}
	return names
}

// TestInstrumentsRegisterNVDBaselineSignals is the R8 registration cell:
// the baseline advance counter, plan counter, trip counter, and dirty
// gauges exist after construction, so emission sites never record into a
// nil meter.
func TestInstrumentsRegisterNVDBaselineSignals(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	if instruments.NVDBaselineAdvances == nil {
		t.Error("NVDBaselineAdvances = nil, want the advance counter registered")
	}
	if instruments.NVDBaselinePlans == nil {
		t.Error("NVDBaselinePlans = nil, want the plan counter registered")
	}
	if instruments.NVDBaselineTripTransitions == nil {
		t.Error("NVDBaselineTripTransitions = nil, want the trip counter registered")
	}
	if instruments.NVDBaselineDirtyProxyRate == nil {
		t.Error("NVDBaselineDirtyProxyRate = nil, want the dirty-proxy gauge registered")
	}
	if instruments.NVDBaselineOldestDirtyAge == nil {
		t.Error("NVDBaselineOldestDirtyAge = nil, want the oldest-dirty gauge registered")
	}
	if instruments.NVDBaselineGHSAProxyRate == nil {
		t.Error("NVDBaselineGHSAProxyRate = nil, want the GHSA-proxy gauge registered")
	}
	ctx := context.Background()
	instruments.RecordNVDBaselineAdvance(ctx, NVDBaselineOutcomeAdvanced)
	instruments.RecordNVDBaselinePlan(ctx, NVDBaselineOutcomePlanned)
	instruments.RecordNVDBaselineTripTransition(ctx, NVDBaselineTripOpened)
	instruments.RecordNVDBaselineDirtySample(ctx, 1, 2, 1)
	names := collectedCounterNames(t, reader)
	for _, name := range []string{
		"eshu_dp_nvd_baseline_advance_total",
		"eshu_dp_nvd_baseline_plans_total",
		"eshu_dp_nvd_baseline_trip_transitions_total",
	} {
		if !names[name] {
			t.Errorf("metric %q not collected, want it registered", name)
		}
	}
}

// TestNVDBaselineOutcomesStayClosed proves the outcome label can never
// carry a scope, window, stamp, or free-form reason: anything outside the
// closed set reads other.
func TestNVDBaselineOutcomesStayClosed(t *testing.T) {
	t.Parallel()

	for _, outcome := range []string{"advanced", "held", "not_covered", "refused", "planned", "complete"} {
		if got := NVDBaselineOutcome(outcome); got != outcome {
			t.Fatalf("NVDBaselineOutcome(%q) = %q, want identity", outcome, got)
		}
	}
	if got := NVDBaselineOutcome("vuln-intel://nvd/_baseline/run/2002/1"); got != NVDBaselineOutcomeOther {
		t.Fatalf("NVDBaselineOutcome(scope) = %q, want %q", got, NVDBaselineOutcomeOther)
	}
	if got := NVDBaselineOutcome(""); got != NVDBaselineOutcomeOther {
		t.Fatalf("NVDBaselineOutcome(\"\") = %q, want %q", got, NVDBaselineOutcomeOther)
	}
}

// TestRecordNVDBaselineHelpersAreNilSafe proves every record helper skips
// a nil receiver or nil meter: telemetry must never fail a plan, commit,
// or trip sample.
func TestRecordNVDBaselineHelpersAreNilSafe(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineAdvance(ctx, "advanced")
	nilInstruments.RecordNVDBaselinePlan(ctx, "planned")
	nilInstruments.RecordNVDBaselineTripTransition(ctx, "opened")
	nilInstruments.RecordNVDBaselineDirtySample(ctx, 0, 0, 0)
}

// TestNVDBaselineSeedRotationAndProgressSignals pins the #10809/#10810
// signals: the seed-rotation counter takes only its closed direction set (a
// typo never mints a label), the progress gauges record values, and nil
// instruments skip every signal.
func TestNVDBaselineSeedRotationAndProgressSignals(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordNVDBaselineSeedRotation(ctx, NVDBaselineSeedRotationForward)
	instruments.RecordNVDBaselineSeedRotation(ctx, NVDBaselineSeedRotationRollback)
	instruments.RecordNVDBaselineSeedRotation(ctx, "sideways")
	instruments.RecordNVDBaselineProgress(ctx, 3, 25, 1200, -5)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	directions := map[string]int64{}
	gauges := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				if m.Name != "eshu_dp_nvd_baseline_seed_rotations_total" {
					continue
				}
				for _, point := range data.DataPoints {
					value, _ := point.Attributes.Value("direction")
					directions[value.AsString()] += point.Value
				}
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					gauges[m.Name] = point.Value
				}
			}
		}
	}
	if len(directions) != 2 || directions["forward"] != 1 || directions["rollback"] != 1 {
		t.Fatalf("seed rotation points = %v, want exactly forward=1 and rollback=1 (an unknown direction is dropped)", directions)
	}
	want := map[string]int64{
		"eshu_dp_nvd_baseline_years_complete": 3,
		"eshu_dp_nvd_baseline_years_total":    25,
		"eshu_dp_nvd_baseline_records_done":   1200,
		"eshu_dp_nvd_baseline_records_total":  0,
	}
	for name, value := range want {
		if got, ok := gauges[name]; !ok || got != value {
			t.Fatalf("gauge %s = (%d, %v), want %d", name, got, ok, value)
		}
	}

	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineSeedRotation(ctx, NVDBaselineSeedRotationForward)
	nilInstruments.RecordNVDBaselineProgress(ctx, 1, 1, 1, 1)
	(&Instruments{}).RecordNVDBaselineProgress(ctx, 1, 1, 1, 1)
}

// TestNVDBaselineSettlementEvictionSignal pins the #10746 counter: it is
// registered, records one point per eviction with no label (no work item or
// run id can become a label value), and nil instruments or a nil counter skip
// the signal.
func TestNVDBaselineSettlementEvictionSignal(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	if instruments.NVDBaselineSettlementEvictions == nil {
		t.Fatal("NVDBaselineSettlementEvictions = nil, want the counter registered")
	}
	ctx := context.Background()
	instruments.RecordNVDBaselineSettlementEviction(ctx)
	instruments.RecordNVDBaselineSettlementEviction(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	points := 0
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || m.Name != "eshu_dp_nvd_baseline_settlement_evictions_total" {
				continue
			}
			for _, point := range sum.DataPoints {
				points++
				total += point.Value
				if point.Attributes.Len() != 0 {
					t.Fatalf("eviction counter carries attributes %v, want none", point.Attributes)
				}
			}
		}
	}
	if total != 2 || points != 1 {
		t.Fatalf("eviction counter = %d over %d points, want 2 over one unlabeled point", total, points)
	}

	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineSettlementEviction(ctx)
	(&Instruments{}).RecordNVDBaselineSettlementEviction(ctx)
}

// --- Consolidated from instruments_nvd_baseline_latch_test.go (issue #13610). ---

// TestNVDBaselineTripLatchOutcomesAreCountedAndClosed proves the durable
// latch outcomes (eshu-hq/eshu#10768) are an operator-visible signal: the
// closed set carries the unreadable and missing-row holds that otherwise
// look like a real open trip, each outcome lands one data point under the
// outcome label, and a value outside the set collapses to other so a typo
// can never mint a label value.
func TestNVDBaselineTripLatchOutcomesAreCountedAndClosed(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		NVDBaselineTripLatchReadFailed, NVDBaselineTripLatchAbsent, NVDBaselineTripLatchLostRace,
		NVDBaselineTripLatchAppliedAfterGap, NVDBaselineTripLatchWriteFailed,
		NVDBaselineTripLatchFutureSample, NVDBaselineTripLatchStoredAhead,
	} {
		if !slices.Contains(NVDBaselineTripLatchOutcomes(), want) {
			t.Fatalf("NVDBaselineTripLatchOutcomes() = %v, want %q in the closed set", NVDBaselineTripLatchOutcomes(), want)
		}
	}
	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselineTripLatch(context.Background(), NVDBaselineTripLatchReadFailed)
	instruments.RecordNVDBaselineTripLatch(context.Background(), "not-a-real-outcome")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != "eshu_dp_nvd_baseline_trip_latch_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("trip latch data = %T, want Sum[int64]", metric.Data)
			}
			for _, point := range sum.DataPoints {
				value, _ := point.Attributes.Value("outcome")
				got[value.AsString()] += point.Value
			}
		}
	}
	if got[NVDBaselineTripLatchReadFailed] != 1 || got[NVDBaselineOutcomeOther] != 1 || len(got) != 2 {
		t.Fatalf("trip latch points = %v, want one %q and one %q", got, NVDBaselineTripLatchReadFailed, NVDBaselineOutcomeOther)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineTripLatch(context.Background(), NVDBaselineTripLatchApplied)
}

// --- Consolidated from instruments_nvd_baseline_plan_test.go (issue #13610). ---

// collectNVDBaselineMetric returns the one collected metric called name, or
// fails the test when the reader never saw it.
func collectNVDBaselineMetric(t *testing.T, reader *sdkmetric.ManualReader, name string) metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	t.Fatalf("metric %q was never recorded", name)
	return metricdata.Metrics{}
}

// TestNVDBaselinePlanHoldReasonsAreCountedAndClosed proves the plan hold
// counter (eshu-hq/eshu#10814) is an operator-visible signal with a closed
// label: every reason the planner can give lands one data point under the
// reason label, and a value outside the set collapses to other so a typo or
// a future reason can never mint a label value. The set is the planner's
// NVDBaselineHoldReasons; the coordinator package pins the two equal.
func TestNVDBaselinePlanHoldReasonsAreCountedAndClosed(t *testing.T) {
	t.Parallel()

	want := []string{
		"baseline_chunk_in_flight",
		"baseline_projection_in_flight",
		"baseline_reducer_in_flight",
		"baseline_pace_wait",
		"baseline_retry_wait",
		"baseline_paused",
		"baseline_trip_open",
		"baseline_trip_unloaded",
		"baseline_trip_stale",
		"baseline_drain_unloaded",
		"baseline_downstream_failed",
		"baseline_config_error",
	}
	if got := NVDBaselinePlanHoldReasons(); !slices.Equal(got, want) {
		t.Fatalf("NVDBaselinePlanHoldReasons() = %v, want %v", got, want)
	}
	// The returned slice is a copy: a caller cannot widen the closed set.
	set := NVDBaselinePlanHoldReasons()
	set[0] = "mutated"
	if NVDBaselinePlanHoldReasons()[0] != want[0] {
		t.Fatal("NVDBaselinePlanHoldReasons() shares its backing array with the caller")
	}

	instruments, reader := testBaselineInstruments(t)
	for _, reason := range want {
		instruments.RecordNVDBaselinePlanHold(context.Background(), reason)
	}
	instruments.RecordNVDBaselinePlanHold(context.Background(), "baseline_not_a_reason")
	instruments.RecordNVDBaselinePlanHold(context.Background(), "")
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_plan_holds_total")
	sum, ok := metric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("plan holds data = %T, want Sum[int64]", metric.Data)
	}
	got := map[string]int64{}
	for _, point := range sum.DataPoints {
		value, _ := point.Attributes.Value("reason")
		got[value.AsString()] += point.Value
	}
	for _, reason := range want {
		if got[reason] != 1 {
			t.Fatalf("plan holds for %q = %d, want 1 (all: %v)", reason, got[reason], got)
		}
	}
	if got[NVDBaselineOutcomeOther] != 2 || len(got) != len(want)+1 {
		t.Fatalf("plan holds = %v, want each reason once and two unknown values collapsed to %q", got, NVDBaselineOutcomeOther)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselinePlanHold(context.Background(), want[0])
	(&Instruments{}).RecordNVDBaselinePlanHold(context.Background(), want[0])
}

// TestNVDBaselinePaceIntervalGaugeKeepsTheLastAppliedPace pins the pace gauge
// (eshu-hq/eshu#10814): it reports the latest pace the planner applied, in
// seconds, and a plan that held before the pace was known (open, unloaded, or
// stale trip) passes zero, which must not overwrite the last real interval
// with a value the planner never applied.
func TestNVDBaselinePaceIntervalGaugeKeepsTheLastAppliedPace(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	read := func() float64 {
		t.Helper()
		metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_pace_interval_seconds")
		gauge, ok := metric.Data.(metricdata.Gauge[float64])
		if !ok || len(gauge.DataPoints) != 1 {
			t.Fatalf("pace gauge = %T with %d points, want one Gauge[float64] point", metric.Data, len(gauge.DataPoints))
		}
		return gauge.DataPoints[0].Value
	}
	instruments.RecordNVDBaselinePaceInterval(context.Background(), 1800)
	if got := read(); got != 1800 {
		t.Fatalf("pace gauge = %v, want 1800", got)
	}
	instruments.RecordNVDBaselinePaceInterval(context.Background(), 450)
	if got := read(); got != 450 {
		t.Fatalf("pace gauge = %v, want the latest value 450", got)
	}
	for _, skipped := range []float64{0, -1} {
		instruments.RecordNVDBaselinePaceInterval(context.Background(), skipped)
		if got := read(); got != 450 {
			t.Fatalf("pace gauge after recording %v = %v, want the last applied pace 450", skipped, got)
		}
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselinePaceInterval(context.Background(), 1800)
	(&Instruments{}).RecordNVDBaselinePaceInterval(context.Background(), 1800)
}

// TestNVDBaselineChunkCycleHistogramResolvesMinutesToHours pins the cycle
// histogram (eshu-hq/eshu#10814): a chunk's plan-to-drained time is minutes
// to hours, so the boundaries must be explicit (the default OTEL set is sized
// for milliseconds and would put every cycle in one bucket), and a
// non-positive sample records nothing.
func TestNVDBaselineChunkCycleHistogramResolvesMinutesToHours(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	for _, seconds := range []float64{240, 900, 2400, 3 * 3600, 0, -5} {
		instruments.RecordNVDBaselineChunkCycle(context.Background(), seconds)
	}
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_chunk_cycle_seconds")
	histogram, ok := metric.Data.(metricdata.Histogram[float64])
	if !ok || len(histogram.DataPoints) != 1 {
		t.Fatalf("chunk cycle data = %T with %d points, want one Histogram[float64] point", metric.Data, len(histogram.DataPoints))
	}
	point := histogram.DataPoints[0]
	if point.Count != 4 || point.Sum != 240+900+2400+3*3600 {
		t.Fatalf("chunk cycle = (count %d, sum %v), want the four positive samples only", point.Count, point.Sum)
	}
	if !slices.Equal(point.Bounds, nvdBaselineChunkCycleBuckets) {
		t.Fatalf("chunk cycle bounds = %v, want the explicit set %v", point.Bounds, nvdBaselineChunkCycleBuckets)
	}
	if len(point.Bounds) < 8 || point.Bounds[0] > 60 || point.Bounds[len(point.Bounds)-1] < 6*3600 {
		t.Fatalf("chunk cycle bounds = %v, want them to span one minute to at least six hours", point.Bounds)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineChunkCycle(context.Background(), 60)
	(&Instruments{}).RecordNVDBaselineChunkCycle(context.Background(), 60)
}

// TestNVDBaselineHeldYearsGaugeIsClosedAndRecordsEveryPlan pins the held-years
// gauge (eshu-hq/eshu#10814, arbiter ruling item 5), the operator signal for a
// year the planner holds while other years keep minting: one closed label,
// reason, with the three stored-state reasons, no year or scope label, and a
// value recorded every plan. A zero is a sample like any other: it must replace
// a figure the previous plan left, or the gauge would keep reporting a year
// that has since recovered. A value outside the set is dropped, never
// collapsed to a label of its own, because the set is the ruling's.
func TestNVDBaselineHeldYearsGaugeIsClosedAndRecordsEveryPlan(t *testing.T) {
	t.Parallel()

	want := []string{"downstream_failed", "drain_unloaded", "retry_wait"}
	if got := NVDBaselineHeldYearReasons(); !slices.Equal(got, want) {
		t.Fatalf("NVDBaselineHeldYearReasons() = %v, want %v", got, want)
	}
	set := NVDBaselineHeldYearReasons()
	set[0] = "mutated"
	if NVDBaselineHeldYearReasons()[0] != want[0] {
		t.Fatal("NVDBaselineHeldYearReasons() shares its backing array with the caller")
	}

	instruments, reader := testBaselineInstruments(t)
	read := func() map[string]int64 {
		t.Helper()
		metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_held_years")
		gauge, ok := metric.Data.(metricdata.Gauge[int64])
		if !ok {
			t.Fatalf("held years data = %T, want Gauge[int64]", metric.Data)
		}
		got := map[string]int64{}
		for _, point := range gauge.DataPoints {
			if point.Attributes.Len() != 1 {
				t.Fatalf("held years point carries %d labels, want only reason: %v", point.Attributes.Len(), point.Attributes)
			}
			value, ok := point.Attributes.Value("reason")
			if !ok {
				t.Fatalf("held years point has no reason label: %v", point.Attributes)
			}
			got[value.AsString()] = point.Value
		}
		return got
	}
	record := func(failed, unloaded, retry int64) {
		instruments.RecordNVDBaselineHeldYears(context.Background(), NVDBaselineHeldYearDownstreamFailed, failed)
		instruments.RecordNVDBaselineHeldYears(context.Background(), NVDBaselineHeldYearDrainUnloaded, unloaded)
		instruments.RecordNVDBaselineHeldYears(context.Background(), NVDBaselineHeldYearRetryWait, retry)
	}

	record(2, 0, 1)
	if got := read(); len(got) != 3 || got["downstream_failed"] != 2 || got["drain_unloaded"] != 0 || got["retry_wait"] != 1 {
		t.Fatalf("held years = %v, want all three reasons with the zero kept as a sample", got)
	}
	record(0, 3, 0)
	if got := read(); len(got) != 3 || got["downstream_failed"] != 0 || got["drain_unloaded"] != 3 || got["retry_wait"] != 0 {
		t.Fatalf("held years after the next plan = %v, want the latest figures, zeros included", got)
	}

	// A negative count clamps to zero, and anything outside the closed set,
	// including the hold counter's baseline_-prefixed spelling, is dropped
	// without minting a label.
	instruments.RecordNVDBaselineHeldYears(context.Background(), NVDBaselineHeldYearRetryWait, -4)
	for _, reason := range []string{"baseline_retry_wait", "other", "", "2004"} {
		instruments.RecordNVDBaselineHeldYears(context.Background(), reason, 9)
	}
	if got := read(); len(got) != 3 || got["retry_wait"] != 0 || got["drain_unloaded"] != 3 {
		t.Fatalf("held years = %v, want a negative clamped to 0 and no label outside the closed set", got)
	}

	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineHeldYears(context.Background(), want[0], 1)
	(&Instruments{}).RecordNVDBaselineHeldYears(context.Background(), want[0], 1)
}

// --- Consolidated from instruments_nvd_baseline_plan_rows_test.go (issue #13610). ---

// planRowDataPoints collects eshu_dp_nvd_baseline_plan_rows_total by outcome.
func planRowDataPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := make(map[string]int64)
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != "eshu_dp_nvd_baseline_plan_rows_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want an int64 sum", metric.Data)
			}
			for _, point := range sum.DataPoints {
				value, _ := point.Attributes.Value(AttrOutcome("").Key)
				points[value.AsString()] += point.Value
			}
		}
	}
	return points
}

// TestNVDBaselinePlanRowsCountsRecordedAndNotInserted pins the #10828 signal:
// one counter, one closed outcome label, and the two outcomes an admission can
// split its plans into. The counts are added whole, so one admission is one
// call and not one call per row.
func TestNVDBaselinePlanRowsCountsRecordedAndNotInserted(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	if instruments.NVDBaselinePlanRows == nil {
		t.Fatal("NVDBaselinePlanRows = nil, want the plan row counter registered")
	}
	ctx := context.Background()
	instruments.RecordNVDBaselinePlanRows(ctx, 3, 2)
	instruments.RecordNVDBaselinePlanRows(ctx, 1, 0)

	got := planRowDataPoints(t, reader)
	if got[NVDBaselinePlanRowRecorded] != 4 || got[NVDBaselinePlanRowNotInserted] != 2 || len(got) != 2 {
		t.Fatalf("points = %v, want recorded=4 not_inserted=2 and no other label value", got)
	}
}

// TestNVDBaselinePlanRowsOutcomeSetIsClosed keeps the label bounded: exactly two
// outcomes, no run, year, or scope ever becoming a label, and a zero or negative
// count adding no series (a zero-valued series would read as "the write path
// ran" on a tick where it did not).
func TestNVDBaselinePlanRowsOutcomeSetIsClosed(t *testing.T) {
	t.Parallel()

	want := []string{"recorded", "not_inserted"}
	got := NVDBaselinePlanRowOutcomes()
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("NVDBaselinePlanRowOutcomes() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if NVDBaselinePlanRowOutcomes()[0] != "recorded" {
		t.Fatal("NVDBaselinePlanRowOutcomes() returned the backing array; callers must get a copy")
	}

	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselinePlanRows(context.Background(), 0, -4)
	if points := planRowDataPoints(t, reader); len(points) != 0 {
		t.Fatalf("points = %v, want no series for zero or negative counts", points)
	}
}

// TestNVDBaselinePlanRowsIsNilSafe: telemetry must never fail an admission.
func TestNVDBaselinePlanRowsIsNilSafe(t *testing.T) {
	t.Parallel()

	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselinePlanRows(context.Background(), 1, 1)
	(&Instruments{}).RecordNVDBaselinePlanRows(context.Background(), 1, 1)
}

// --- Consolidated from instruments_nvd_baseline_service_test.go (issue #13610). ---

// TestNVDBaselineETAIsRecordedInSeconds proves the run-completion ETA gauge
// (eshu-hq/eshu#10746) reports seconds until the remaining records commit,
// and a run with no computable rate records nothing instead of a zero no
// history produced.
func TestNVDBaselineETAIsRecordedInSeconds(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselineETA(context.Background(), 14400)
	instruments.RecordNVDBaselineETA(context.Background(), 0)
	instruments.RecordNVDBaselineETA(context.Background(), -5)
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_eta_seconds")
	gauge, ok := metric.Data.(metricdata.Gauge[float64])
	if !ok || len(gauge.DataPoints) != 1 {
		t.Fatalf("ETA gauge = %T with %d points, want one Gauge[float64] point", metric.Data, len(gauge.DataPoints))
	}
	if gauge.DataPoints[0].Value != 14400 {
		t.Fatalf("ETA gauge = %v, want 14400", gauge.DataPoints[0].Value)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineETA(context.Background(), 60)
	(&Instruments{}).RecordNVDBaselineETA(context.Background(), 60)
}

// TestNVDBaselineOldestNotDoneAgeIsPhasedAndClosed proves the not-done age
// gauge (eshu-hq/eshu#10746) reports the oldest waiting chunk's age under
// its drain phase, and a phase outside the closed set collapses to other
// so a renamed planner phase never mints a label value.
func TestNVDBaselineOldestNotDoneAgeIsPhasedAndClosed(t *testing.T) {
	t.Parallel()

	want := []string{"claim_open", "projecting", "reducing", "failed"}
	if got := NVDBaselineDrainNotDonePhases(); !slices.Equal(got, want) {
		t.Fatalf("NVDBaselineDrainNotDonePhases() = %v, want %v", got, want)
	}
	phases := NVDBaselineDrainNotDonePhases()
	phases[0] = "mutated"
	if NVDBaselineDrainNotDonePhases()[0] != want[0] {
		t.Fatal("NVDBaselineDrainNotDonePhases() shares its backing array with the caller")
	}

	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselineOldestNotDoneAge(context.Background(), "projecting", 7200)
	instruments.RecordNVDBaselineOldestNotDoneAge(context.Background(), "drained", 60)
	instruments.RecordNVDBaselineOldestNotDoneAge(context.Background(), "", -30)
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_oldest_not_done_age_seconds")
	gauge, ok := metric.Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("not-done age data = %T, want Gauge[float64]", metric.Data)
	}
	got := map[string]float64{}
	for _, point := range gauge.DataPoints {
		value, _ := point.Attributes.Value("phase")
		got[value.AsString()] = point.Value
	}
	if got["projecting"] != 7200 {
		t.Fatalf("not-done age for projecting = %v, want 7200 (all: %v)", got["projecting"], got)
	}
	if got[NVDBaselineOutcomeOther] != 0 {
		t.Fatalf("not-done age for other = %v, want one zero point from the collapsed phases (all: %v)", got[NVDBaselineOutcomeOther], got)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineOldestNotDoneAge(context.Background(), "projecting", 60)
	(&Instruments{}).RecordNVDBaselineOldestNotDoneAge(context.Background(), "projecting", 60)
}

// TestNVDBaselineDrainProbeTimeoutsAreCounted proves the drain timeout
// counter (eshu-hq/eshu#10746) sums the timeouts of one plan tick, and a
// non-positive count records nothing.
func TestNVDBaselineDrainProbeTimeoutsAreCounted(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselineDrainProbeTimeouts(context.Background(), 2)
	instruments.RecordNVDBaselineDrainProbeTimeouts(context.Background(), 0)
	instruments.RecordNVDBaselineDrainProbeTimeouts(context.Background(), -1)
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_drain_probe_timeouts_total")
	sum, ok := metric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("drain timeout data = %T, want Sum[int64]", metric.Data)
	}
	var total int64
	for _, point := range sum.DataPoints {
		total += point.Value
	}
	if total != 2 {
		t.Fatalf("drain probe timeouts = %d, want 2", total)
	}
	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselineDrainProbeTimeouts(context.Background(), 1)
	(&Instruments{}).RecordNVDBaselineDrainProbeTimeouts(context.Background(), 1)
}

// TestNVDBaselinePauseControlsTelemetry proves the #10829 operator pause gauge
// and transition counter record bounded values and collapse unknown actions to
// other.
func TestNVDBaselinePauseControlsTelemetry(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordNVDBaselinePaused(ctx, true)
	metric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_paused")
	gauge, ok := metric.Data.(metricdata.Gauge[int64])
	if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != 1 {
		t.Fatalf("paused gauge (true) = %+v, want 1", metric.Data)
	}
	instruments.RecordNVDBaselinePaused(ctx, false)
	metric = collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_paused")
	gauge, ok = metric.Data.(metricdata.Gauge[int64])
	if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != 0 {
		t.Fatalf("paused gauge (false) = %+v, want 0", metric.Data)
	}

	instruments.RecordNVDBaselineControlTransition(ctx, NVDBaselineControlActionPaused)
	instruments.RecordNVDBaselineControlTransition(ctx, NVDBaselineControlActionResumed)
	instruments.RecordNVDBaselineControlTransition(ctx, "unexpected")
	trMetric := collectNVDBaselineMetric(t, reader, "eshu_dp_nvd_baseline_control_transitions_total")
	sum, ok := trMetric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("transitions data = %T, want Sum[int64]", trMetric.Data)
	}
	got := map[string]int64{}
	for _, dp := range sum.DataPoints {
		action, _ := dp.Attributes.Value("action")
		got[action.AsString()] += dp.Value
	}
	if got["paused"] != 1 || got["resumed"] != 1 || got[NVDBaselineOutcomeOther] != 1 {
		t.Fatalf("control transitions = %v, want paused=1 resumed=1 other=1", got)
	}

	var nilInstruments *Instruments
	nilInstruments.RecordNVDBaselinePaused(ctx, true)
	nilInstruments.RecordNVDBaselineControlTransition(ctx, NVDBaselineControlActionPaused)
	(&Instruments{}).RecordNVDBaselinePaused(ctx, true)
	(&Instruments{}).RecordNVDBaselineControlTransition(ctx, NVDBaselineControlActionPaused)
}

// --- Consolidated from instruments_nvd_baseline_trip_test.go (issue #13610). ---

// TestNVDBaselineTripCloseRefusalIsACountedTransition proves an early close
// (eshu-hq/eshu#10760) is an operator-visible signal: the refusal is part
// of the closed transition set, and recording it lands one data point under
// the close_refused label on the shared trip-transition counter.
func TestNVDBaselineTripCloseRefusalIsACountedTransition(t *testing.T) {
	t.Parallel()

	if !slices.Contains(NVDBaselineTripTransitions(), NVDBaselineTripCloseRefused) {
		t.Fatalf("NVDBaselineTripTransitions() = %v, want %q in the closed set", NVDBaselineTripTransitions(), NVDBaselineTripCloseRefused)
	}
	instruments, reader := testBaselineInstruments(t)
	instruments.RecordNVDBaselineTripTransition(context.Background(), NVDBaselineTripCloseRefused)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != "eshu_dp_nvd_baseline_trip_transitions_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("trip transitions data = %T, want Sum[int64]", metric.Data)
			}
			for _, point := range sum.DataPoints {
				value, _ := point.Attributes.Value("transition")
				got[value.AsString()] += point.Value
			}
		}
	}
	if got[NVDBaselineTripCloseRefused] != 1 || len(got) != 1 {
		t.Fatalf("trip transition points = %v, want exactly one %q", got, NVDBaselineTripCloseRefused)
	}
}
