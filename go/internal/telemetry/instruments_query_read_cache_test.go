// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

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
