// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubContainerImageSupportSweeper struct {
	requests []ContainerImageSupportSweepRequest
	result   ContainerImageSupportSweepResult
	err      error
}

func (s *stubContainerImageSupportSweeper) SweepContainerImageSupports(
	_ context.Context,
	req ContainerImageSupportSweepRequest,
) (ContainerImageSupportSweepResult, error) {
	s.requests = append(s.requests, req)
	return s.result, s.err
}

type noopRetentionPruner struct{}

func (noopRetentionPruner) PruneSupersededGenerations(context.Context, Policy) (Result, error) {
	return Result{}, nil
}

func TestRunnerContainerImageSupportSweepMetricsAndCadence(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	sweeper := &stubContainerImageSupportSweeper{
		result: ContainerImageSupportSweepResult{
			UnreferencedSets: 7,
			RowsSwept: map[string]int64{
				"container_image_identity_supports":     42,
				"container_image_identity_support_sets": 3,
			},
			SetsSwept: 3,
			Skipped: map[string]int{
				"lock_busy":  1,
				"ineligible": 2,
			},
			Batches:        1,
			Capped:         "rows",
			CensusDuration: 15 * time.Millisecond,
			SweepDuration:  40 * time.Millisecond,
		},
	}
	runner := &Runner{
		Pruner:                       noopRetentionPruner{},
		ContainerImageSupportSweeper: sweeper,
		Instruments:                  inst,
		Config: Config{
			PollInterval: time.Hour,
			Policy: Policy{
				ContainerImageSupportRetentionDeletesEnabled: true,
				ContainerImageSupportRetentionRowCap:         50_000,
			},
		},
		Now: func() time.Time { return now },
	}

	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce #1: %v", err)
	}
	if len(sweeper.requests) != 1 || !sweeper.requests[0].Deletes || sweeper.requests[0].RowCap != 50_000 {
		t.Fatalf("requests = %+v, want 1 request with Deletes=true RowCap=50000", sweeper.requests)
	}

	// Within 1/6 poll interval (10m), sweep is not due yet.
	now = now.Add(5 * time.Minute)
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce #2: %v", err)
	}
	if len(sweeper.requests) != 1 {
		t.Fatalf("requests after 5m = %d, want 1", len(sweeper.requests))
	}

	// Past 1/6 poll interval (10m) after capped pass without lock_timeout, sweep runs again.
	now = now.Add(6 * time.Minute)
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce #3: %v", err)
	}
	if len(sweeper.requests) != 2 {
		t.Fatalf("requests after 11m = %d, want 2", len(sweeper.requests))
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		"eshu_dp_retention_container_image_support_unreferenced_sets",
		"eshu_dp_retention_container_image_support_rows_swept_total",
		"eshu_dp_retention_container_image_support_sets_skipped_total",
		"eshu_dp_retention_container_image_support_capped_total",
	} {
		if !seen[want] {
			t.Errorf("expected metric %q to be recorded; seen=%v", want, seen)
		}
	}
}

func TestRunnerContainerImageSupportSweepFailureDoesNotFailPass(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	sweeper := &stubContainerImageSupportSweeper{err: errors.New("boom")}
	runner := &Runner{
		Pruner:                       noopRetentionPruner{},
		ContainerImageSupportSweeper: sweeper,
		Instruments:                  inst,
		Config:                       Config{PollInterval: time.Hour},
	}
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil (sweep error must not fail retention pass)", err)
	}
	if len(sweeper.requests) != 1 || sweeper.requests[0].Deletes {
		t.Fatalf("requests = %+v, want 1 census-only request with Deletes=false", sweeper.requests)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_retention_container_image_support_unreferenced_sets" {
				t.Fatalf("failed census must not record %s", m.Name)
			}
		}
	}
}

func TestRunnerContainerImageSupportZeroDurationCleanCensusRecordsGauge(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	sweeper := &stubContainerImageSupportSweeper{
		result: ContainerImageSupportSweepResult{
			UnreferencedSets: 0,
			CensusSucceeded:  true,
			CensusDuration:   0,
		},
	}
	runner := &Runner{
		Pruner:                       noopRetentionPruner{},
		ContainerImageSupportSweeper: sweeper,
		Instruments:                  inst,
		Config:                       Config{PollInterval: time.Hour},
	}
	if _, err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	recorded := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_retention_container_image_support_unreferenced_sets" {
				recorded = true
			}
		}
	}
	if !recorded {
		t.Fatal("expected clean zero-duration census to record eshu_dp_retention_container_image_support_unreferenced_sets=0")
	}
}
