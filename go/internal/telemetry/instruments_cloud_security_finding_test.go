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

// TestCloudSecurityFindingSliceSkippedWarningsRegistered proves NewInstruments
// registers eshu_dp_cloud_security_finding_slice_skipped_warnings_total (#12538)
// as an int64 counter that exports one point per service label.
func TestCloudSecurityFindingSliceSkippedWarningsRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.CloudSecurityFindingSliceSkippedWarnings == nil {
		t.Fatal("CloudSecurityFindingSliceSkippedWarnings counter not registered")
	}
	ctx := context.Background()
	instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, 2,
		metric.WithAttributes(attribute.String(MetricDimensionService, "inspector2")))
	instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, 1,
		metric.WithAttributes(attribute.String(MetricDimensionService, "securityhub")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_slice_skipped_warnings_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s data = %T (monotonic %v), want a monotonic int64 sum", m.Name, m.Data, ok && sum.IsMonotonic)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(MetricDimensionService))
				got[service.AsString()] += point.Value
			}
		}
	}
	if got["inspector2"] != 2 || got["securityhub"] != 1 || len(got) != 2 {
		t.Fatalf("points by service = %v, want map[inspector2:2 securityhub:1]", got)
	}
}

// TestTransientTAWarningsExcludedRegistered proves NewInstruments registers
// eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total
// (#12523) as an int64 counter that exports one point per service and
// error_class pair.
func TestTransientTAWarningsExcludedRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.CloudSecurityFindingTransientTAWarningsExcluded == nil {
		t.Fatal("CloudSecurityFindingTransientTAWarningsExcluded counter not registered")
	}
	ctx := context.Background()
	instruments.CloudSecurityFindingTransientTAWarningsExcluded.Add(ctx, 1,
		metric.WithAttributes(AttrService("trustedadvisor"), AttrErrorClass("throttled")))
	instruments.CloudSecurityFindingTransientTAWarningsExcluded.Add(ctx, 2,
		metric.WithAttributes(AttrService("trustedadvisor"), AttrErrorClass("network_timeout")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s data = %T (monotonic %v), want a monotonic int64 sum", m.Name, m.Data, ok && sum.IsMonotonic)
			}
			for _, point := range sum.DataPoints {
				service, _ := point.Attributes.Value(attribute.Key(MetricDimensionService))
				class, _ := point.Attributes.Value(attribute.Key(MetricDimensionErrorClass))
				got[service.AsString()+"/"+class.AsString()] += point.Value
			}
		}
	}
	want := map[string]int64{"trustedadvisor/throttled": 1, "trustedadvisor/network_timeout": 2}
	if len(got) != len(want) {
		t.Fatalf("points = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("points = %v, want %v", got, want)
		}
	}
}
