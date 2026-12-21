// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/security/alert"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeSecurityAlertPlanner struct {
	requests []alert.PlanRequest
	run      workflow.Run
	items    []workflow.WorkItem
	errByID  map[string]error
}

func (f *fakeSecurityAlertPlanner) PlanSecurityAlertWork(
	_ context.Context,
	request alert.PlanRequest,
) (workflow.Run, []workflow.WorkItem, error) {
	f.requests = append(f.requests, request)
	if err := f.errByID[request.Instance.InstanceID]; err != nil {
		return workflow.Run{}, nil, err
	}
	return f.run, append([]workflow.WorkItem(nil), f.items...), nil
}

func TestServiceRunActiveModeSchedulesSecurityAlertWork(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 18, 15, 30, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:              "security_alert:security-alert-primary:schedule:continuous-20260618T150000Z",
		TriggerKind:        workflow.TriggerKindSchedule,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "{}",
		RequestedCollector: string(scope.CollectorSecurityAlert),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	item := workflow.WorkItem{
		WorkItemID:          "security-alert-item-1",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorSecurityAlert,
		CollectorInstanceID: "security-alert-primary",
		SourceSystem:        string(scope.CollectorSecurityAlert),
		ScopeID:             "security-alert:github:eshu-hq/eshu",
		AcceptanceUnitID:    "security-alert:github:eshu-hq/eshu",
		SourceRunID:         "security_alert:generation-1",
		GenerationID:        "security_alert:generation-1",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	planner := &fakeSecurityAlertPlanner{run: run, items: []workflow.WorkItem{item}}
	instance := testServiceSecurityAlertInstance(now)
	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}
	service := Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        time.Hour,
			ReapInterval:             time.Hour,
			ClaimLeaseTTL:            time.Minute,
			HeartbeatInterval:        20 * time.Second,
			ExpiredClaimLimit:        10,
			ExpiredClaimRequeueDelay: 5 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{{
				InstanceID:    instance.InstanceID,
				CollectorKind: instance.CollectorKind,
				Mode:          instance.Mode,
				Enabled:       instance.Enabled,
				ClaimsEnabled: instance.ClaimsEnabled,
				Configuration: instance.Configuration,
			}},
		},
		Store:                store,
		SecurityAlertPlanner: planner,
		Clock:                func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got, want := len(planner.requests), 1; got != want {
		t.Fatalf("planner requests = %d, want %d", got, want)
	}
	if got, want := planner.requests[0].PlanKey, "continuous-20260618T150000Z"; got != want {
		t.Fatalf("planner PlanKey = %q, want %q", got, want)
	}
	if got, want := len(store.createdRuns), 1; got != want {
		t.Fatalf("created runs = %d, want %d", got, want)
	}
	if got, want := len(store.enqueuedItems), 1; got != want {
		t.Fatalf("enqueued items = %d, want %d", got, want)
	}
}

func testServiceSecurityAlertInstance(observedAt time.Time) workflow.CollectorInstance {
	return workflow.CollectorInstance{
		InstanceID:     "security-alert-primary",
		CollectorKind:  scope.CollectorSecurityAlert,
		Mode:           workflow.CollectorModeContinuous,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  testServiceSecurityAlertConfiguration(),
		LastObservedAt: observedAt,
		CreatedAt:      observedAt,
		UpdatedAt:      observedAt,
	}
}

func testServiceSecurityAlertConfiguration() string {
	return `{
		"targets": [{
			"provider": "github_dependabot",
			"scope_id": "security-alert:github:eshu-hq/eshu",
			"repository": "eshu-hq/eshu",
			"token_env": "GITHUB_TOKEN",
			"allowed_repositories": ["eshu-hq/eshu"],
			"repository_alert_limit": 25,
			"max_pages": 2
		}]
	}`
}

func TestServiceSecurityAlertSchedulesUnionOfAllEnabledPlannedScopes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 18, 15, 30, 0, 0, time.UTC)
	instA := testServiceSecurityAlertInstance(now)
	instA.InstanceID = "security-alert-a"
	instB := testServiceSecurityAlertInstance(now)
	instB.InstanceID = "security-alert-b"
	instB.Configuration = `{
		"targets": [{
			"provider": "github_dependabot",
			"scope_id": "security-alert:github:eshu-hq/other",
			"repository": "eshu-hq/other",
			"token_env": "GITHUB_TOKEN",
			"allowed_repositories": ["eshu-hq/other"]
		}]
	}`
	planner := &fakeSecurityAlertPlanner{}
	service := Service{
		Config:               Config{DeploymentMode: deploymentModeActive, ClaimsEnabled: true},
		SecurityAlertPlanner: planner,
		Clock:                func() time.Time { return now },
	}
	if err := service.scheduleSecurityAlertWork(context.Background(), now, []workflow.CollectorInstance{instA, instB}); err != nil {
		t.Fatalf("scheduleSecurityAlertWork() error = %v", err)
	}
	if len(planner.requests) != 2 {
		t.Fatalf("planner requests = %d, want 2", len(planner.requests))
	}
	wantAll := []string{"security-alert:github:eshu-hq/eshu", "security-alert:github:eshu-hq/other"}
	for i, req := range planner.requests {
		if len(req.AllPlannedScopeIDs) != 2 || req.AllPlannedScopeIDs[0] != wantAll[0] || req.AllPlannedScopeIDs[1] != wantAll[1] {
			t.Fatalf("request[%d].AllPlannedScopeIDs = %v, want %v", i, req.AllPlannedScopeIDs, wantAll)
		}
		if req.SkipRetirements {
			t.Fatalf("request[%d].SkipRetirements = true, want false when all sibling configs are valid", i)
		}
	}

	// Sibling isolation: an invalid sibling config must skip retirements
	// (incomplete cross-instance union) and log a WARN with the failing
	// instance ID, while still scheduling collections for healthy siblings in
	// any instance ordering.
	broken := instB
	broken.Configuration = `{"targets":[]}`
	for _, tc := range []struct {
		name      string
		instances []workflow.CollectorInstance
	}{
		{"healthy then broken", []workflow.CollectorInstance{instA, broken}},
		{"broken then healthy", []workflow.CollectorInstance{broken, instA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			brokenErr := errors.New("targets must not be empty")
			run := workflow.Run{
				RunID:              "security_alert:security-alert-a:schedule:test",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionPending,
				RequestedScopeSet:  "{}",
				RequestedCollector: string(scope.CollectorSecurityAlert),
				CreatedAt:          now,
				UpdatedAt:          now,
			}
			item := workflow.WorkItem{
				WorkItemID:          "item-a",
				RunID:               run.RunID,
				CollectorKind:       scope.CollectorSecurityAlert,
				CollectorInstanceID: instA.InstanceID,
				SourceSystem:        string(scope.CollectorSecurityAlert),
				ScopeID:             "security-alert:github:eshu-hq/eshu",
				AcceptanceUnitID:    "security-alert:github:eshu-hq/eshu",
				SourceRunID:         "gen-a",
				GenerationID:        "gen-a",
				Status:              workflow.WorkItemStatusPending,
				CreatedAt:           now,
				UpdatedAt:           now,
			}
			store := &fakeStore{}
			plannerBroken := &fakeSecurityAlertPlanner{
				run:     run,
				items:   []workflow.WorkItem{item},
				errByID: map[string]error{broken.InstanceID: brokenErr},
			}
			svc := Service{
				Config:               Config{DeploymentMode: deploymentModeActive, ClaimsEnabled: true},
				Store:                store,
				SecurityAlertPlanner: plannerBroken,
				Logger:               slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
				Clock:                func() time.Time { return now },
			}
			err := svc.scheduleSecurityAlertWork(context.Background(), now, tc.instances)
			if !errors.Is(err, brokenErr) {
				t.Fatalf("scheduleSecurityAlertWork() error = %v, want %v wrapped", err, brokenErr)
			}
			if len(plannerBroken.requests) != 2 {
				t.Fatalf("planner requests = %d, want 2 (healthy sibling must still plan)", len(plannerBroken.requests))
			}
			for i, req := range plannerBroken.requests {
				if !req.SkipRetirements {
					t.Fatalf("request[%d] (%s) SkipRetirements = false, want true on incomplete union", i, req.Instance.InstanceID)
				}
			}
			if len(store.enqueuedItems) != 1 || store.enqueuedItems[0].CollectorInstanceID != instA.InstanceID {
				t.Fatalf("enqueued items = %+v, want 1 healthy collection for %s", store.enqueuedItems, instA.InstanceID)
			}
			if !strings.Contains(logBuf.String(), broken.InstanceID) || !strings.Contains(logBuf.String(), "level=WARN") {
				t.Fatalf("warn log = %q, want WARN naming failing sibling %q", logBuf.String(), broken.InstanceID)
			}
		})
	}
}
