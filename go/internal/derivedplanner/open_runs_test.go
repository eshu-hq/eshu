// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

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

	t.Run("replays CreateRun and EnqueueWorkItems when matching own RunID is already open", func(t *testing.T) {
		t.Parallel()
		var observedLimit int
		plane := &fakeClaimPlane{
			enqueueInsert: -1,
			instances:     []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, limit int, _ string) (workflow.RunPage, error) {
				observedLimit = limit
				if status != workflow.RunStatusCollectionPending {
					return workflow.RunPage{}, nil
				}
				return workflow.RunPage{
					Runs: []workflow.Run{{
						RunID:              "same-run-id",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-retry"}]}`,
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
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-retry"}]}`,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "same-run-id", "scope-retry"),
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
		if observedLimit != 1000 {
			t.Fatalf("ListRuns default limit = %d, want 1000", observedLimit)
		}
		if len(plane.createdRuns) != 1 || len(plane.enqueuedItems) != 1 || outcome.SkippedByOpenGuard || outcome.InsertedWorkItems != 1 {
			t.Fatalf("matching own RunID must replay idempotently; runs=%d items=%d outcome=%+v",
				len(plane.createdRuns), len(plane.enqueuedItems), outcome)
		}
	})

	t.Run("drops scope covered by eshu-workflow array scope-set from a different run", func(t *testing.T) {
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
						RunID:              "other-satellite-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionActive,
						RequestedCollector: "vuln-1",
						RequestedScopeSet:  `["scope-covered-by-array"]`,
					}},
				}, nil
			},
		}
		var outcome derivedplanner.AdmissionOutcome
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, in derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				if !in.OpenRuns.HasCollectionOpenScope(scope.CollectorVulnerabilityIntelligence, "vuln-1", "scope-covered-by-array") {
					t.Error("OpenRuns missing array-format collection-open scope")
				}
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              "derived-run-2",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "derived-run-2", "scope-covered-by-array"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "derived-run-2", "scope-uncovered"),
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
		if len(plane.enqueuedItems) != 1 || len(plane.enqueuedItems[0]) != 1 || plane.enqueuedItems[0][0].ScopeID != "scope-uncovered" {
			t.Fatalf("enqueued items = %+v, want only scope-uncovered", plane.enqueuedItems)
		}
		if _, ok := outcome.AdmittedScopes["scope-covered-by-array"]; ok {
			t.Fatal("AdmittedScopes must not include scope covered by satellite array run")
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
