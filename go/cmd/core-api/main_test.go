// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestRunVersionFlagPrintsAndExitsZero(t *testing.T) {
	t.Parallel()
	if got := run([]string{"--version"}, func(string) string { return "" }, os.Stderr); got != 0 {
		t.Fatalf("run --version = %d, want 0", got)
	}
}

func TestCoreShutdownTimeoutDefaultsToThirtySeconds(t *testing.T) {
	t.Parallel()
	if got := coreShutdownTimeout(nil); got.String() != "30s" {
		t.Fatalf("default shutdown timeout = %s, want 30s", got)
	}
	if got := coreShutdownTimeout(func(string) string { return "bogus" }); got.String() != "30s" {
		t.Fatalf("invalid shutdown timeout = %s, want 30s fallback", got)
	}
	if got := coreShutdownTimeout(func(string) string { return "5s" }); got.String() != "5s" {
		t.Fatalf("shutdown timeout = %s, want 5s", got)
	}
}

func TestShutdownCoreServerRecordsDurationMetric(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	srv := &http.Server{ReadHeaderTimeout: time.Second}
	if err := shutdownCoreServer(srv, time.Second, instruments); err != nil {
		t.Fatalf("shutdownCoreServer() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var count uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_shutdown_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric data type = %T, want Histogram[float64]", m.Data)
			}
			for _, dp := range hist.DataPoints {
				count += dp.Count
			}
		}
	}
	if count != 1 {
		t.Fatalf("eshu_dp_shutdown_duration_seconds count = %d, want 1", count)
	}
}

func TestCoreBootstrapTelemetryHelpersEmitCounters(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ctx := context.Background()
	recordCoreAuthSecretSealResult(ctx, instruments, nil)
	recordCoreAuthSecretSealResult(ctx, instruments, errors.New("seal failed"))
	recordCoreAuthBootstrapCredentialGenerated(ctx, instruments, true)
	recordCoreAuthBootstrapCredentialGenerated(ctx, instruments, false)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					counts[m.Name] += dp.Value
				}
			}
		}
	}
	if counts["eshu_dp_auth_secret_seal_total"] != 2 {
		t.Fatalf("eshu_dp_auth_secret_seal_total = %d, want 2", counts["eshu_dp_auth_secret_seal_total"])
	}
	if counts["eshu_dp_auth_bootstrap_credential_generated_total"] != 2 {
		t.Fatalf("eshu_dp_auth_bootstrap_credential_generated_total = %d, want 2", counts["eshu_dp_auth_bootstrap_credential_generated_total"])
	}
}
