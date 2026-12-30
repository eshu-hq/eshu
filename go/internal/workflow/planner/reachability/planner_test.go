// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	coordreach "github.com/eshu-hq/eshu/go/internal/correlation/reachability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

const (
	testRepoA   = "repository:r_00000001"
	testRepoB   = "repository:r_00000002"
	testCommitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testCommitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type fakeGoModuleReader struct {
	mu      sync.Mutex
	filters []scannercomponent.GoModuleRepositoryFilter
	page    scannercomponent.GoModuleRepositoryPage
	err     error
}

func (f *fakeGoModuleReader) ListGoModuleRepositories(
	_ context.Context,
	filter scannercomponent.GoModuleRepositoryFilter,
) (scannercomponent.GoModuleRepositoryPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, filter)
	return f.page, f.err
}

func goReachabilityInstance(componentConfig string, hostOverride string) workflow.CollectorInstance {
	host := `{"source_system":"scanner_worker","scope":{"kind":"scanner_worker","id":"scanner_worker:go-reach-1"}}`
	if hostOverride != "" {
		host = hostOverride
	}
	cfg := `{"schema_version":"eshu.component.instance.v1","component_id":"` + scannercomponent.IDGoReachability +
		`","component_version":"1.0.0","manifest_digest":"sha256:abc","config_handle":"cfg-1","host":` + host +
		`,"runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"},"component_config":` + componentConfig + `}`
	ts := time.Date(2026, time.December, 25, 11, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     "go-reach-1",
		CollectorKind:  scope.CollectorScannerWorker,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  cfg,
		LastObservedAt: ts,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
}

func TestPlannerSkipsNonGoReachabilityScannerInstances(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"blank config":  "",
		"static target": `{"targets":[{"scope_id":"scanner://static/a"}]}`,
		"other component activation": `{"schema_version":"eshu.component.instance.v1","component_id":"eshu.scanner.other",` +
			`"component_version":"1.0.0","manifest_digest":"sha256:def","config_handle":"cfg-2",` +
			`"runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"}}`,
		"go reachability disabled": goReachabilityInstance(`{"derive_from_go_modules":{"enabled":false}}`, "").Configuration,
	}

	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := &fakeGoModuleReader{}
			planner := &Planner{GoModuleRepositoryReader: reader}
			plans, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
				Instance: workflow.CollectorInstance{
					InstanceID:    "scanner-1",
					CollectorKind: scope.CollectorScannerWorker,
					Mode:          workflow.CollectorModeScheduled,
					Enabled:       true,
					ClaimsEnabled: true,
					Configuration: cfg,
				},
				ObservedAt:        now,
				ReconcileInterval: 30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Plan(%s) error = %v", name, err)
			}
			if len(plans) != 0 {
				t.Fatalf("Plan(%s) returned %d plans, want 0", name, len(plans))
			}
			if len(reader.filters) != 0 {
				t.Fatalf("Plan(%s) queried reader %d times, want 0", name, len(reader.filters))
			}
		})
	}
}

func TestPlannerValidationErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)

	t.Run("mismatched host refused and logged", func(t *testing.T) {
		t.Parallel()
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))
		planner := &Planner{
			GoModuleRepositoryReader: &fakeGoModuleReader{},
			Logger:                   logger,
		}
		inst := goReachabilityInstance(
			`{"derive_from_go_modules":{"enabled":true}}`,
			`{"source_system":"git","scope":{"kind":"repository","id":"git:bad"}}`,
		)
		if _, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          inst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		}); err == nil {
			t.Fatal("Plan() error = nil, want host mismatch error")
		}
		if !strings.Contains(logBuf.String(), hostMismatchReason) {
			t.Fatalf("error log = %q, want reason %q", logBuf.String(), hostMismatchReason)
		}
	})

	t.Run("non-multiple, sub-second, and shorter-than-reconcile scan_interval refused", func(t *testing.T) {
		t.Parallel()
		planner := &Planner{GoModuleRepositoryReader: &fakeGoModuleReader{}}
		for _, badInterval := range []string{"500ms", "10s", "45s", "not-a-duration"} {
			inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"`+badInterval+`"}}`, "")
			if _, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
				Instance:          inst,
				ObservedAt:        now,
				ReconcileInterval: 30 * time.Second,
			}); err == nil {
				t.Fatalf("Plan(%s) error = nil, want interval validation error", badInterval)
			}
		}
	})

	t.Run("malformed activation config and nil host refused", func(t *testing.T) {
		t.Parallel()
		planner := &Planner{GoModuleRepositoryReader: &fakeGoModuleReader{}}
		badCfgInst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true}}`, "")
		badCfgInst.Configuration = `{"schema_version":"eshu.component.instance.v1","component_id":""}`
		if _, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          badCfgInst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		}); err == nil {
			t.Fatal("Plan(malformed activation) error = nil, want error")
		}
		nilHostInst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true}}`, "null")
		if _, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          nilHostInst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		}); err == nil {
			t.Fatal("Plan(nil host) error = nil, want host mismatch error")
		}
	})

	t.Run("missing reader fails closed", func(t *testing.T) {
		t.Parallel()
		planner := &Planner{}
		inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true}}`, "")
		if _, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          inst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		}); err == nil {
			t.Fatal("Plan() error = nil, want missing reader error")
		}
	})

	t.Run("reader error propagates wrapped", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("postgres unavailable")
		planner := &Planner{GoModuleRepositoryReader: &fakeGoModuleReader{err: boom}}
		inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true}}`, "")
		_, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
			Instance:          inst,
			ObservedAt:        now,
			ReconcileInterval: 30 * time.Second,
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped %v", err, boom)
		}
	})
}

func TestPlannerPlansRotationPageWithBlankRunIDAndEmitsTelemetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	reader := &fakeGoModuleReader{
		page: scannercomponent.GoModuleRepositoryPage{
			Candidates:      4,
			TotalCandidates: 4000, // 16 slots * 24h = 384h > 168h/2 = 84h -> warns
			Slot:            2,
			SlotCount:       16,
			EvidenceOnly:    1,
			Repositories: []scannercomponent.GoModuleRepository{
				{
					RepositoryID:    testRepoA,
					RemoteURL:       "https://github.com/acme/alpha",
					SourceCommitSHA: testCommitA,
				},
				{
					RepositoryID:    testRepoB,
					RemoteURL:       "file:///local/bad",
					SourceCommitSHA: testCommitB,
					HasGoEvidence:   true,
				},
			},
		},
	}

	planner := &Planner{
		GoModuleRepositoryReader:      reader,
		GenerationRetentionSoftCutoff: 168 * time.Hour,
		Instruments:                   instruments,
		Logger:                        logger,
	}
	inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`, "")
	plans, err := planner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          inst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if len(reader.filters) != 1 {
		t.Fatalf("reader calls = %d, want 1", len(reader.filters))
	}
	// ADR-0001: blank RunID guarantees core Postgres never queries workflow_runs.
	if reader.filters[0].RunID != "" {
		t.Fatalf("filter.RunID = %q, want blank (ADR-0001)", reader.filters[0].RunID)
	}
	if reader.filters[0].PageSize != scannercomponent.GoModulePageSize {
		t.Fatalf("filter.PageSize = %d, want %d", reader.filters[0].PageSize, scannercomponent.GoModulePageSize)
	}
	if len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("plans = %+v, want 1 plan with 1 valid work item", plans)
	}
	wantScope, _ := scannercomponent.GoReachabilityScopeID(testRepoA)
	if plans[0].Items[0].ScopeID != wantScope {
		t.Fatalf("item.ScopeID = %q, want %q", plans[0].Items[0].ScopeID, wantScope)
	}
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 1}); err != nil {
		t.Fatalf("OnAdmitted() error = %v", err)
	}
	logs := logBuf.String()
	for _, want := range []string{
		goRotationRetentionBreachName,
		"skipped_unsupported_remote_with_evidence=1",
		"enqueued_work_items=1",
		"evidence_only_repositories=1",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs missing %q:\n%s", want, logs)
		}
	}
	// Never log repository URLs.
	if strings.Contains(logs, "github.com/acme/alpha") || strings.Contains(logs, "file:///local/bad") {
		t.Fatalf("logs leaked repository URL:\n%s", logs)
	}

	// Empty page with short rotation triggers OnNoWork log and no retention warning.
	var emptyLog bytes.Buffer
	emptyPlanner := &Planner{
		GoModuleRepositoryReader:      &fakeGoModuleReader{page: scannercomponent.GoModuleRepositoryPage{SlotCount: 1}},
		GenerationRetentionSoftCutoff: 168 * time.Hour,
		Logger:                        slog.New(slog.NewTextHandler(&emptyLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	emptyInst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`, "")
	emptyPlans, err := emptyPlanner.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          emptyInst,
		ObservedAt:        now,
		ReconcileInterval: 0, // exercises default reconcile interval fallback
	})
	if err != nil {
		t.Fatalf("empty Plan() error = %v", err)
	}
	if len(emptyPlans) != 1 || len(emptyPlans[0].Items) != 0 {
		t.Fatalf("empty plans = %+v, want 1 empty plan", emptyPlans)
	}
	if err := emptyPlans[0].OnNoWork(t.Context()); err != nil {
		t.Fatalf("OnNoWork() error = %v", err)
	}
	if strings.Contains(emptyLog.String(), goRotationRetentionBreachName) {
		t.Fatalf("short rotation unexpectedly warned:\n%s", emptyLog.String())
	}
	if !strings.Contains(emptyLog.String(), "planned_work_items=0") || !strings.Contains(emptyLog.String(), "go-modules-scheduled-") {
		t.Fatalf("empty OnNoWork log missing expected fields:\n%s", emptyLog.String())
	}
	if got := goModulesPlanKey(workflow.CollectorInstance{}, now, 24*time.Hour, 0); !strings.HasPrefix(got, "go-modules-schedule-") {
		t.Fatalf("goModulesPlanKey(blank mode) = %q, want go-modules-schedule- prefix", got)
	}
}

type fakeClaimPlane struct {
	mu           sync.Mutex
	instances    []workflow.CollectorInstance
	openRuns     []workflow.Run
	createdRuns  []workflow.Run
	enqueued     []workflow.WorkItem
	enqueueErrAt int
	enqueueCalls int
}

func (f *fakeClaimPlane) ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]workflow.CollectorInstance(nil), f.instances...), nil
}

func (f *fakeClaimPlane) ListRuns(_ context.Context, status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var matched []workflow.Run
	for _, r := range f.openRuns {
		if r.Status == status {
			matched = append(matched, r)
		}
	}
	return claimplane.RunPage{Runs: matched}, nil
}

func (f *fakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdRuns = append(f.createdRuns, run)
	return nil
}

func (f *fakeClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueueCalls++
	if f.enqueueErrAt > 0 && f.enqueueCalls == f.enqueueErrAt {
		return 0, errors.New("transient enqueue failure")
	}
	f.enqueued = append(f.enqueued, items...)
	return len(items), nil
}

// TestPlannerThroughServiceOpenRunGuardAndReplay proves end-to-end integration
// with derivedplanner.Service:
//  1. A scope covered by a DIFFERENT open run (both core object format and
//     eshu-workflow array format) is dropped before admission.
//  2. A partial failure where CreateRun succeeded (so the same RunID is now
//     open in ListRuns) but EnqueueWorkItems failed replays idempotently on
//     the next tick instead of short-circuiting.
func TestPlannerThroughServiceOpenRunGuardAndReplay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	inst := goReachabilityInstance(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`, "")
	scopeA, _ := scannercomponent.GoReachabilityScopeID(testRepoA)
	scopeB, _ := scannercomponent.GoReachabilityScopeID(testRepoB)

	reader := &fakeGoModuleReader{
		page: scannercomponent.GoModuleRepositoryPage{
			Candidates:      2,
			TotalCandidates: 2,
			Slot:            0,
			SlotCount:       1,
			Repositories: []scannercomponent.GoModuleRepository{
				{RepositoryID: testRepoA, RemoteURL: "https://github.com/acme/alpha", SourceCommitSHA: testCommitA},
				{RepositoryID: testRepoB, RemoteURL: "https://github.com/acme/beta", SourceCommitSHA: testCommitB},
			},
		},
	}

	plane := &fakeClaimPlane{
		instances: []workflow.CollectorInstance{inst},
		// scopeA is already covered by a rival eshu-workflow array-format run.
		openRuns: []workflow.Run{{
			RunID:              "rival-run-1",
			Status:             workflow.RunStatusCollectionActive,
			RequestedCollector: inst.InstanceID,
			RequestedScopeSet:  `["` + scopeA + `"]`,
		}},
		enqueueErrAt: 1, // Fail first EnqueueWorkItems after CreateRun succeeds.
	}

	planner := &Planner{GoModuleRepositoryReader: reader}
	registry, err := derivedplanner.NewRegistry(planner)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	svc := derivedplanner.Service{
		ClaimPlane: plane,
		Registry:   registry,
	}

	// Tick 1: CreateRun succeeds for scopeB only, then EnqueueWorkItems fails.
	if err := svc.ReconcileOnce(t.Context(), now); err == nil {
		t.Fatal("Tick 1 expected transient enqueue error")
	}
	if len(plane.createdRuns) != 1 {
		t.Fatalf("createdRuns = %d, want 1", len(plane.createdRuns))
	}
	createdRun := plane.createdRuns[0]
	if strings.Contains(createdRun.RequestedScopeSet, scopeA) || !strings.Contains(createdRun.RequestedScopeSet, scopeB) {
		t.Fatalf("filtered RequestedScopeSet = %s, want only %s", createdRun.RequestedScopeSet, scopeB)
	}

	// Record the partially created run in openRuns so Tick 2 sees matching own RunID.
	plane.openRuns = append(plane.openRuns, workflow.Run{
		RunID:              createdRun.RunID,
		Status:             workflow.RunStatusCollectionPending,
		RequestedCollector: createdRun.RequestedCollector,
		RequestedScopeSet:  createdRun.RequestedScopeSet,
	})

	// Tick 2: MUST replay CreateRun + EnqueueWorkItems on matching own RunID and recover scopeB.
	if err := svc.ReconcileOnce(t.Context(), now); err != nil {
		t.Fatalf("Tick 2 replay error = %v", err)
	}
	if len(plane.enqueued) != 1 || plane.enqueued[0].ScopeID != scopeB {
		t.Fatalf("enqueued = %+v, want single recovered work item for %s", plane.enqueued, scopeB)
	}
	if plane.enqueued[0].RunID != createdRun.RunID {
		t.Fatalf("replayed item RunID = %q, want %q", plane.enqueued[0].RunID, createdRun.RunID)
	}
	// Verify TriggerKind matches reachability.RequestTriggerKind.
	if createdRun.TriggerKind != coordreach.RequestTriggerKind(coordreach.PlanRequest{Instance: inst}) {
		t.Fatalf("TriggerKind = %q, unexpected", createdRun.TriggerKind)
	}
}
