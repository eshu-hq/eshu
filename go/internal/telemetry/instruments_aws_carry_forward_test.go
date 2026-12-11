// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

// TestAWSCarryForwardAgeHistogramIsRegisteredWithTheContractBuckets is proof
// P8: the #12471 carry-age histogram is registered under its contract name,
// carries the 1h..30d second buckets, and keeps failure_class and outcome as
// its only labels.
func TestAWSCarryForwardAgeHistogramIsRegisteredWithTheContractBuckets(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("aws-carry-age"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.AWSCarryForwardAge == nil {
		t.Fatal("AWSCarryForwardAge was not registered")
	}
	ctx := context.Background()
	inst.AWSCarryForwardAge.Record(ctx, 90000, metric.WithAttributes(AttrFailureClass("throttled"), AttrOutcome("expired")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var found *metricdata.Histogram[float64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != contract.MetricAWSCarryForwardAge {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("%s data = %T, want a float64 histogram", m.Name, m.Data)
			}
			if m.Unit != "s" {
				t.Fatalf("%s unit = %q, want s", m.Name, m.Unit)
			}
			found = &hist
		}
	}
	if found == nil || len(found.DataPoints) != 1 {
		t.Fatalf("age histogram = %+v, want one data point", found)
	}
	wantBuckets := []float64{3600, 10800, 21600, 43200, 86400, 172800, 259200, 604800, 1209600, 2592000}
	if got := found.DataPoints[0].Bounds; !slices.Equal(got, wantBuckets) {
		t.Fatalf("bucket bounds = %v, want 1h,3h,6h,12h,24h,48h,72h,7d,14d,30d in seconds %v", got, wantBuckets)
	}
	if !slices.Equal(AWSCarryForwardAgeBuckets, wantBuckets) {
		t.Fatalf("AWSCarryForwardAgeBuckets = %v, want %v", AWSCarryForwardAgeBuckets, wantBuckets)
	}
	if got := found.DataPoints[0].Attributes.Len(); got != 2 {
		t.Fatalf("age labels = %v, want failure_class and outcome only", found.DataPoints[0].Attributes.ToSlice())
	}
}
