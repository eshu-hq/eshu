// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package replay

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// CollectorTelemetryMeterName is the meter scope these tests read back.
const CollectorTelemetryMeterName = "eshu/extensionhost/collector-telemetry"

func testOptions(meter metric.Meter, instruments, series, total int) Options {
	drops, _ := meter.Int64Counter("eshu_dp_extensionhost_collector_telemetry_drops_total")
	return Options{
		MeterName:          CollectorTelemetryMeterName,
		Drops:              drops,
		MaxInstruments:     instruments,
		MaxSeriesPerMetric: series,
		MaxTotalSeries:     total,
	}
}

func collectDropReasons(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	metrics := collectMetricMap(t, reader)
	out := make(map[string]int64)
	m, ok := metrics["eshu_dp_extensionhost_collector_telemetry_drops_total"]
	if !ok {
		return out
	}
	sumData, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("drops metric data = %#v, want Sum[int64]", m.Data)
	}
	for _, dp := range sumData.DataPoints {
		val, ok := dp.Attributes.Value(attribute.Key("reason"))
		if !ok {
			t.Fatalf("drop data point missing reason label: %v", dp.Attributes)
		}
		out[val.AsString()] = dp.Value
	}
	return out
}

func TestTelemetryReplayerRejectsNegativeHistogramSumAndBounds(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	replayer := New(mp.Meter(CollectorTelemetryMeterName), testOptions(mp.Meter(CollectorTelemetryMeterName), 0, 0, 0))

	// Negative Sum passes sdkcollector.Telemetry.Validate() but must be dropped
	// by replayHistogram with reason=negative_value.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{
			{
				Name:         "eshu_dp_neg_sum_seconds",
				Unit:         "s",
				Labels:       map[string]string{"outcome": "ok"},
				Bounds:       []float64{0.1, 1.0},
				BucketCounts: []uint64{1, 0, 0},
				Count:        1,
				Sum:          -0.25,
			},
			{
				Name:         "eshu_dp_neg_bounds_seconds",
				Unit:         "s",
				Labels:       map[string]string{"outcome": "ok"},
				Bounds:       []float64{-0.5, 0.5, 1.0},
				BucketCounts: []uint64{0, 1, 0, 0},
				Count:        1,
				Sum:          0.2,
			},
		},
	})

	metrics := collectMetricMap(t, reader)
	if _, leaked := metrics["eshu_dp_neg_sum_seconds"]; leaked {
		t.Fatal("histogram with negative Sum was replayed")
	}
	if _, leaked := metrics["eshu_dp_neg_bounds_seconds"]; leaked {
		t.Fatal("histogram with negative Bounds was replayed")
	}
	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonNegativeValue] != 2 {
		t.Fatalf("drops[negative_value] = %d, want 2 (got %v)", drops[telemetryDropReasonNegativeValue], drops)
	}
}

func TestTelemetryReplayerRejectsForbiddenLabelKeyClassesAndValueShapes(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	replayer := New(mp.Meter(CollectorTelemetryMeterName), testOptions(mp.Meter(CollectorTelemetryMeterName), 0, 0, 0))

	forbiddenKeys := []string{
		"path",
		"repository",
		"account_id",
		"endpoint",
		"scope",
		"tenant_id",
		"host",
		"request_uri",
		"collector_instance",
		"author_email",
		"user_name",
		"work_item_id",
		"generation_id",
		"source_run_id",
	}
	for _, k := range forbiddenKeys {
		replayer.Replay(context.Background(), &sdkcollector.Telemetry{
			Counters: []sdkcollector.CounterDelta{{
				Name:   "eshu_dp_label_key_guard_total",
				Labels: map[string]string{k: "bounded"},
				Value:  1,
			}},
		})
	}

	forbiddenValues := []string{
		"https://api.example.invalid/v1",
		"http://127.0.0.1:8080/health",
		"10.0.1.42",
		"192.168.1.5:443",
		"db.internal",
		"redis.default.svc.cluster.local",
		"printer.local",
		"api.github.com",
		"github.com/eshu-hq/eshu",
		"alice@example.com",
	}
	for _, v := range forbiddenValues {
		replayer.Replay(context.Background(), &sdkcollector.Telemetry{
			Counters: []sdkcollector.CounterDelta{{
				Name:   "eshu_dp_label_value_guard_total",
				Labels: map[string]string{"provider": v},
				Value:  1,
			}},
		})
	}

	// Legitimate bounded labels (including refined failure_class with underscore
	// + dot and semver-like tokens) must pass.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name: "eshu_dp_label_safe_total",
			Labels: map[string]string{
				"collector_kind": "scorecard",
				"failure_class":  "invalid_config.target_scope_mismatch",
				"sdk_version":    "v1.2.3",
			},
			Value: 3,
		}},
	})

	metrics := collectMetricMap(t, reader)
	if _, leaked := metrics["eshu_dp_label_key_guard_total"]; leaked {
		t.Fatal("forbidden label key synonym was admitted")
	}
	if _, leaked := metrics["eshu_dp_label_value_guard_total"]; leaked {
		t.Fatal("forbidden URL/IP/hostname label value was admitted")
	}
	safe, ok := metrics["eshu_dp_label_safe_total"].Data.(metricdata.Sum[float64])
	if !ok || len(safe.DataPoints) != 1 || safe.DataPoints[0].Value != 3 {
		t.Fatalf("eshu_dp_label_safe_total = %#v, want 3", metrics["eshu_dp_label_safe_total"])
	}

	wantDrops := int64(len(forbiddenKeys) + len(forbiddenValues))
	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonForbiddenLabel] != wantDrops {
		t.Fatalf("drops[forbidden_label] = %d, want %d (got %v)", drops[telemetryDropReasonForbiddenLabel], wantDrops, drops)
	}
}

func TestTelemetryReplayerRejectsMismatchedHistogramBounds(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	replayer := New(mp.Meter(CollectorTelemetryMeterName), testOptions(mp.Meter(CollectorTelemetryMeterName), 4, 2, 4))

	// Register initial bounds [0.1, 0.5, 1.0].
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_bounds_check_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "fetch"},
			Bounds:       []float64{0.1, 0.5, 1.0},
			BucketCounts: []uint64{1, 0, 0, 0},
			Count:        1,
			Sum:          0.05,
		}},
	})

	// Subsequent delta with different bounds [0.1, 1.0, 5.0] must be dropped
	// with bounds_mismatch rather than silently remapped, and must not consume
	// a series slot for a new label combination.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_bounds_check_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "parse"},
			Bounds:       []float64{0.1, 1.0, 5.0},
			BucketCounts: []uint64{0, 2, 0, 0},
			Count:        2,
			Sum:          0.8,
		}},
	})

	// Same new label with matching bounds must still be admitted (proving the
	// rejected mismatch did not consume a series slot).
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_bounds_check_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "parse"},
			Bounds:       []float64{0.1, 0.5, 1.0},
			BucketCounts: []uint64{0, 1, 0, 0},
			Count:        1,
			Sum:          0.25,
		}},
	})

	metrics := collectMetricMap(t, reader)
	histData, ok := metrics["eshu_dp_bounds_check_seconds"].Data.(metricdata.Histogram[float64])
	if !ok || len(histData.DataPoints) != 2 {
		t.Fatalf("histogram data = %#v, want 2 valid series", metrics["eshu_dp_bounds_check_seconds"])
	}
	for _, dp := range histData.DataPoints {
		if !slices.Equal(dp.Bounds, []float64{0.1, 0.5, 1.0}) {
			t.Fatalf("bounds = %v, want [0.1 0.5 1.0]", dp.Bounds)
		}
		if dp.Count != 1 {
			t.Fatalf("series %v count = %d, want 1", dp.Attributes, dp.Count)
		}
	}

	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonBoundsMismatch] != 1 {
		t.Fatalf("drops[bounds_mismatch] = %d, want 1 (got %v)", drops[telemetryDropReasonBoundsMismatch], drops)
	}
}

func TestTelemetryReplayerRecordsTruncationAndPreservesSeriesBudgetOnInstrumentRejection(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	// maxInstruments=1, maxSeriesPerMetric=4, maxTotalSeries=2.
	replayer := New(mp.Meter(CollectorTelemetryMeterName), testOptions(mp.Meter(CollectorTelemetryMeterName), 1, 4, 2))

	// Admit 1st instrument, 1st series, with >4096 observations to exercise count_truncated.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_trunc_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "a"},
			Bounds:       []float64{0.1, 1.0},
			BucketCounts: []uint64{2500, 2500, 0},
			Count:        5000,
			Sum:          1000,
		}},
	})

	// Second distinct instrument hits instrument_cap and must NOT consume the
	// remaining total series slot.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name:   "eshu_dp_second_instrument_total",
			Labels: map[string]string{"op": "b"},
			Value:  1,
		}},
	})

	// Second series on the 1st instrument must still succeed because the
	// instrument_cap rejection above did not waste the 2nd total series slot.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_trunc_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "b"},
			Bounds:       []float64{0.1, 1.0},
			BucketCounts: []uint64{1, 0, 0},
			Count:        1,
			Sum:          0.05,
		}},
	})

	metrics := collectMetricMap(t, reader)
	histData, ok := metrics["eshu_dp_trunc_seconds"].Data.(metricdata.Histogram[float64])
	if !ok || len(histData.DataPoints) != 2 {
		t.Fatalf("eshu_dp_trunc_seconds = %#v, want 2 series (budget not wasted by rejected instrument)", metrics["eshu_dp_trunc_seconds"])
	}
	var gotOpACount uint64
	for _, dp := range histData.DataPoints {
		if v, ok := dp.Attributes.Value(attribute.Key("op")); ok && v.AsString() == "a" {
			gotOpACount = dp.Count
		}
	}
	if gotOpACount != maxHistogramReplayObservations {
		t.Fatalf("op=a count = %d, want %d (truncated cap)", gotOpACount, maxHistogramReplayObservations)
	}

	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonCountTruncated] != 1 {
		t.Fatalf("drops[count_truncated] = %d, want 1", drops[telemetryDropReasonCountTruncated])
	}
	if drops[telemetryDropReasonInstrumentCap] != 1 {
		t.Fatalf("drops[instrument_cap] = %d, want 1", drops[telemetryDropReasonInstrumentCap])
	}
}

type failingCounterMeter struct {
	metric.Meter
	failName string
}

func (m failingCounterMeter) Float64Counter(name string, opts ...metric.Float64CounterOption) (metric.Float64Counter, error) {
	if name == m.failName {
		return nil, errors.New("simulated meter failure")
	}
	return m.Meter.Float64Counter(name, opts...)
}

func TestTelemetryReplayerMeterErrorDoesNotWasteSeriesBudget(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	meter := failingCounterMeter{
		Meter:    mp.Meter(CollectorTelemetryMeterName),
		failName: "eshu_dp_broken_counter_total",
	}
	replayer := New(meter, testOptions(meter, 4, 2, 1))

	// Failed instrument creation must not consume the single total series slot.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name:   "eshu_dp_broken_counter_total",
			Labels: map[string]string{"outcome": "err"},
			Value:  1,
		}},
	})
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name:   "eshu_dp_healthy_counter_total",
			Labels: map[string]string{"outcome": "ok"},
			Value:  7,
		}},
	})

	metrics := collectMetricMap(t, reader)
	got, ok := metrics["eshu_dp_healthy_counter_total"].Data.(metricdata.Sum[float64])
	if !ok || len(got.DataPoints) != 1 || got.DataPoints[0].Value != 7 {
		t.Fatalf("eshu_dp_healthy_counter_total = %#v, want 7", metrics["eshu_dp_healthy_counter_total"])
	}
	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonInvalidSnapshot] != 1 {
		t.Fatalf("drops[invalid_snapshot] = %d, want 1", drops[telemetryDropReasonInvalidSnapshot])
	}
}

func TestTelemetryReplayerConcurrentReplayEnforcesCapsUnderRace(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	const (
		maxInstruments     = 4
		maxSeriesPerMetric = 4
		maxTotalSeries     = 8
		goroutines         = 32
		iterations         = 50
	)
	replayer := New(
		mp.Meter(CollectorTelemetryMeterName),
		testOptions(mp.Meter(CollectorTelemetryMeterName), maxInstruments, maxSeriesPerMetric, maxTotalSeries),
	)

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := range goroutines {
		go func(worker int) {
			defer wg.Done()
			for i := range iterations {
				counterName := fmt.Sprintf("eshu_dp_race_counter_%d_total", (worker+i)%10)
				histName := fmt.Sprintf("eshu_dp_race_hist_%d_seconds", (worker+i)%10)
				labelVal := fmt.Sprintf("v%d", (worker*3+i)%12)
				bounds := []float64{0.1, 0.5, 1.0}
				if i%7 == 0 {
					// Periodically send mismatched bounds under concurrency.
					bounds = []float64{0.2, 1.0, 2.0}
				}
				replayer.Replay(context.Background(), &sdkcollector.Telemetry{
					Counters: []sdkcollector.CounterDelta{
						{
							Name:   counterName,
							Labels: map[string]string{"outcome": labelVal},
							Value:  1,
						},
						{
							Name:   counterName,
							Labels: map[string]string{"host": "forbidden.internal"},
							Value:  1,
						},
					},
					Histograms: []sdkcollector.HistogramDelta{
						{
							Name:         histName,
							Unit:         "s",
							Labels:       map[string]string{"op": labelVal},
							Bounds:       bounds,
							BucketCounts: []uint64{1, 1, 0, 0},
							Count:        2,
							Sum:          0.3,
						},
					},
				})
			}
		}(g)
	}
	wg.Wait()

	replayer.mu.Lock()
	gotInstruments := len(replayer.counters) + len(replayer.histograms)
	gotTotalSeries := replayer.totalSeries
	maxObservedPerMetric := 0
	for _, s := range replayer.seenSeries {
		if len(s) > maxObservedPerMetric {
			maxObservedPerMetric = len(s)
		}
	}
	replayer.mu.Unlock()

	if gotInstruments == 0 || gotInstruments > maxInstruments {
		t.Fatalf("registered instruments = %d, want in [1, %d]", gotInstruments, maxInstruments)
	}
	if maxObservedPerMetric > maxSeriesPerMetric {
		t.Fatalf("max series per metric = %d, want <= %d", maxObservedPerMetric, maxSeriesPerMetric)
	}
	if gotTotalSeries == 0 || gotTotalSeries > maxTotalSeries {
		t.Fatalf("totalSeries = %d, want in [1, %d]", gotTotalSeries, maxTotalSeries)
	}

	metrics := collectMetricMap(t, reader)
	exportedInstruments := 0
	exportedTotalSeries := 0
	for name, m := range metrics {
		if name == "eshu_dp_extensionhost_collector_telemetry_drops_total" {
			continue
		}
		exportedInstruments++
		var seriesCount int
		switch d := m.Data.(type) {
		case metricdata.Sum[float64]:
			seriesCount = len(d.DataPoints)
		case metricdata.Histogram[float64]:
			seriesCount = len(d.DataPoints)
		default:
			t.Fatalf("unexpected metric data type for %s: %T", name, m.Data)
		}
		if seriesCount > maxSeriesPerMetric {
			t.Fatalf("exported %s series = %d, want <= %d", name, seriesCount, maxSeriesPerMetric)
		}
		exportedTotalSeries += seriesCount
	}
	if exportedInstruments != gotInstruments {
		t.Fatalf("exported instruments = %d, want %d", exportedInstruments, gotInstruments)
	}
	if exportedTotalSeries != gotTotalSeries {
		t.Fatalf("exported total series = %d, want %d", exportedTotalSeries, gotTotalSeries)
	}

	drops := collectDropReasons(t, reader)
	if drops[telemetryDropReasonForbiddenLabel] != goroutines*iterations {
		t.Fatalf("drops[forbidden_label] = %d, want %d", drops[telemetryDropReasonForbiddenLabel], goroutines*iterations)
	}
	if drops[telemetryDropReasonInstrumentCap]+drops[telemetryDropReasonSeriesCap] == 0 {
		t.Fatalf("expected cap drops under concurrent pressure; drops = %v", drops)
	}
}
