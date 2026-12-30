// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

type fakeOpenScopeKey struct {
	kind       scope.CollectorKind
	instanceID string
	scopeID    string
}

type fakeClaimPlane struct {
	mu                    sync.Mutex
	instances             []workflow.CollectorInstance
	listInstErr           error
	listRunsFn            func(status workflow.RunStatus, limit int, cursor string) (claimplane.RunPage, error)
	createRunErr          error
	enqueueErr            error
	enqueueInsertOverride *int
	listRunsCalls         int
	createdRuns           []workflow.Run
	enqueuedItems         [][]workflow.WorkItem
	runsByID              map[string]workflow.Run
	workItemsByID         map[string]workflow.WorkItem
	openScopes            map[fakeOpenScopeKey]string
}

func (f *fakeClaimPlane) seedOpenScope(kind scope.CollectorKind, instanceID, scopeID, runID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openScopes == nil {
		f.openScopes = make(map[fakeOpenScopeKey]string)
	}
	f.openScopes[fakeOpenScopeKey{kind: kind, instanceID: instanceID, scopeID: scopeID}] = runID
}

func (f *fakeClaimPlane) ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listInstErr != nil {
		return nil, f.listInstErr
	}
	out := make([]workflow.CollectorInstance, len(f.instances))
	copy(out, f.instances)
	return out, nil
}

func (f *fakeClaimPlane) ListRuns(_ context.Context, status workflow.RunStatus, limit int, cursor string) (claimplane.RunPage, error) {
	f.mu.Lock()
	f.listRunsCalls++
	fn := f.listRunsFn
	if fn != nil {
		f.mu.Unlock()
		return fn(status, limit, cursor)
	}
	var matching []workflow.Run
	for _, run := range f.runsByID {
		if run.Status == status {
			matching = append(matching, run)
		}
	}
	f.mu.Unlock()
	slices.SortFunc(matching, func(a, b workflow.Run) int {
		return strings.Compare(a.RunID, b.RunID)
	})
	return claimplane.RunPage{Runs: matching}, nil
}

func (f *fakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	if err := run.Validate(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createRunErr != nil {
		return f.createRunErr
	}
	f.createdRuns = append(f.createdRuns, run)
	if f.runsByID == nil {
		f.runsByID = make(map[string]workflow.Run)
	}
	if _, exists := f.runsByID[run.RunID]; !exists {
		f.runsByID[run.RunID] = run
	}
	return nil
}

func (f *fakeClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	for _, item := range items {
		if err := item.Validate(); err != nil {
			return 0, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enqueueErr != nil {
		return 0, f.enqueueErr
	}
	copied := make([]workflow.WorkItem, len(items))
	copy(copied, items)
	f.enqueuedItems = append(f.enqueuedItems, copied)
	if f.enqueueInsertOverride != nil {
		return *f.enqueueInsertOverride, nil
	}
	if f.workItemsByID == nil {
		f.workItemsByID = make(map[string]workflow.WorkItem)
	}
	if f.openScopes == nil {
		f.openScopes = make(map[fakeOpenScopeKey]string)
	}
	inserted := 0
	for _, item := range items {
		if _, exists := f.workItemsByID[item.WorkItemID]; exists {
			continue
		}
		key := fakeOpenScopeKey{
			kind:       item.CollectorKind,
			instanceID: item.CollectorInstanceID,
			scopeID:    item.ScopeID,
		}
		if _, openExists := f.openScopes[key]; openExists {
			continue
		}
		f.workItemsByID[item.WorkItemID] = item
		f.openScopes[key] = item.RunID
		inserted++
	}
	return inserted, nil
}

type stubFamilyPlanner struct {
	kind   scope.CollectorKind
	planFn func(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error)
}

func (s stubFamilyPlanner) CollectorKind() scope.CollectorKind { return s.kind }
func (s stubFamilyPlanner) Plan(ctx context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	return s.planFn(ctx, input)
}

func makeTestInstance(id string, kind scope.CollectorKind) workflow.CollectorInstance {
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  kind,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  "{}",
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func makeTestItem(kind scope.CollectorKind, instanceID, runID, scopeID string) workflow.WorkItem {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	return workflow.WorkItem{
		WorkItemID:          runID + ":" + scopeID,
		RunID:               runID,
		CollectorKind:       kind,
		CollectorInstanceID: instanceID,
		SourceSystem:        string(kind),
		ScopeID:             scopeID,
		AcceptanceUnitID:    scopeID,
		SourceRunID:         "gen:" + scopeID,
		GenerationID:        "gen:" + scopeID,
		FairnessKey:         string(kind) + ":" + instanceID,
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
}

func TestRegistryValidation(t *testing.T) {
	t.Parallel()

	if _, err := derivedplanner.NewRegistry(nil); err == nil {
		t.Fatal("NewRegistry(nil) succeeded, want error")
	}
	if _, err := derivedplanner.NewRegistry(stubFamilyPlanner{kind: ""}); err == nil {
		t.Fatal("NewRegistry(blank kind) succeeded, want error")
	}
	p1 := stubFamilyPlanner{kind: scope.CollectorVulnerabilityIntelligence}
	p2 := stubFamilyPlanner{kind: scope.CollectorScannerWorker}
	if _, err := derivedplanner.NewRegistry(p1, p1); err == nil {
		t.Fatal("NewRegistry(duplicate) succeeded, want error")
	}
	reg, err := derivedplanner.NewRegistry(p1, p2)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	kinds := reg.Kinds()
	if len(kinds) != 2 || kinds[0] != scope.CollectorScannerWorker || kinds[1] != scope.CollectorVulnerabilityIntelligence {
		t.Fatalf("Kinds() = %v, want sorted [scanner_worker vulnerability_intelligence]", kinds)
	}
}

func TestServiceIsolatesFamilyFailuresAndFiltersInstances(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	disabled := makeTestInstance("vuln-disabled", scope.CollectorVulnerabilityIntelligence)
	disabled.Enabled = false
	noClaims := makeTestInstance("vuln-noclaims", scope.CollectorVulnerabilityIntelligence)
	noClaims.ClaimsEnabled = false
	deactivated := makeTestInstance("vuln-deactivated", scope.CollectorVulnerabilityIntelligence)
	deactivated.DeactivatedAt = now

	plane := &fakeClaimPlane{
		instances: []workflow.CollectorInstance{
			disabled,
			noClaims,
			deactivated,
			makeTestInstance("unregistered-1", scope.CollectorGit),
			makeTestInstance("scanner-sick", scope.CollectorScannerWorker),
			makeTestInstance("vuln-healthy", scope.CollectorVulnerabilityIntelligence),
		},
	}

	var admittedOutcome derivedplanner.AdmissionOutcome
	admittedCalled := false
	reg, err := derivedplanner.NewRegistry(
		stubFamilyPlanner{
			kind: scope.CollectorScannerWorker,
			planFn: func(context.Context, derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				return nil, errors.New("reachability store down")
			},
		},
		stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, in derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				if in.Instance.InstanceID != "vuln-healthy" {
					t.Errorf("unexpected instance %q passed to vulnerability planner", in.Instance.InstanceID)
				}
				runID := "vulnerability_intelligence:vuln-healthy:schedule:derived:k1"
				item := makeTestItem(scope.CollectorVulnerabilityIntelligence, in.Instance.InstanceID, runID, "vuln-intel://osv/npm/lodash")
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              runID,
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-healthy","targets":[{"scope_id":"vuln-intel://osv/npm/lodash"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{item},
					OnAdmitted: func(_ context.Context, outcome derivedplanner.AdmissionOutcome) error {
						admittedCalled = true
						admittedOutcome = outcome
						return nil
					},
				}}, nil
			},
		},
	)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	metrics, err := derivedplanner.NewMetrics(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewMetrics() error = %v", err)
	}

	svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg, Metrics: metrics}
	err = svc.ReconcileOnce(context.Background(), now)
	if err == nil {
		t.Fatal("ReconcileOnce() error = nil, want joined error from sick scanner family")
	}
	if !admittedCalled {
		t.Fatal("healthy vulnerability family was blocked by sick sibling family")
	}
	if admittedOutcome.InsertedWorkItems != 1 || len(plane.createdRuns) != 1 || len(plane.enqueuedItems) != 1 {
		t.Fatalf("healthy admission = (%+v, runs=%d, batches=%d), want 1 inserted",
			admittedOutcome, len(plane.createdRuns), len(plane.enqueuedItems))
	}
}

func TestServiceFailClosedOnClaimPlaneTransportFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name         string
		createRunErr error
		enqueueErr   error
	}{
		{name: "CreateRun error prevents OnAdmitted", createRunErr: errors.New("claim plane 503")},
		{name: "EnqueueWorkItems error prevents OnAdmitted", enqueueErr: errors.New("claim plane timeout")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plane := &fakeClaimPlane{
				instances:    []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
				createRunErr: tc.createRunErr,
				enqueueErr:   tc.enqueueErr,
			}
			callbackRan := false
			reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
				kind: scope.CollectorVulnerabilityIntelligence,
				planFn: func(context.Context, derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
					return []derivedplanner.PlannedRun{{
						Run: workflow.Run{
							RunID:              "run-1",
							TriggerKind:        workflow.TriggerKindSchedule,
							Status:             workflow.RunStatusCollectionPending,
							RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
							CreatedAt:          now,
							UpdatedAt:          now,
						},
						Items: []workflow.WorkItem{
							makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "run-1", "scope-1"),
						},
						OnAdmitted: func(context.Context, derivedplanner.AdmissionOutcome) error {
							callbackRan = true
							return nil
						},
					}}, nil
				},
			})
			svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}
			if err := svc.ReconcileOnce(context.Background(), now); err == nil {
				t.Fatal("ReconcileOnce() error = nil, want transport error")
			}
			if callbackRan {
				t.Fatal("OnAdmitted ran after claim-plane failure; cursors/watermarks must never advance pre-admission")
			}
		})
	}
}

func TestServiceOnNoWorkAndRunLoopCancel(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	plane := &fakeClaimPlane{
		instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
	}
	noWorkCalls := 0
	reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
		kind: scope.CollectorVulnerabilityIntelligence,
		planFn: func(context.Context, derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
			return []derivedplanner.PlannedRun{{
				OnNoWork: func(context.Context) error {
					noWorkCalls++
					return nil
				},
			}}, nil
		},
	})
	svc := derivedplanner.Service{
		ClaimPlane: plane,
		Registry:   reg,
		Config:     derivedplanner.Config{ReconcileInterval: 10 * time.Millisecond},
		Now:        func() time.Time { return now },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	if err := svc.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if noWorkCalls == 0 {
		t.Fatal("expected OnNoWork to be invoked at least once")
	}
	if len(plane.createdRuns) != 0 {
		t.Fatalf("createdRuns = %d, want 0 for empty plans", len(plane.createdRuns))
	}
}
