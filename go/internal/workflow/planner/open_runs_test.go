// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

func TestServiceOpenRunGuardAndFailClosedPageCap(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	t.Run("drops covered scope, narrows object RequestedScopeSet, and admits uncovered scope", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
				if status != workflow.RunStatusCollectionActive {
					return claimplane.RunPage{}, nil
				}
				return claimplane.RunPage{
					Runs: []workflow.Run{{
						RunID:              "existing-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionActive,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-covered"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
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
		if len(plane.createdRuns) != 1 {
			t.Fatalf("createdRuns = %d, want 1", len(plane.createdRuns))
		}
		var createdDoc struct {
			CollectorInstanceID string `json:"collector_instance_id"`
			Targets             []struct {
				ScopeID string `json:"scope_id"`
			} `json:"targets"`
		}
		if err := json.Unmarshal([]byte(plane.createdRuns[0].RequestedScopeSet), &createdDoc); err != nil {
			t.Fatalf("unmarshal CreateRun RequestedScopeSet: %v", err)
		}
		if createdDoc.CollectorInstanceID != "vuln-1" || len(createdDoc.Targets) != 1 || createdDoc.Targets[0].ScopeID != "scope-fresh" {
			t.Fatalf("CreateRun RequestedScopeSet = %s, want only surviving scope-fresh", plane.createdRuns[0].RequestedScopeSet)
		}
		if len(plane.enqueuedItems) != 1 || len(plane.enqueuedItems[0]) != 1 || plane.enqueuedItems[0][0].ScopeID != "scope-fresh" {
			t.Fatalf("enqueued items = %+v, want only scope-fresh", plane.enqueuedItems)
		}
		if outcome.ScopeCommitted("scope-covered") {
			t.Fatal("AdmittedScopes must not commit covered scope")
		}
		if _, ok := outcome.AdmittedScopes["scope-covered"]; ok {
			t.Fatal("AdmittedScopes must not include covered scope")
		}
		if !outcome.ScopeCommitted("scope-fresh") || outcome.AdmittedScopes["scope-fresh"] != derivedplanner.ScopeAdmissionInserted {
			t.Fatalf("AdmittedScopes[scope-fresh] = %q, want inserted", outcome.AdmittedScopes["scope-fresh"])
		}
	})

	t.Run("replays CreateRun and EnqueueWorkItems when matching own RunID is already open", func(t *testing.T) {
		t.Parallel()
		var observedLimit int
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, limit int, _ string) (claimplane.RunPage, error) {
				observedLimit = limit
				if status != workflow.RunStatusCollectionPending {
					return claimplane.RunPage{}, nil
				}
				return claimplane.RunPage{
					Runs: []workflow.Run{{
						RunID:              "same-run-id",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-retry"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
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
						CreatedAt:          now,
						UpdatedAt:          now,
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

	t.Run("drops scope covered by eshu-workflow array scope-set and narrows array RequestedScopeSet", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
				if status != workflow.RunStatusCollectionActive {
					return claimplane.RunPage{}, nil
				}
				return claimplane.RunPage{
					Runs: []workflow.Run{{
						RunID:              "other-satellite-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionActive,
						RequestedCollector: "vuln-1",
						RequestedScopeSet:  `["scope-covered-by-array"]`,
						CreatedAt:          now,
						UpdatedAt:          now,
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
						RequestedScopeSet:  `["scope-covered-by-array","scope-uncovered"]`,
						CreatedAt:          now,
						UpdatedAt:          now,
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
		if len(plane.createdRuns) != 1 || plane.createdRuns[0].RequestedScopeSet != `["scope-uncovered"]` {
			t.Fatalf("CreateRun RequestedScopeSet = %q, want %q", plane.createdRuns[0].RequestedScopeSet, `["scope-uncovered"]`)
		}
		if len(plane.enqueuedItems) != 1 || len(plane.enqueuedItems[0]) != 1 || plane.enqueuedItems[0][0].ScopeID != "scope-uncovered" {
			t.Fatalf("enqueued items = %+v, want only scope-uncovered", plane.enqueuedItems)
		}
		if _, ok := outcome.AdmittedScopes["scope-covered-by-array"]; ok {
			t.Fatal("AdmittedScopes must not include scope covered by satellite array run")
		}
	})

	t.Run("fails closed before CreateRun when dropped scope set cannot be filtered safely", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			scopeSet string
		}{
			{name: "malformed json", scopeSet: `{not-json`},
			{name: "unrecognized object fields", scopeSet: `{"collector_instance_id":"vuln-1","other":1}`},
			{name: "unsupported primitive json", scopeSet: `"scope-uncovered"`},
			{name: "malformed array", scopeSet: `[1,2]`},
			{name: "array missing surviving scope", scopeSet: `["scope-covered"]`},
			{name: "object targets missing surviving scope", scopeSet: `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-covered"}]}`},
			{name: "object malformed targets", scopeSet: `{"targets":"bad"}`},
			{name: "object malformed target element", scopeSet: `{"targets":["bad"]}`},
			{name: "object malformed scope_ids", scopeSet: `{"scope_ids":"bad"}`},
			{name: "object malformed scope_id", scopeSet: `{"scope_id":123}`},
			{name: "object scope_id dropped leaves nothing", scopeSet: `{"scope_id":"scope-covered"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				plane := &fakeClaimPlane{
					instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
					listRunsFn: func(status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
						if status != workflow.RunStatusCollectionActive {
							return claimplane.RunPage{}, nil
						}
						return claimplane.RunPage{
							Runs: []workflow.Run{{
								RunID:              "other-run",
								TriggerKind:        workflow.TriggerKindSchedule,
								Status:             workflow.RunStatusCollectionActive,
								RequestedCollector: "vuln-1",
								RequestedScopeSet:  `["scope-covered"]`,
								CreatedAt:          now,
								UpdatedAt:          now,
							}},
						}, nil
					},
				}
				admittedCalled := false
				reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
					kind: scope.CollectorVulnerabilityIntelligence,
					planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
						return []derivedplanner.PlannedRun{{
							Run: workflow.Run{
								RunID:              "new-run",
								TriggerKind:        workflow.TriggerKindSchedule,
								Status:             workflow.RunStatusCollectionPending,
								RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
								RequestedScopeSet:  tc.scopeSet,
								CreatedAt:          now,
								UpdatedAt:          now,
							},
							Items: []workflow.WorkItem{
								makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "new-run", "scope-covered"),
								makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "new-run", "scope-uncovered"),
							},
							OnAdmitted: func(context.Context, derivedplanner.AdmissionOutcome) error {
								admittedCalled = true
								return nil
							},
						}}, nil
					},
				})
				svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}
				if err := svc.ReconcileOnce(context.Background(), now); err == nil {
					t.Fatalf("ReconcileOnce(%s) succeeded, want fail-closed error", tc.name)
				}
				if len(plane.createdRuns) != 0 || admittedCalled {
					t.Fatalf("CreateRun or OnAdmitted ran despite unfilterable scope set: created=%d admitted=%v", len(plane.createdRuns), admittedCalled)
				}
			})
		}
	})

	t.Run("narrows object scope_ids and scope_id formats when open guard drops items", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
				if status != workflow.RunStatusCollectionActive {
					return claimplane.RunPage{}, nil
				}
				return claimplane.RunPage{
					Runs: []workflow.Run{{
						RunID:              "other-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionActive,
						RequestedCollector: "vuln-1",
						RequestedScopeSet:  `["scope-covered"]`,
						CreatedAt:          now,
						UpdatedAt:          now,
					}},
				}, nil
			},
		}
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              "new-run",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","scope_ids":["scope-covered","scope-uncovered"],"scope_id":"scope-covered"}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "new-run", "scope-covered"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", "new-run", "scope-uncovered"),
					},
				}}, nil
			},
		})
		svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}
		if err := svc.ReconcileOnce(context.Background(), now); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		if len(plane.createdRuns) != 1 || strings.Contains(plane.createdRuns[0].RequestedScopeSet, "scope-covered") || !strings.Contains(plane.createdRuns[0].RequestedScopeSet, "scope-uncovered") {
			t.Fatalf("filtered RequestedScopeSet = %q, want only scope-uncovered", plane.createdRuns[0].RequestedScopeSet)
		}
	})

	t.Run("fails closed when open-run page cap exceeded", func(t *testing.T) {
		t.Parallel()
		pageNum := 0
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			listRunsFn: func(workflow.RunStatus, int, string) (claimplane.RunPage, error) {
				pageNum++
				return claimplane.RunPage{NextCursor: "cursor-" + string(rune('a'+pageNum))}, nil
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

func TestServicePerScopeCommitTrackingCrashReplayAndRivalConflict(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	t.Run("crash-after-enqueue replay commits tracked scopes with inserted=0 on same open RunID", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-boot", scope.CollectorVulnerabilityIntelligence)},
		}
		var outcomes []derivedplanner.AdmissionOutcome
		failCallback := true
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				runID := "vulnerability_intelligence:vuln-boot:bootstrap:derived:bootstrap"
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              runID,
						TriggerKind:        workflow.TriggerKindBootstrap,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-boot","targets":[{"scope_id":"scope-tracked-1"},{"scope_id":"scope-bulk-1"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-boot", runID, "scope-tracked-1"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-boot", runID, "scope-bulk-1"),
					},
					CommitTrackedScopes: map[string]struct{}{"scope-tracked-1": {}},
					OnAdmitted: func(_ context.Context, got derivedplanner.AdmissionOutcome) error {
						outcomes = append(outcomes, got)
						if failCallback {
							return errors.New("simulated crash before commit")
						}
						return nil
					},
				}}, nil
			},
		})
		svc := derivedplanner.Service{ClaimPlane: plane, Registry: reg}

		// Tick 1: Enqueue succeeds (inserted=2), then OnAdmitted fails (simulating crash before commit).
		if err := svc.ReconcileOnce(context.Background(), now); err == nil {
			t.Fatal("tick 1 succeeded, want simulated crash error")
		}
		if len(outcomes) != 1 || outcomes[0].InsertedWorkItems != 2 || outcomes[0].AdmittedScopes["scope-tracked-1"] != derivedplanner.ScopeAdmissionInserted {
			t.Fatalf("tick 1 outcome = %+v, want 2 inserted", outcomes)
		}

		// Tick 2: Replay sees the exact same open RunID in ListRuns; fakeClaimPlane returns inserted=0 (ON CONFLICT DO NOTHING).
		failCallback = false
		if err := svc.ReconcileOnce(context.Background(), now.Add(time.Minute)); err != nil {
			t.Fatalf("tick 2 replay error = %v", err)
		}
		if len(outcomes) != 2 {
			t.Fatalf("outcomes = %d, want 2", len(outcomes))
		}
		replay := outcomes[1]
		if replay.InsertedWorkItems != 0 {
			t.Fatalf("replay InsertedWorkItems = %d, want 0 (ON CONFLICT DO NOTHING)", replay.InsertedWorkItems)
		}
		if replay.AdmittedScopes["scope-tracked-1"] != derivedplanner.ScopeAdmissionAlreadyPresent || !replay.ScopeCommitted("scope-tracked-1") {
			t.Fatalf("replay tracked scope = %q (committed=%v), want already_present + committed",
				replay.AdmittedScopes["scope-tracked-1"], replay.ScopeCommitted("scope-tracked-1"))
		}
		if _, ok := replay.AlreadyPresentScopes["scope-tracked-1"]; !ok {
			t.Fatal("AlreadyPresentScopes missing scope-tracked-1")
		}
		if replay.AdmittedScopes["scope-bulk-1"] != derivedplanner.ScopeAdmissionAlreadyPresent || !replay.ScopeCommitted("scope-bulk-1") {
			t.Fatalf("replay bulk scope = %q, want already_present", replay.AdmittedScopes["scope-bulk-1"])
		}
	})

	t.Run("rival TOCTOU conflict on fresh RunID does not commit conflicted scope while sibling commits", func(t *testing.T) {
		t.Parallel()
		plane := &fakeClaimPlane{
			instances: []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
		}
		// Simulate a rival run that inserted scope-raced between ListRuns and EnqueueWorkItems.
		plane.seedOpenScope(scope.CollectorVulnerabilityIntelligence, "vuln-1", "scope-raced", "rival-run")

		var outcome derivedplanner.AdmissionOutcome
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				runID := "fresh-run"
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              runID,
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"scope-raced"},{"scope_id":"scope-won"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "scope-raced"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "scope-won"),
					},
					CommitTrackedScopes: map[string]struct{}{
						"scope-raced": {},
						"scope-won":   {},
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
		if outcome.InsertedWorkItems != 1 {
			t.Fatalf("InsertedWorkItems = %d, want 1", outcome.InsertedWorkItems)
		}
		if outcome.AdmittedScopes["scope-raced"] != derivedplanner.ScopeAdmissionConflictDropped || outcome.ScopeCommitted("scope-raced") {
			t.Fatalf("scope-raced = %q (committed=%v), want conflict_dropped + not committed",
				outcome.AdmittedScopes["scope-raced"], outcome.ScopeCommitted("scope-raced"))
		}
		if outcome.AdmittedScopes["scope-won"] != derivedplanner.ScopeAdmissionInserted || !outcome.ScopeCommitted("scope-won") {
			t.Fatalf("scope-won = %q (committed=%v), want inserted + committed",
				outcome.AdmittedScopes["scope-won"], outcome.ScopeCommitted("scope-won"))
		}
		if outcome.ScopeCommitted("") {
			t.Fatal("ScopeCommitted(\"\") = true, want false")
		}
	})

	t.Run("partial bulk batch marks bulk scopes ambiguous and refuses ScopeCommitted", func(t *testing.T) {
		t.Parallel()
		one := 1
		plane := &fakeClaimPlane{
			instances:             []workflow.CollectorInstance{makeTestInstance("vuln-1", scope.CollectorVulnerabilityIntelligence)},
			enqueueInsertOverride: &one,
		}
		var outcome derivedplanner.AdmissionOutcome
		reg, _ := derivedplanner.NewRegistry(stubFamilyPlanner{
			kind: scope.CollectorVulnerabilityIntelligence,
			planFn: func(_ context.Context, _ derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
				runID := "bulk-run"
				return []derivedplanner.PlannedRun{{
					Run: workflow.Run{
						RunID:              runID,
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedCollector: string(scope.CollectorVulnerabilityIntelligence),
						RequestedScopeSet:  `{"collector_instance_id":"vuln-1","targets":[{"scope_id":"bulk-1"},{"scope_id":"bulk-2"}]}`,
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "bulk-1"),
						makeTestItem(scope.CollectorVulnerabilityIntelligence, "vuln-1", runID, "bulk-2"),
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
		for _, id := range []string{"bulk-1", "bulk-2"} {
			if outcome.AdmittedScopes[id] != derivedplanner.ScopeAdmissionAmbiguous || outcome.ScopeCommitted(id) {
				t.Fatalf("bulk scope %s = %q (committed=%v), want ambiguous + not committed", id, outcome.AdmittedScopes[id], outcome.ScopeCommitted(id))
			}
		}
	})
}
