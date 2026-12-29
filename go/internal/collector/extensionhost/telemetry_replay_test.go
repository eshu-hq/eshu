// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"math"
	"slices"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectMetricMap(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("ManualReader.Collect() error = %v", err)
	}
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func attrsMatch(set attribute.Set, want map[string]string) bool {
	if set.Len() != len(want) {
		return false
	}
	for k, v := range want {
		val, ok := set.Value(attribute.Key(k))
		if !ok || val.AsString() != v {
			return false
		}
	}
	return true
}

func TestSourceReplaysSinglePageCountersAndHistogramsIntoManualReader(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	item := testWorkItem()
	fact := testSDKFact(item)
	res1 := completeResult(item, fact)
	res1.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{
				Name:   "eshu_dp_satellite_requests_total",
				Unit:   "1",
				Labels: map[string]string{"collector_kind": "scorecard", "outcome": "ok"},
				Value:  4,
			},
		},
		Histograms: []sdkcollector.HistogramDelta{
			{
				Name:         "eshu_dp_satellite_request_duration_seconds",
				Unit:         "s",
				Labels:       map[string]string{"collector_kind": "scorecard"},
				Bounds:       []float64{0.1, 0.5, 1.0},
				BucketCounts: []uint64{0, 2, 0, 0},
				Count:        2,
				Sum:          0.6,
			},
			{
				Name:         "eshu_dp_satellite_multi_bucket_seconds",
				Unit:         "s",
				Labels:       map[string]string{"collector_kind": "scorecard"},
				Bounds:       []float64{0.1, 1.0},
				BucketCounts: []uint64{1, 2, 1},
				Count:        4,
				Sum:          3.2,
			},
		},
	}

	runner := &recordingRunner{result: res1}
	source, err := NewSource(Config{
		Manifest:            testManifest(),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		Clock:               testObservedAt,
		TelemetryReplayer:   NewTelemetryReplayer(mp.Meter(CollectorTelemetryMeterName)),
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	// Execute two claims to prove cumulative accumulation across invocations.
	for i := range 2 {
		if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("claim %d NextClaimed() = (ok=%v, err=%v), want (true, nil)", i, ok, err)
		}
	}

	metrics := collectMetricMap(t, reader)

	counterMetric, ok := metrics["eshu_dp_satellite_requests_total"]
	if !ok {
		t.Fatalf("missing replayed counter; got metrics %v", metrics)
	}
	sumData, ok := counterMetric.Data.(metricdata.Sum[float64])
	if !ok || !sumData.IsMonotonic || len(sumData.DataPoints) != 1 {
		t.Fatalf("counter data = %#v, want monotonic Sum[float64] with 1 point", counterMetric.Data)
	}
	if sumData.DataPoints[0].Value != 8 {
		t.Fatalf("cumulative counter = %v, want 8 (4 + 4)", sumData.DataPoints[0].Value)
	}
	if !attrsMatch(sumData.DataPoints[0].Attributes, map[string]string{"collector_kind": "scorecard", "outcome": "ok"}) {
		t.Fatalf("counter attrs = %v, want {collector_kind=scorecard, outcome=ok}", sumData.DataPoints[0].Attributes)
	}

	singleBucketMetric, ok := metrics["eshu_dp_satellite_request_duration_seconds"]
	if !ok {
		t.Fatal("missing replayed single-bucket histogram")
	}
	histData, ok := singleBucketMetric.Data.(metricdata.Histogram[float64])
	if !ok || len(histData.DataPoints) != 1 {
		t.Fatalf("histogram data = %#v, want Histogram[float64] with 1 point", singleBucketMetric.Data)
	}
	dp := histData.DataPoints[0]
	if dp.Count != 4 || !slices.Equal(dp.Bounds, []float64{0.1, 0.5, 1.0}) || !slices.Equal(dp.BucketCounts, []uint64{0, 4, 0, 0}) {
		t.Fatalf("single-bucket histogram = count:%d bounds:%v buckets:%v, want count:4 buckets:[0 4 0 0]", dp.Count, dp.Bounds, dp.BucketCounts)
	}
	if math.Abs(dp.Sum-1.2) > 1e-9 {
		t.Fatalf("single-bucket histogram sum = %v, want 1.2", dp.Sum)
	}

	multiBucketMetric, ok := metrics["eshu_dp_satellite_multi_bucket_seconds"]
	if !ok {
		t.Fatal("missing replayed multi-bucket histogram")
	}
	multiData, ok := multiBucketMetric.Data.(metricdata.Histogram[float64])
	if !ok || len(multiData.DataPoints) != 1 {
		t.Fatalf("multi-bucket histogram data = %#v", multiBucketMetric.Data)
	}
	mdp := multiData.DataPoints[0]
	if mdp.Count != 8 || !slices.Equal(mdp.BucketCounts, []uint64{2, 4, 2}) {
		t.Fatalf("multi-bucket histogram = count:%d buckets:%v, want count:8 buckets:[2 4 2]", mdp.Count, mdp.BucketCounts)
	}
}

func TestSourceReplaysMultiPageTelemetryAcrossPages(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	item := testWorkItem()
	f0 := testSDKFact(item)
	f1 := testSDKFact(item)
	f1.StableKey = "scorecard/check-2"
	f1.SourceRef.FactKey = f1.StableKey
	f2 := testSDKFact(item)
	f2.StableKey = "scorecard/check-3"
	f2.SourceRef.FactKey = f2.StableKey

	call0 := pagedCall(item, []sdkcollector.Fact{f0}, &ResultPage{Cursor: "c1", More: true, PageIndex: 0, TotalFacts: 3})
	call0.Result.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_paged_api_calls_total", Labels: map[string]string{"outcome": "ok"}, Value: 2},
			{Name: "eshu_dp_paged_page0_only_total", Labels: map[string]string{"outcome": "ok"}, Value: 1},
		},
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_paged_latency_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "fetch"},
			Bounds:       []float64{0.1, 0.5},
			BucketCounts: []uint64{1, 0, 0},
			Count:        1,
			Sum:          0.02,
		}},
	}

	call1 := pagedCall(item, []sdkcollector.Fact{f1}, &ResultPage{Cursor: "c2", More: true, PageIndex: 1, TotalFacts: 3})
	call1.Result.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_paged_api_calls_total", Labels: map[string]string{"outcome": "ok"}, Value: 3},
		},
		Histograms: []sdkcollector.HistogramDelta{{
			Name:         "eshu_dp_paged_latency_seconds",
			Unit:         "s",
			Labels:       map[string]string{"op": "fetch"},
			Bounds:       []float64{0.1, 0.5},
			BucketCounts: []uint64{0, 2, 0},
			Count:        2,
			Sum:          0.4,
		}},
	}

	// Final page carries nil Telemetry to prove earlier pages are not dropped.
	call2 := pagedCall(item, []sdkcollector.Fact{f2}, &ResultPage{More: false, PageIndex: 2, TotalFacts: 3})
	call2.Result.Telemetry = nil

	runner := &scriptRunner{calls: []CallResult{call0, call1, call2}}
	source, err := NewSource(Config{
		Manifest:            testManifestV1Alpha3(),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		Clock:               testObservedAt,
		MaxResultPages:      4,
		TelemetryReplayer:   NewTelemetryReplayer(mp.Meter(CollectorTelemetryMeterName)),
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
		t.Fatalf("NextClaimed() = (ok=%v, err=%v), want (true, nil)", ok, err)
	}

	metrics := collectMetricMap(t, reader)
	apiCalls, ok := metrics["eshu_dp_paged_api_calls_total"].Data.(metricdata.Sum[float64])
	if !ok || len(apiCalls.DataPoints) != 1 || apiCalls.DataPoints[0].Value != 5 {
		t.Fatalf("eshu_dp_paged_api_calls_total = %#v, want 5", metrics["eshu_dp_paged_api_calls_total"])
	}
	page0Only, ok := metrics["eshu_dp_paged_page0_only_total"].Data.(metricdata.Sum[float64])
	if !ok || len(page0Only.DataPoints) != 1 || page0Only.DataPoints[0].Value != 1 {
		t.Fatalf("eshu_dp_paged_page0_only_total = %#v, want 1", metrics["eshu_dp_paged_page0_only_total"])
	}
	latency, ok := metrics["eshu_dp_paged_latency_seconds"].Data.(metricdata.Histogram[float64])
	if !ok || len(latency.DataPoints) != 1 {
		t.Fatalf("eshu_dp_paged_latency_seconds = %#v, want 1 histogram point", metrics["eshu_dp_paged_latency_seconds"])
	}
	if latency.DataPoints[0].Count != 3 || !slices.Equal(latency.DataPoints[0].BucketCounts, []uint64{1, 2, 0}) {
		t.Fatalf("latency = count:%d buckets:%v, want count:3 buckets:[1 2 0]", latency.DataPoints[0].Count, latency.DataPoints[0].BucketCounts)
	}
}

func TestTelemetryReplayerEnforcesCardinalityCapsPrefixAndLabelSafety(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	// Tight caps: max 2 instruments, max 2 series per metric, max 3 total series.
	replayer := NewTelemetryReplayerWithCaps(mp.Meter(CollectorTelemetryMeterName), 2, 2, 3)

	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			// Rejected: missing eshu_dp_ prefix.
			{Name: "custom_unprefixed_total", Labels: map[string]string{"outcome": "ok"}, Value: 1},
			// Rejected: forbidden high-cardinality label key.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"scope_id": "repo-123"}, Value: 1},
			// Rejected: forbidden url label key.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"url": "https://example.invalid"}, Value: 1},
			// Admitted: instrument 1, series 1 (total 1).
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: 2},
			// Admitted: instrument 1, series 2 (total 2).
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "err"}, Value: 3},
			// Dropped: exceeds maxSeriesPerMetric (2) for eshu_dp_capped_a_total.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "retry"}, Value: 99},
			// Admitted: instrument 2, series 1 (total 3).
			{Name: "eshu_dp_capped_b_total", Labels: map[string]string{"outcome": "ok"}, Value: 4},
			// Dropped: exceeds maxTotalSeries (3).
			{Name: "eshu_dp_capped_b_total", Labels: map[string]string{"outcome": "err"}, Value: 88},
			// Dropped: exceeds maxInstruments (2) and maxTotalSeries (3).
			{Name: "eshu_dp_capped_c_total", Labels: map[string]string{"outcome": "ok"}, Value: 77},
		},
	})

	// Re-emitting an already-admitted series after hitting the cap still accumulates.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: 5},
		},
	})

	// Invalid telemetry (negative value) must be ignored safely without panicking.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: -1},
		},
	})

	metrics := collectMetricMap(t, reader)
	if _, leaked := metrics["custom_unprefixed_total"]; leaked {
		t.Fatal("non-eshu_dp_* metric was replayed")
	}
	if _, leaked := metrics["eshu_dp_capped_c_total"]; leaked {
		t.Fatal("instrument past maxInstruments cap was replayed")
	}

	aData, ok := metrics["eshu_dp_capped_a_total"].Data.(metricdata.Sum[float64])
	if !ok {
		t.Fatalf("missing eshu_dp_capped_a_total: %#v", metrics)
	}
	if len(aData.DataPoints) != 2 {
		t.Fatalf("eshu_dp_capped_a_total series count = %d, want 2 (per-metric cap)", len(aData.DataPoints))
	}
	gotA := make(map[string]float64, 2)
	for _, dp := range aData.DataPoints {
		val, _ := dp.Attributes.Value(attribute.Key("outcome"))
		gotA[val.AsString()] = dp.Value
	}
	if gotA["ok"] != 7 || gotA["err"] != 3 {
		t.Fatalf("eshu_dp_capped_a_total values = %v, want {ok:7, err:3}", gotA)
	}

	bData, ok := metrics["eshu_dp_capped_b_total"].Data.(metricdata.Sum[float64])
	if !ok || len(bData.DataPoints) != 1 || bData.DataPoints[0].Value != 4 {
		t.Fatalf("eshu_dp_capped_b_total = %#v, want 1 series with value 4 (total cap)", metrics["eshu_dp_capped_b_total"])
	}
}

func TestSourceDoesNotReplayTelemetryWhenValidationFails(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	item := testWorkItem()
	res := completeResult(item, testSDKFact(item))
	res.Claim.WorkItemID = "mismatched-work-item"
	res.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_untrusted_total", Value: 1},
		},
	}

	source, err := NewSource(Config{
		Manifest:            testManifest(),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              &recordingRunner{result: res},
		Clock:               testObservedAt,
		TelemetryReplayer:   NewTelemetryReplayer(mp.Meter(CollectorTelemetryMeterName)),
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	if _, _, err := source.NextClaimed(context.Background(), item); err == nil {
		t.Fatal("NextClaimed() error = nil, want identity_mismatch error")
	}

	metrics := collectMetricMap(t, reader)
	if len(metrics) != 0 {
		t.Fatalf("invalid result replayed metrics %v, want empty", metrics)
	}
}

func TestSourceDefaultsTelemetryReplayerToGlobalMeterProvider(t *testing.T) {
	prevMP := otel.GetMeterProvider()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	otel.SetMeterProvider(mp)
	defer func() {
		otel.SetMeterProvider(prevMP)
		_ = mp.Shutdown(context.Background())
	}()

	item := testWorkItem()
	res := completeResult(item, testSDKFact(item))
	res.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_global_default_replay_total", Value: 6},
		},
	}

	source := mustNewSource(t, &recordingRunner{result: res}, nil)
	if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
		t.Fatalf("NextClaimed() = (ok=%v, err=%v), want (true, nil)", ok, err)
	}

	metrics := collectMetricMap(t, reader)
	got, ok := metrics["eshu_dp_global_default_replay_total"].Data.(metricdata.Sum[float64])
	if !ok || len(got.DataPoints) != 1 || got.DataPoints[0].Value != 6 {
		t.Fatalf("global default replay metric = %#v, want 6", metrics["eshu_dp_global_default_replay_total"])
	}
}
