// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestContentSearchScopedInstrumentsRecordGroupedOperation(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.ContentSearchScoped == nil || inst.ContentSearchScopedDuration == nil {
		t.Fatal("ContentSearchScoped* instruments were not registered")
	}

	ctx := context.Background()
	attrs := metric.WithAttributes(
		AttrOperation("search_file_content_grouped_in_repos"),
		AttrScopeClass("multi"),
		AttrPatternClass("trigram"),
		AttrOutcome("ok"),
	)
	inst.ContentSearchScoped.Add(ctx, 1, attrs)
	inst.ContentSearchScopedDuration.Record(ctx, 0.042, attrs)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	want := map[string]string{
		MetricDimensionOperation:    "search_file_content_grouped_in_repos",
		MetricDimensionScopeClass:   "multi",
		MetricDimensionPatternClass: "trigram",
		MetricDimensionOutcome:      "ok",
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_content_search_scoped_total", want); got != 1 {
		t.Fatalf("content search scoped counter = %d, want 1", got)
	}
	searchIndexHistogramPoint(t, rm, "eshu_dp_content_search_scoped_duration_seconds", want)
}
