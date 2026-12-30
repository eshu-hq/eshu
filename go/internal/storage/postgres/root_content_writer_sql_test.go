// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Test-only SQL and batch-size aliases bound directly to the canonical
// constants in the content subpackage so root test fakes and live benchmarks
// cannot drift from shipped SQL.
const (
	staleFingerprintEntityIDsSQL             = contentstore.StaleFingerprintEntityIDsSQL
	staleFingerprintBandEntityIDsSQL         = contentstore.StaleFingerprintBandEntityIDsSQL
	listContentFilePathsSQL                  = contentstore.ListContentFilePathsSQL
	updateSingleMetadataOnlyContentFileQuery = contentstore.UpdateSingleMetadataOnlyContentFileQuery
	contentEntityBatchSize                   = contentstore.ContentEntityBatchSize
	upsertContentEntityBatchPrefix           = contentstore.UpsertContentEntityBatchPrefix
	upsertContentEntityBatchSuffix           = contentstore.UpsertContentEntityBatchSuffix
)

func newDeriveMeter(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("infra-inventory-derive-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

func configArtifactDeriveSeries(t *testing.T, reader *sdkmetric.ManualReader) (map[[2]string]int64, map[string]int64) {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatalf("collect: %v", err)
	}
	counts := map[[2]string]int64{}
	durations := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_config_artifact_derives_total":
				for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
					trigger, _ := point.Attributes.Value("trigger")
					outcome, _ := point.Attributes.Value("outcome")
					counts[[2]string{trigger.AsString(), outcome.AsString()}] += point.Value
				}
			case "eshu_dp_config_artifact_derive_duration_seconds":
				for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					trigger, _ := point.Attributes.Value("trigger")
					durations[trigger.AsString()] += int64(point.Count)
				}
			}
		}
	}
	return counts, durations
}
