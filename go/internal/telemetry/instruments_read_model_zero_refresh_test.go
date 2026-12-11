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
