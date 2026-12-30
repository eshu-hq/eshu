// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry // Consolidated test coverage for the storage domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// --- Consolidated from instruments_content_file_upserts_test.go (issue #13610). ---

// TestContentFileUpsertContract pins the closed outcome and snapshot value
// sets of eshu_dp_content_file_upserts_total (#8950) and that NewInstruments
// registers both counters.
func TestContentFileUpsertContract(t *testing.T) {
	t.Parallel()

	wantOutcomes := []string{"inserted", "unchanged_skipped", "metadata_only", "content_changed"}
	gotOutcomes := []string{
		ContentFileUpsertOutcomeInserted,
		ContentFileUpsertOutcomeUnchangedSkipped,
		ContentFileUpsertOutcomeMetadataOnly,
		ContentFileUpsertOutcomeContentChanged,
	}
	if !slices.Equal(gotOutcomes, wantOutcomes) {
		t.Fatalf("content file upsert outcomes = %v, want the closed set %v", gotOutcomes, wantOutcomes)
	}
	if got, want := []string{ContentFileSnapshotFull, ContentFileSnapshotDelta}, []string{"full", "delta"}; !slices.Equal(got, want) {
		t.Fatalf("content file snapshot values = %v, want the closed set %v", got, want)
	}
	if got, want := []string{ContentFileUnclassifiedSampledOut, ContentFileUnclassifiedClassifyFailed}, []string{"sampled_out", "classify_failed"}; !slices.Equal(got, want) {
		t.Fatalf("content file unclassified reasons = %v, want the closed set %v", got, want)
	}
	if got, want := []string{ContentFileBatchSmall, ContentFileBatchLarge}, []string{"small", "large"}; !slices.Equal(got, want) {
		t.Fatalf("content file batch classes = %v, want the closed set %v", got, want)
	}
	if got, want := MetricDimensionBatchClass, "batch_class"; got != want {
		t.Fatalf("MetricDimensionBatchClass = %q, want %q", got, want)
	}
	if !slices.Contains(MetricDimensionKeys(), "batch_class") {
		t.Fatal("batch_class is not in the frozen MetricDimensionKeys registry")
	}
	if got, want := MetricDimensionSnapshot, "snapshot"; got != want {
		t.Fatalf("MetricDimensionSnapshot = %q, want %q", got, want)
	}
	if !slices.Contains(MetricDimensionKeys(), "snapshot") {
		t.Fatal("snapshot is not in the frozen MetricDimensionKeys registry")
	}

	instruments, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.ContentFileUpserts == nil {
		t.Fatal("ContentFileUpserts counter not registered")
	}
	if instruments.ContentFileUpsertBodyBytes == nil {
		t.Fatal("ContentFileUpsertBodyBytes counter not registered")
	}
	if instruments.ContentFileUpsertUnclassifiedBodyBytes == nil {
		t.Fatal("ContentFileUpsertUnclassifiedBodyBytes counter not registered")
	}
	if instruments.ContentFileUpsertUnclassifiedRows == nil {
		t.Fatal("ContentFileUpsertUnclassifiedRows counter not registered")
	}
	if instruments.ContentFileWriteConflictRetries == nil {
		t.Fatal("ContentFileWriteConflictRetries counter not registered")
	}
}

// TestContentFileUpsertScrapeNames pins the Prometheus series names operators
// query (#8950): the exporter must not rewrite either counter name.
func TestContentFileUpsertScrapeNames(t *testing.T) {
	providers := newTestProviders(t)
	instruments, err := NewInstruments(providers.MeterProvider.Meter("eshu/content-file-upserts-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	ctx := context.Background()
	instruments.ContentFileUpserts.Add(ctx, 3, metric.WithAttributes(
		AttrOutcome(ContentFileUpsertOutcomeMetadataOnly), AttrSnapshot(ContentFileSnapshotFull), AttrBatchClass(ContentFileBatchLarge)))
	instruments.ContentFileUpsertBodyBytes.Add(ctx, 1024, metric.WithAttributes(
		AttrOutcome(ContentFileUpsertOutcomeMetadataOnly), AttrSnapshot(ContentFileSnapshotFull), AttrBatchClass(ContentFileBatchLarge)))
	instruments.ContentFileUpsertUnclassifiedBodyBytes.Add(ctx, 2048, metric.WithAttributes(
		AttrReason(ContentFileUnclassifiedSampledOut), AttrSnapshot(ContentFileSnapshotDelta), AttrBatchClass(ContentFileBatchSmall)))

	instruments.ContentFileUpsertUnclassifiedRows.Add(ctx, 7, metric.WithAttributes(
		AttrReason(ContentFileUnclassifiedSampledOut), AttrSnapshot(ContentFileSnapshotDelta), AttrBatchClass(ContentFileBatchSmall)))

	instruments.ContentFileWriteConflictRetries.Add(ctx, 2, metric.WithAttributes(
		attribute.String(MetricDimensionFailureClass, "deadlock")))

	code, body := scrapeMetrics(providers.PrometheusHandler)
	if code != http.StatusOK {
		t.Fatalf("scrape status = %d, want 200: %s", code, body)
	}
	for _, want := range []string{
		`eshu_dp_content_file_upserts_total{`,
		`outcome="metadata_only"`,
		`snapshot="full"`,
		`eshu_dp_content_file_upsert_body_bytes_total{`,
		`eshu_dp_content_file_upsert_unclassified_rows_total{`,
		`eshu_dp_content_file_upsert_unclassified_body_bytes_total{`,
		`reason="sampled_out"`,
		`batch_class="small"`,
		`batch_class="large"`,
		`eshu_dp_content_file_write_conflict_retries_total{`,
		`failure_class="deadlock"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape lacks %q", want)
		}
	}
}

// --- Consolidated from instruments_content_search_index_finalize_test.go (issue #13610). ---

func TestContentSearchIndexFinalizeInstrumentsRecordClosedOutcomes(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	for _, outcome := range []string{
		ContentSearchIndexFinalizeOutcomeSuccess,
		ContentSearchIndexFinalizeOutcomeSkipped,
		ContentSearchIndexFinalizeOutcomeError,
		ContentSearchIndexFinalizeOutcomeCanceled,
		"not_an_outcome",
	} {
		inst.RecordContentSearchIndexFinalizeRun(ctx, outcome)
		inst.RecordContentSearchIndexFinalizeDuration(ctx, outcome, 1.5)
	}
	inst.RecordContentSearchIndexFinalizeLastSuccess(ctx, 1_700_000_000)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	runs := map[string]int64{}
	var durationPoints, gaugeValue int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_content_search_index_finalize_runs_total":
				for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
					value, _ := point.Attributes.Value(MetricDimensionOutcome)
					runs[value.AsString()] += point.Value
				}
			case "eshu_dp_content_search_index_finalize_duration_seconds":
				for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					durationPoints += int64(point.Count)
				}
			case "eshu_dp_content_search_index_finalize_last_success_unixtime":
				gaugeValue = m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
			}
		}
	}
	if len(runs) != 4 || runs["not_an_outcome"] != 0 {
		t.Fatalf("runs = %v, want exactly the four closed outcomes", runs)
	}
	if durationPoints != 4 {
		t.Fatalf("duration observations = %d, want 4 (unknown outcome dropped)", durationPoints)
	}
	if gaugeValue != 1_700_000_000 {
		t.Fatalf("last success gauge = %d, want 1700000000", gaugeValue)
	}
}

func TestContentSearchIndexFinalizeRecordersAreNilSafe(t *testing.T) {
	t.Parallel()

	var inst *Instruments
	ctx := context.Background()
	inst.RecordContentSearchIndexFinalizeRun(ctx, ContentSearchIndexFinalizeOutcomeSuccess)
	inst.RecordContentSearchIndexFinalizeDuration(ctx, ContentSearchIndexFinalizeOutcomeSuccess, 1)
	inst.RecordContentSearchIndexFinalizeLastSuccess(ctx, 1)
	(&Instruments{}).RecordContentSearchIndexFinalizeRun(ctx, ContentSearchIndexFinalizeOutcomeSuccess)
}

func TestContentSearchIndexFinalizeSpanAndGateLoopAreRegistered(t *testing.T) {
	t.Parallel()

	if !slices.Contains(SpanNames(), contract.SpanContentSearchIndexFinalize) {
		t.Fatalf("SpanNames() lacks %q", contract.SpanContentSearchIndexFinalize)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	inst.RecordMaintenanceGatePause(context.Background(), "content_search_index_finalize", MaintenanceGatePauseIndexBuild)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_reducer_maintenance_gate_pauses_total" {
				return
			}
		}
	}
	t.Fatal("maintenance gate pause for loop content_search_index_finalize was dropped")
}

// --- Consolidated from instruments_content_store_policy_test.go (issue #13610). ---

type fixedRawRows int64

func (f fixedRawRows) ContentPolicyRawRows(context.Context) (int64, error) { return int64(f), nil }

// TestContentPolicyRawRowsGaugeObservesTheCount registers the #8833 exposure
// gauge on a real meter and reads the value its observer reports.
func TestContentPolicyRawRowsGaugeObservesTheCount(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("raw-rows-test")
	inst := &Instruments{}
	if err := RegisterContentPolicyRawRowsObservableGauge(inst, meter, fixedRawRows(7)); err != nil {
		t.Fatalf("register: %v", err)
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var got int64 = -1
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_content_policy_raw_rows" {
				got = m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
			}
		}
	}
	if got != 7 {
		t.Fatalf("eshu_dp_content_policy_raw_rows = %d, want 7", got)
	}
	if err := RegisterContentPolicyRawRowsObservableGauge(inst, meter, nil); err != nil {
		t.Fatalf("a nil observer must be a no-op, got %v", err)
	}
}

// --- Consolidated from instruments_postgres_duration_test.go (issue #13610). ---

// TestPostgresQueryDurationCountsAPlannerScanInAFiniteBucket records the
// slowest owned-package planner read measured on the coordinator (129 s,
// #9422) through the registered histogram and reads it back from an SDK
// reader. The read must land in a finite bucket at or below 300 s, not in
// +Inf, so an operator can see a scan that slows from 60 s to 120 s. The
// bucket audit table is a copy of the boundaries and cannot catch a change to
// instruments.go; this test reads the registered instrument and pins its
// bounds to the postgres-query-seconds row of
// docs/internal/observability/telemetry-coverage.md, so dropping or moving any
// bucket fails here as well as in the coverage gate.
func TestPostgresQueryDurationCountsAPlannerScanInAFiniteBucket(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("postgres-duration-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.PostgresQueryDuration.Record(ctx, 129)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var point *metricdata.HistogramDataPoint[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_postgres_query_duration_seconds" {
				continue
			}
			data, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || len(data.DataPoints) != 1 {
				t.Fatalf("%s data = %T, want one histogram point", m.Name, m.Data)
			}
			point = &data.DataPoints[0]
		}
	}
	if point == nil {
		t.Fatal("eshu_dp_postgres_query_duration_seconds was not exported")
	}
	bounds := point.Bounds
	documented := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	if !slices.Equal(bounds, documented) {
		t.Fatalf("bounds = %v, want the documented set %v", bounds, documented)
	}
	if len(bounds) == 0 || bounds[len(bounds)-1] < 300 {
		t.Fatalf("top bound = %v, want at least 300 s", bounds)
	}
	for i, upper := range bounds {
		if 129 <= upper {
			if point.BucketCounts[i] != 1 {
				t.Fatalf("bucket <= %v count = %d, want the 129 s read there", upper, point.BucketCounts[i])
			}
			if i > 0 && bounds[i-1] < 60 {
				t.Fatalf("129 s shares a bucket (%v, %v] with reads under 60 s", bounds[i-1], upper)
			}
			return
		}
	}
	t.Fatalf("129 s fell in +Inf; bounds = %v", bounds)
}

// --- Consolidated from instruments_query_read_cache_test.go (issue #13610). ---

func TestQueryReadCacheInstruments(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})

	inst, err := NewInstruments(provider.Meter(DefaultSignalName))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ctx := context.Background()
	inst.RecordQueryReadCacheRequest(ctx, QueryReadCacheFamilySecurity, QueryReadCacheOutcomeMiss)
	inst.RecordQueryReadCacheRequest(ctx, QueryReadCacheFamilySecurity, QueryReadCacheOutcomeHit)
	inst.RecordQueryReadCacheRequest(ctx, QueryReadCacheFamilyStatus, QueryReadCacheOutcomeNotModified)
	inst.RecordQueryReadCacheEviction(ctx, QueryReadCacheFamilySupplyChain, QueryReadCacheEvictionPurge, 3)
	inst.RecordQueryReadCacheEviction(ctx, QueryReadCacheFamilySupplyChain, QueryReadCacheEvictionExpired, 0)
	inst.RecordQueryReadCacheSize(ctx, 7, 4096)

	var nilInst *Instruments
	nilInst.RecordQueryReadCacheRequest(ctx, QueryReadCacheFamilySecurity, QueryReadCacheOutcomeHit)
	nilInst.RecordQueryReadCacheEviction(ctx, QueryReadCacheFamilySecurity, QueryReadCacheEvictionCapacity, 1)
	nilInst.RecordQueryReadCacheSize(ctx, 1, 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	metricsByName := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			metricsByName[m.Name] = m
		}
	}

	for _, name := range []string{
		"eshu_dp_query_read_cache_requests_total",
		"eshu_dp_query_read_cache_evictions_total",
		"eshu_dp_query_read_cache_entries",
		"eshu_dp_query_read_cache_bytes",
	} {
		if _, ok := metricsByName[name]; !ok {
			t.Fatalf("missing metric %q", name)
		}
	}

	reqSum, ok := metricsByName["eshu_dp_query_read_cache_requests_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("requests metric data type = %T, want Sum[int64]", metricsByName["eshu_dp_query_read_cache_requests_total"].Data)
	}
	if len(reqSum.DataPoints) != 3 {
		t.Fatalf("requests datapoints = %d, want 3", len(reqSum.DataPoints))
	}

	evictSum, ok := metricsByName["eshu_dp_query_read_cache_evictions_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("evictions metric data type = %T, want Sum[int64]", metricsByName["eshu_dp_query_read_cache_evictions_total"].Data)
	}
	if len(evictSum.DataPoints) != 1 || evictSum.DataPoints[0].Value != 3 {
		t.Fatalf("evictions datapoints = %+v, want 1 datapoint with value 3", evictSum.DataPoints)
	}

	entriesGauge, ok := metricsByName["eshu_dp_query_read_cache_entries"].Data.(metricdata.Gauge[int64])
	if !ok || len(entriesGauge.DataPoints) != 1 || entriesGauge.DataPoints[0].Value != 7 {
		t.Fatalf("entries gauge = %+v, want value 7", metricsByName["eshu_dp_query_read_cache_entries"].Data)
	}

	bytesGauge, ok := metricsByName["eshu_dp_query_read_cache_bytes"].Data.(metricdata.Gauge[int64])
	if !ok || len(bytesGauge.DataPoints) != 1 || bytesGauge.DataPoints[0].Value != 4096 {
		t.Fatalf("bytes gauge = %+v, want value 4096", metricsByName["eshu_dp_query_read_cache_bytes"].Data)
	}

	if !slices.Contains(SpanNames(), SpanQueryReadCache) {
		t.Fatalf("SpanNames() missing %q", SpanQueryReadCache)
	}
}

// --- Consolidated from instruments_read_model_zero_refresh_test.go (issue #13610). ---

// TestReadModelZeroRefreshContract pins the closed lane and outcome value
// sets of eshu_dp_read_model_zero_refresh_total (#12436), that NewInstruments
// registers the counter, and that the recorder emits one point per
// (lane, outcome) with exactly those two attributes.
func TestReadModelZeroRefreshContract(t *testing.T) {
	t.Parallel()

	if got, want := []string{
		ReadModelZeroRefreshLaneObservabilityAssets,
		ReadModelZeroRefreshLanePagerDuty,
	}, []string{"observability_assets", "pagerduty"}; !slices.Equal(got, want) {
		t.Fatalf("zero-refresh lanes = %v, want %v", got, want)
	}
	if got, want := []string{
		ReadModelZeroRefreshOutcomeEmitted,
		ReadModelZeroRefreshOutcomeSkippedNoPriorRows,
		ReadModelZeroRefreshOutcomeRefreshed,
		ReadModelZeroRefreshOutcomeSuperseded,
	}, []string{"emitted", "skipped_no_prior_rows", "refreshed", "superseded"}; !slices.Equal(got, want) {
		t.Fatalf("zero-refresh outcomes = %v, want %v", got, want)
	}

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.ReadModelZeroRefresh == nil {
		t.Fatal("ReadModelZeroRefresh counter not registered")
	}
	ctx := context.Background()
	instruments.RecordReadModelZeroRefresh(ctx, ReadModelZeroRefreshLanePagerDuty, ReadModelZeroRefreshOutcomeSkippedNoPriorRows)
	instruments.RecordReadModelZeroRefresh(ctx, ReadModelZeroRefreshLanePagerDuty, ReadModelZeroRefreshOutcomeSkippedNoPriorRows)
	var nilInstruments *Instruments
	nilInstruments.RecordReadModelZeroRefresh(ctx, ReadModelZeroRefreshLanePagerDuty, ReadModelZeroRefreshOutcomeRefreshed)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != "eshu_dp_read_model_zero_refresh_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 {
				t.Fatalf("data = %#v, want one int64 sum point", m.Data)
			}
			point := sum.DataPoints[0]
			lane, _ := point.Attributes.Value("lane")
			outcome, _ := point.Attributes.Value("outcome")
			if point.Value != 2 || lane.AsString() != "pagerduty" || outcome.AsString() != "skipped_no_prior_rows" || point.Attributes.Len() != 2 {
				t.Fatalf("point = %#v, want value 2 lane=pagerduty outcome=skipped_no_prior_rows", point)
			}
			return
		}
	}
	t.Fatal("eshu_dp_read_model_zero_refresh_total not collected")
}
