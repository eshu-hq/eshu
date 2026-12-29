// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

func TestPlannerRejectsNonDefaultScanIntervalUnlessFenceIntervalMatches(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	reader := &fakeGoModuleReader{
		page: scannercomponent.GoModuleRepositoryPage{SlotCount: 1},
	}

	// Non-default scan_interval (168h or 1h) must fail closed when lifecycle
	// fencers run at DefaultScanInterval (24h).
	for _, interval := range []string{"1h", "168h"} {
		planner := &Planner{GoModuleRepositoryReader: reader}
		inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"`+interval+`"}}`, "")
		_, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          inst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		})
		if err == nil || !strings.Contains(err.Error(), "lifecycle stale-evidence fence interval") {
			t.Fatalf("Plan(scan_interval=%s) err = %v, want fence-interval mismatch error", interval, err)
		}
	}

	// Explicit matching ExpectedFenceScanInterval succeeds cleanly.
	planner := &Planner{
		GoModuleRepositoryReader:  reader,
		ExpectedFenceScanInterval: time.Hour,
	}
	inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"1h"}}`, "")
	plans, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          inst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil || len(plans) != 1 {
		t.Fatalf("Plan(matching ExpectedFenceScanInterval) = (%d plans, %v), want (1, nil)", len(plans), err)
	}
}

func TestPlannerTelemetryOnlyFiresOnInsertedAdmissionAndOncePerNoWorkPlanKey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	metricReader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	reader := &fakeGoModuleReader{
		page: scannercomponent.GoModuleRepositoryPage{
			Candidates:      1,
			TotalCandidates: 1,
			Slot:            0,
			SlotCount:       1,
			Repositories: []scannercomponent.GoModuleRepository{{
				RepositoryID:    testRepoA,
				RemoteURL:       "https://github.com/acme/alpha",
				SourceCommitSHA: testCommitA,
			}},
		},
	}
	planner := &Planner{
		GoModuleRepositoryReader: reader,
		Instruments:              instruments,
		Logger:                   logger,
	}
	inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`, "")

	plans, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          inst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil || len(plans) != 1 {
		t.Fatalf("Plan() = (%d, %v), want (1, nil)", len(plans), err)
	}

	// Guard-dropped or replay tick with InsertedWorkItems == 0 must emit 0
	// metric increments and 0 INFO logs.
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 0}); err != nil {
		t.Fatalf("OnAdmitted(0) error = %v", err)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("OnAdmitted(0) unexpectedly logged: %q", logBuf.String())
	}
	if got := collectDerivedPlannedSum(t, metricReader); got != 0 {
		t.Fatalf("planned metric after InsertedWorkItems=0 = %d, want 0", got)
	}

	// Real admission increments metric by InsertedWorkItems and logs once.
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 1}); err != nil {
		t.Fatalf("OnAdmitted(1) error = %v", err)
	}
	if got := collectDerivedPlannedSum(t, metricReader); got != 1 {
		t.Fatalf("planned metric after InsertedWorkItems=1 = %d, want 1", got)
	}
	if strings.Count(logBuf.String(), "enqueued_work_items=1") != 1 {
		t.Fatalf("logs = %q, want 1 admission log", logBuf.String())
	}

	// OnNoWork deduplicates repeated ticks within the same plan key and logs
	// again once the plan key rolls to the next day.
	var emptyLog bytes.Buffer
	emptyPlanner := &Planner{
		GoModuleRepositoryReader: &fakeGoModuleReader{page: scannercomponent.GoModuleRepositoryPage{SlotCount: 1}},
		Logger:                   slog.New(slog.NewTextHandler(&emptyLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	for range 2 {
		emptyPlans, err := emptyPlanner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          inst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("empty Plan() error = %v", err)
		}
		if err := emptyPlans[0].OnNoWork(t.Context()); err != nil {
			t.Fatalf("OnNoWork() error = %v", err)
		}
	}
	if got := strings.Count(emptyLog.String(), "planned_work_items=0"); got != 1 {
		t.Fatalf("same-bucket OnNoWork log count = %d, want 1", got)
	}
	if !strings.Contains(emptyLog.String(), "run_id=scanner_worker:go-reach-1:schedule:derived:go-modules-scheduled-") {
		t.Fatalf("OnNoWork log missing deterministic run_id:\n%s", emptyLog.String())
	}
	nextDayPlans, err := emptyPlanner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          inst,
		ObservedAt:        now.Add(24 * time.Hour),
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("next-day Plan() error = %v", err)
	}
	if err := nextDayPlans[0].OnNoWork(t.Context()); err != nil {
		t.Fatalf("next-day OnNoWork() error = %v", err)
	}
	if got := strings.Count(emptyLog.String(), "planned_work_items=0"); got != 2 {
		t.Fatalf("after rollover OnNoWork log count = %d, want 2", got)
	}
}

func TestPlannerBootstrapInstanceTriggerAndPlanKey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`, "")
	inst.Bootstrap = true
	inst.Mode = workflow.CollectorModeContinuous

	planner := &Planner{
		GoModuleRepositoryReader: &fakeGoModuleReader{
			page: scannercomponent.GoModuleRepositoryPage{
				Candidates:      1,
				TotalCandidates: 1,
				SlotCount:       1,
				Repositories: []scannercomponent.GoModuleRepository{{
					RepositoryID:    testRepoA,
					RemoteURL:       "https://github.com/acme/alpha",
					SourceCommitSHA: testCommitA,
				}},
			},
		},
	}
	plans, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          inst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil || len(plans) != 1 {
		t.Fatalf("bootstrap Plan() = (%d, %v), want (1, nil)", len(plans), err)
	}
	if plans[0].Run.TriggerKind != workflow.TriggerKindBootstrap {
		t.Fatalf("TriggerKind = %q, want %q", plans[0].Run.TriggerKind, workflow.TriggerKindBootstrap)
	}
	if !strings.Contains(plans[0].Run.RunID, ":bootstrap:derived:go-modules-continuous-") {
		t.Fatalf("bootstrap RunID = %q, want :bootstrap:derived:go-modules-continuous-", plans[0].Run.RunID)
	}
}

func collectDerivedPlannedSum(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var sum int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if !strings.Contains(m.Name, "activation_derived_scopes_planned") {
				continue
			}
			if data, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range data.DataPoints {
					sum += dp.Value
				}
			}
		}
	}
	return sum
}
