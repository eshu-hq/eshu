// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"io"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// TestBuildProjectorServiceWiresDeltaBaselineFence fails when the projector
// binary builds its Service without the #7319 delta-baseline fence.
func TestBuildProjectorServiceWiresDeltaBaselineFence(t *testing.T) {
	t.Parallel()
	service, err := buildProjectorService(unreachableSQLDB(t), &noopCanonicalWriter{},
		func(string) string { return "" }, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildProjectorService() = %v", err)
	}
	if service.DeltaBaselineFence == nil {
		t.Fatal("DeltaBaselineFence = nil, want the projector queue")
	}
	if _, ok := service.DeltaBaselineFence.(postgres.ProjectorQueue); !ok {
		t.Fatalf("DeltaBaselineFence type = %T, want postgres.ProjectorQueue", service.DeltaBaselineFence)
	}
}

// TestBuildProjectorServiceWiresWriteMarker fails when the binary builds its projector Service
// without the #7389 projection write-start marker.
func TestBuildProjectorServiceWiresWriteMarker(t *testing.T) {
	t.Parallel()
	service, err := buildProjectorService(unreachableSQLDB(t), &noopCanonicalWriter{},
		func(string) string { return "" }, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildProjectorService() = %v", err)
	}
	if _, ok := service.WriteMarker.(postgres.ProjectorQueue); !ok {
		t.Fatalf("WriteMarker type = %T, want postgres.ProjectorQueue", service.WriteMarker)
	}
}

func TestBuildProjectorServiceWiresConfigStateDriftTrigger(t *testing.T) {
	t.Parallel()

	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service, err := buildProjectorService(unreachableSQLDB(t), &noopCanonicalWriter{},
		func(string) string { return "" }, nil, instruments, logger)
	if err != nil {
		t.Fatalf("buildProjectorService() = %v", err)
	}
	pq, ok := service.WorkSource.(postgres.ProjectorQueue)
	if !ok {
		t.Fatalf("WorkSource type = %T, want postgres.ProjectorQueue", service.WorkSource)
	}
	trigger, ok := pq.ConfigStateDriftTrigger.(postgres.ConfigStateDriftRuntimeTrigger)
	if !ok {
		t.Fatalf("ConfigStateDriftTrigger type = %T, want postgres.ConfigStateDriftRuntimeTrigger", pq.ConfigStateDriftTrigger)
	}
	if trigger.Queue == nil {
		t.Fatal("ConfigStateDriftTrigger.Queue = nil, want wired ReducerIntentWriter")
	}
	if trigger.DB == nil {
		t.Fatal("ConfigStateDriftTrigger.DB = nil, want wired database")
	}
	if trigger.Instruments != instruments {
		t.Fatalf("ConfigStateDriftTrigger.Instruments = %v, want wiring instruments", trigger.Instruments)
	}
}
