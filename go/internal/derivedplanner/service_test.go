// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeClaimPlane struct {
	mu            sync.Mutex
	instances     []workflow.CollectorInstance
	listInstErr   error
	listRunsFn    func(status workflow.RunStatus, limit int, cursor string) (workflow.RunPage, error)
	createRunErr  error
	enqueueErr    error
	enqueueInsert int
	listRunsCalls int
	createdRuns   []workflow.Run
	enqueuedItems [][]workflow.WorkItem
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

func (f *fakeClaimPlane) ListRuns(_ context.Context, status workflow.RunStatus, limit int, cursor string) (workflow.RunPage, error) {
	f.mu.Lock()
	f.listRunsCalls++
	fn := f.listRunsFn
	f.mu.Unlock()
	if fn != nil {
		return fn(status, limit, cursor)
	}
	return workflow.RunPage{}, nil
}

func (f *fakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createRunErr != nil {
		return f.createRunErr
	}
	f.createdRuns = append(f.createdRuns, run)
	return nil
}

func (f *fakeClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enqueueErr != nil {
		return 0, f.enqueueErr
	}
	copied := make([]workflow.WorkItem, len(items))
	copy(copied, items)
	f.enqueuedItems = append(f.enqueuedItems, copied)
	if f.enqueueInsert >= 0 {
		return f.enqueueInsert, nil
	}
	return len(items), nil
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
		enqueueInsert: -1,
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

func TestServiceOpenRunGuardAndFailClosedPageCap(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	t.Run("drops covered scope and admits uncovered scope", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			enqueueInsert: -1,
			instances:     []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, _ int, _ string) (workflow.RunPage, error) {
				if status != workflow.RunStatusCollectionActive {
					return workflow.RunPage{}, nil
				}
				return workflow.RunPage{
					Runs: []workflow.Run{{
						RunID:              "existing-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionActive,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-covered"}]}`,
					}},
				}, nil
			},
		}
		var outcome derivedplanner.AdmissionOutcome
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, in derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				if !in.OpenRuns.HasOpenScope(scope.CollectorVulnerabilityIntelligence, "vuln-1", "scope-covered") {
					t.Error("OpenRuns missing scope-covered")
				}
				if !in.OpenRuns.HasCollectionOpenScope(scope.CollectorVulnerabilityIntelligence, "vuln-1", "scope-covered") {
					t.Error("OpenRuns missing collection-open scope-covered")
				}
				runID := "new-run"
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              runID,
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-covered"},{"scope_id":"scope-fresh"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "scope-covered"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "scope-fresh"),
					},
					OnAdmitted: func(_ context.Context, got derivedplanner.AdmissionOutcome) error {
						outcome = got
						return nil
					},
				}}, nil
			},
		})
		svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}
		if err := svc.ReconcileOnce(context.Background(), now); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		if len(plane.enqueuedItems) != 1 || len(plane.enqueuedItems[0]) != 1 || plane.enqueuedItems[0][0].ScopeID != "scope-fresh" {
			t.Fatalf("enqueued items = %+v, want only scope-fresh", plane.enqueuedItems)
		}
		if _, ok := outcome.AdmittedScopes["scope-covered"]; ok {
			t.Fatal("AdmittedScopes must not include covered scope")
		}
		if _, ok := outcome.AdmittedScopes["scope-fresh"]; !ok {
			t.Fatal("AdmittedScopes missing scope-fresh")
		}
	})

	t.Run("skips admission when exact run id is open", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			enqueueInsert: -1,
			instances:     []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, _ int, _ string) (workflow.RunPage, error) {
				if status != workflow.RunStatusReducerConverging {
					return workflow.RunPage{}, nil
				}
				return workflow.RunPage{
					Runs: []workflow.Run{{
						RunID:              "same-run-id",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusReducerConverging,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-other"}]}`,
					}},
				}, nil
			},
		}
		var outcome derivedplanner.AdmissionOutcome
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              "same-run-id",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "same-run-id", "scope-fresh"),
					},
					OnAdmitted: func(_ context.Context, got derivedplanner.AdmissionOutcome) error {
						outcome = got
						return nil
					},
				}}, nil
			},
		})
		svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}
		if err := svc.ReconcileOnce(context.Background(), now); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		if len(plane.createdRuns) != 0 || len(plane.enqueuedItems) != 0 || !outcome.SkippedByOpenGuard {
			t.Fatalf("expected open-run skip; runs=%d items=%d outcome=%+v", len(plane.createdRuns), len(plane.enqueuedItems), outcome)
		}
	})

	t.Run("fails closed when open-run page cap exceeded", func(t *testing.T) {
		t.Parallel()
		pageNum := 0
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(workflow.RunStatus, int, string) (workflow.RunPage, error) {
				pageNum++
				return workflow.RunPage{NextCursor: "cursor-" + string(rune('a'+pageNum))}, nil
			},
		}
		plannerCalled := false
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(context.Context, derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				plannerCalled = true
				return nil, nil
			},
		})
		svc := derivedplanner.Service{
			ClaimPlane: plane,
			Registry:   reg,
			Config:     derivedplanner.Config{MaxOpenRunPages: 3},
		}
		err := svc.ReconcileOnce(context.Background(), now)
		if !errors.Is(err, derivedplanner.ErrOpenRunPageCapExceeded) {
			t.Fatalf("ReconcileOnce() error = %v, want ErrOpenRunPageCapExceeded", err)
		}
		if plannerCalled {
			t.Fatal("family planner ran despite open-run page cap overflow")
		}
	})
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
