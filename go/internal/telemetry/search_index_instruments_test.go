// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSearchIndexInstrumentsRecordBoundedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SearchIndexMutations == nil {
		t.Fatal("SearchIndexMutations counter was not registered")
	}
	if inst.SearchIndexErrors == nil {
		t.Fatal("SearchIndexErrors counter was not registered")
	}
	if inst.SearchIndexWriteDuration == nil {
		t.Fatal("SearchIndexWriteDuration histogram was not registered")
	}

	inst.SearchIndexMutations.Add(context.Background(), 5, metric.WithAttributes(
		AttrDomain("eshu_search_document"),
		AttrKind("term"),
		AttrOperation("upsert"),
		AttrResult("success"),
	))
	inst.SearchIndexErrors.Add(context.Background(), 1, metric.WithAttributes(
		AttrDomain("eshu_search_document"),
		AttrOperation("term_upsert"),
	))
	inst.SearchIndexWriteDuration.Record(context.Background(), 0.25, metric.WithAttributes(
		AttrDomain("eshu_search_document"),
		AttrOperation("term_upsert"),
		AttrResult("success"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_search_index_mutations_total", map[string]string{
		MetricDimensionDomain:    "eshu_search_document",
		MetricDimensionKind:      "term",
		MetricDimensionOperation: "upsert",
		MetricDimensionResult:    "success",
	}); got != 5 {
		t.Fatalf("search-index mutations = %d, want 5", got)
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_search_index_errors_total", map[string]string{
		MetricDimensionDomain:    "eshu_search_document",
		MetricDimensionOperation: "term_upsert",
	}); got != 1 {
		t.Fatalf("search-index errors = %d, want 1", got)
	}
	searchIndexHistogramPoint(t, rm, "eshu_dp_search_index_write_duration_seconds", map[string]string{
		MetricDimensionDomain:    "eshu_search_document",
		MetricDimensionOperation: "term_upsert",
		MetricDimensionResult:    "success",
	})
}

func TestSearchIndexPartitionInstrumentsRecordClosedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SearchIndexPartitionBytes == nil {
		t.Fatal("SearchIndexPartitionBytes gauge was not registered")
	}
	if inst.SearchIndexPartitionEstimatedRows == nil {
		t.Fatal("SearchIndexPartitionEstimatedRows gauge was not registered")
	}
	if inst.SearchIndexPartitionBytesPerRow == nil {
		t.Fatal("SearchIndexPartitionBytesPerRow gauge was not registered")
	}

	ctx := context.Background()
	inst.SearchIndexPartitionBytes.Record(ctx, 207544205312, metric.WithAttributes(
		attribute.String("partition", "p29"),
		attribute.String("component", "total"),
	))
	inst.SearchIndexPartitionEstimatedRows.Record(ctx, 386974, metric.WithAttributes(
		attribute.String("partition", "p29"),
	))
	inst.SearchIndexPartitionBytesPerRow.Record(ctx, 536256.0, metric.WithAttributes(
		attribute.String("partition", "p29"),
		attribute.String("component", "total"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := searchIndexPartitionGaugeValue(t, rm, "eshu_dp_search_index_partition_bytes", map[string]string{
		"partition": "p29", "component": "total",
	}); got != 207544205312 {
		t.Fatalf("partition bytes = %d, want 207544205312", got)
	}
	if got := searchIndexPartitionGaugeValue(t, rm, "eshu_dp_search_index_partition_estimated_rows", map[string]string{
		"partition": "p29",
	}); got != 386974 {
		t.Fatalf("partition estimated rows = %d, want 386974", got)
	}
}

func TestSearchIndexPartitionReindexInstrumentsRecordClosedLabels(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SearchIndexPartitionReindexRuns == nil ||
		inst.SearchIndexPartitionReindexBytesReclaimed == nil ||
		inst.SearchIndexPartitionReindexDuration == nil {
		t.Fatal("SearchIndexPartitionReindex* instruments were not registered")
	}

	ctx := context.Background()
	inst.SearchIndexPartitionReindexRuns.Add(ctx, 1, metric.WithAttributes(
		attribute.String("partition", "p29"),
		attribute.String("outcome", "reindexed"),
	))
	inst.SearchIndexPartitionReindexRuns.Add(ctx, 1, metric.WithAttributes(
		attribute.String("partition", "p30"),
		attribute.String("outcome", "skipped_max_index_bytes"),
	))
	inst.SearchIndexPartitionReindexBytesReclaimed.Add(ctx, 8<<30, metric.WithAttributes(
		attribute.String("partition", "p29"),
	))
	inst.SearchIndexPartitionReindexDuration.Record(ctx, 42.5, metric.WithAttributes(
		attribute.String("partition", "p29"),
		attribute.String("outcome", "reindexed"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total", map[string]string{
		"partition": "p29", "outcome": "reindexed",
	}); got != 1 {
		t.Fatalf("reindex total = %d, want 1", got)
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total", map[string]string{
		"partition": "p30", "outcome": "skipped_max_index_bytes",
	}); got != 1 {
		t.Fatalf("skipped_max_index_bytes total = %d, want 1", got)
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_search_index_partition_reindex_bytes_reclaimed_total", map[string]string{
		"partition": "p29",
	}); got != 8<<30 {
		t.Fatalf("bytes reclaimed = %d, want %d", got, 8<<30)
	}
	searchIndexHistogramPoint(t, rm, "eshu_dp_search_index_partition_reindex_duration_seconds", map[string]string{
		"partition": "p29", "outcome": "reindexed",
	})
}

func searchIndexPartitionGaugeValue(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	name string,
	wantAttrs map[string]string,
) int64 {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metricRecord := range scope.Metrics {
			if metricRecord.Name != name {
				continue
			}
			gauge, ok := metricRecord.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s data type = %T, want Int64 gauge", name, metricRecord.Data)
			}
			for _, point := range gauge.DataPoints {
				if searchIndexMetricPointHasAttrs(point.Attributes.ToSlice(), wantAttrs) {
					return point.Value
				}
			}
		}
	}
	t.Fatalf("gauge %s with attrs %#v not found", name, wantAttrs)
	return 0
}

func searchIndexCounterValue(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	name string,
	wantAttrs map[string]string,
) int64 {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metricRecord := range scope.Metrics {
			if metricRecord.Name != name {
				continue
			}
			sum, ok := metricRecord.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data type = %T, want Int64 sum", name, metricRecord.Data)
			}
			for _, point := range sum.DataPoints {
				if searchIndexMetricPointHasAttrs(point.Attributes.ToSlice(), wantAttrs) {
					return point.Value
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %#v not found", name, wantAttrs)
	return 0
}

func searchIndexHistogramPoint(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	name string,
	wantAttrs map[string]string,
) {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metricRecord := range scope.Metrics {
			if metricRecord.Name != name {
				continue
			}
			histogram, ok := metricRecord.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("%s data type = %T, want Float64 histogram", name, metricRecord.Data)
			}
			for _, point := range histogram.DataPoints {
				if searchIndexMetricPointHasAttrs(point.Attributes.ToSlice(), wantAttrs) {
					return
				}
			}
		}
	}
	t.Fatalf("histogram %s with attrs %#v not found", name, wantAttrs)
}

func searchIndexMetricPointHasAttrs(attrs []attribute.KeyValue, want map[string]string) bool {
	for wantKey, wantValue := range want {
		found := false
		for _, attr := range attrs {
			if string(attr.Key) == wantKey && attr.Value.AsString() == wantValue {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
