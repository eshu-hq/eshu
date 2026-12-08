// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"errors"
	"net/http"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]metricdata.Metrics{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func newTestInstruments(t *testing.T) (*sdkmetric.ManualReader, *telemetry.Instruments) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return reader, inst
}

func TestQueryDeploymentConfigRecordsMetricsOnOK(t *testing.T) {
	t.Parallel()

	reader, inst := newTestInstruments(t)
	h := &Handler{Store: &fakeReader{}, Instruments: inst}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:      auth.AuthModeShared,
		AllScopes: true,
	})
	rec := serveRequest(t, h, ctx, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	metrics := collectMetrics(t, reader)
	duration, ok := metrics["eshu_dp_deployment_config_query_duration_seconds"]
	if !ok {
		t.Fatal("DeploymentConfigQueryDuration histogram was not recorded")
	}
	hist, ok := duration.Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("duration data = %T, want Histogram[float64]", duration.Data)
	}
	if len(hist.DataPoints) != 1 || hist.DataPoints[0].Count != 1 {
		t.Fatalf("duration data points = %+v, want 1 point with count=1", hist.DataPoints)
	}
	if outcome, _ := hist.DataPoints[0].Attributes.Value("outcome"); outcome.AsString() != "ok" {
		t.Errorf("duration outcome = %q, want ok", outcome.AsString())
	}
	if errs, hasErrs := metrics["eshu_dp_deployment_config_query_errors_total"]; hasErrs {
		if sum, ok := errs.Data.(metricdata.Sum[int64]); ok && len(sum.DataPoints) > 0 && sum.DataPoints[0].Value != 0 {
			t.Errorf("DeploymentConfigQueryErrors incremented on ok: %+v", sum.DataPoints)
		}
	}
}

func TestQueryDeploymentConfigRecordsMetricsOnError(t *testing.T) {
	t.Parallel()

	reader, inst := newTestInstruments(t)
	h := &Handler{Store: &fakeReader{err: errors.New("boom")}, Instruments: inst}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:      auth.AuthModeShared,
		AllScopes: true,
	})
	rec := serveRequest(t, h, ctx, `{}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}

	metrics := collectMetrics(t, reader)
	duration, ok := metrics["eshu_dp_deployment_config_query_duration_seconds"]
	if !ok {
		t.Fatal("DeploymentConfigQueryDuration histogram was not recorded on error")
	}
	hist := duration.Data.(metricdata.Histogram[float64])
	if len(hist.DataPoints) != 1 || hist.DataPoints[0].Count != 1 {
		t.Fatalf("duration data points = %+v, want 1 point with count=1", hist.DataPoints)
	}
	if outcome, _ := hist.DataPoints[0].Attributes.Value("outcome"); outcome.AsString() != "error" {
		t.Errorf("duration outcome = %q, want error", outcome.AsString())
	}

	errsMetric, ok := metrics["eshu_dp_deployment_config_query_errors_total"]
	if !ok {
		t.Fatal("DeploymentConfigQueryErrors counter was not recorded on error")
	}
	sum, ok := errsMetric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("errors data = %T, want Sum[int64]", errsMetric.Data)
	}
	if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("errors data points = %+v, want 1 point with value=1", sum.DataPoints)
	}
}
