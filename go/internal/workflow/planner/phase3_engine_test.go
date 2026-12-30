// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

func TestOpenRunIndexAndFilterSupportTerraformCandidatesAndComponentActivations(t *testing.T) {
	t.Parallel()

	tfScopeA := "state_snapshot:s3:aaa"
	tfScopeB := "state_snapshot:s3:bbb"
	hostScope := "terraform_state:tier2-1"
	synthScope := "component:" + facts.StableID("ComponentExtensionWorkflow", map[string]any{
		"component_id":      "dev.eshu.collector.loki",
		"component_version": "0.1.2",
		"manifest_digest":   "sha256:abc",
		"config_handle":     "cfg-loki",
		"plan_key":          "",
	})

	idx := NewOpenRunIndex([]workflow.Run{
		{
			RunID:              "tf-run-1",
			Status:             workflow.RunStatusCollectionPending,
			RequestedCollector: string(scope.CollectorTerraformState),
			RequestedScopeSet:  `{"collector_instance_id":"tf-1","candidates":[{"scope_id":"` + tfScopeA + `","candidate_id":"c1"},{"scope_id":"` + tfScopeB + `","candidate_id":"c2"}]}`,
		},
		{
			RunID:              "ext-host-run-1",
			Status:             workflow.RunStatusCollectionActive,
			RequestedCollector: string(scope.CollectorTerraformState),
			RequestedScopeSet:  `{"collector_instance_id":"ext-1","component_id":"dev.eshu.collector.terraform-state","host":{"source_system":"terraform_state","scope":{"kind":"terraform_state","id":"` + hostScope + `"}}}`,
		},
		{
			RunID:              "ext-synth-run-1",
			Status:             workflow.RunStatusCollectionPending,
			RequestedCollector: string(scope.CollectorLoki),
			RequestedScopeSet:  `{"collector_instance_id":"loki-1","component_id":"dev.eshu.collector.loki","component_version":"0.1.2","manifest_digest":"sha256:abc","config_handle":"cfg-loki"}`,
		},
	})

	if !idx.HasOpenScope(scope.CollectorTerraformState, "tf-1", tfScopeA) ||
		!idx.HasOpenScope(scope.CollectorTerraformState, "tf-1", tfScopeB) {
		t.Fatalf("expected terraform_state candidates indexed in OpenRunIndex")
	}
	if !idx.HasOpenScope(scope.CollectorTerraformState, "ext-1", hostScope) {
		t.Fatalf("expected component activation host scope indexed in OpenRunIndex")
	}
	if !idx.HasOpenScope(scope.CollectorLoki, "loki-1", synthScope) {
		t.Fatalf("expected synthetic component activation scope %q indexed in OpenRunIndex", synthScope)
	}

	raw := `{"collector_instance_id":"tf-1","candidates":[{"scope_id":"` + tfScopeA + `","candidate_id":"c1"},{"scope_id":"` + tfScopeB + `","candidate_id":"c2"}]}`
	filtered, err := filterRequestedScopeSet(raw, map[string]struct{}{tfScopeB: {}})
	if err != nil {
		t.Fatalf("filterRequestedScopeSet(candidates) error = %v", err)
	}
	if strings.Contains(filtered, tfScopeA) || !strings.Contains(filtered, tfScopeB) {
		t.Fatalf("filtered candidates = %s, want only %s", filtered, tfScopeB)
	}
	if _, err := filterRequestedScopeSet(raw, map[string]struct{}{}); err == nil {
		t.Fatal("expected error when all candidates dropped")
	}
}

type fakeActivationPlanner struct {
	plan func(context.Context, PlanInput) ([]PlannedRun, error)
}

func (f fakeActivationPlanner) Plan(ctx context.Context, input PlanInput) ([]PlannedRun, error) {
	return f.plan(ctx, input)
}

type phase3FakeClaimPlane struct {
	instances       []workflow.CollectorInstance
	createdRuns     []workflow.Run
	enqueuedBatches [][]workflow.WorkItem
}

func (f *phase3FakeClaimPlane) ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error) {
	return append([]workflow.CollectorInstance(nil), f.instances...), nil
}

func (f *phase3FakeClaimPlane) ListRuns(context.Context, workflow.RunStatus, int, string) (claimplane.RunPage, error) {
	return claimplane.RunPage{}, nil
}

func (f *phase3FakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	f.createdRuns = append(f.createdRuns, run)
	return nil
}

func (f *phase3FakeClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	f.enqueuedBatches = append(f.enqueuedBatches, items)
	return len(items), nil
}

func TestServiceRunsComponentActivationPlannerAcrossUnregisteredKinds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	lokiInst := workflow.CollectorInstance{
		InstanceID:    "loki-ext-1",
		CollectorKind: scope.CollectorLoki,
		Mode:          workflow.CollectorModeContinuous,
		Enabled:       true,
		ClaimsEnabled: true,
		Configuration: `{"schema_version":"eshu.component.instance.v1"}`,
	}
	plane := &phase3FakeClaimPlane{instances: []workflow.CollectorInstance{lokiInst}}
	registry, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	svc := Service{
		ClaimPlane: plane,
		Registry:   registry,
		ComponentActivationPlanner: fakeActivationPlanner{
			plan: func(_ context.Context, input PlanInput) ([]PlannedRun, error) {
				if input.Instance.InstanceID != lokiInst.InstanceID {
					return nil, nil
				}
				return []PlannedRun{{
					Run: workflow.Run{
						RunID:              "loki:loki-ext-1:schedule:test",
						TriggerKind:        workflow.TriggerKindSchedule,
						Status:             workflow.RunStatusCollectionPending,
						RequestedScopeSet:  `{"collector_instance_id":"loki-ext-1","scope_id":"loki:ext-1"}`,
						RequestedCollector: string(scope.CollectorLoki),
						CreatedAt:          now,
						UpdatedAt:          now,
					},
					Items: []workflow.WorkItem{{
						WorkItemID:          "wi-loki-1",
						RunID:               "loki:loki-ext-1:schedule:test",
						CollectorKind:       scope.CollectorLoki,
						CollectorInstanceID: lokiInst.InstanceID,
						SourceSystem:        "loki",
						ScopeID:             "loki:ext-1",
						AcceptanceUnitID:    "loki:ext-1",
						SourceRunID:         "gen-1",
						GenerationID:        "gen-1",
						FairnessKey:         "loki:loki-ext-1",
						Status:              workflow.WorkItemStatusPending,
						CreatedAt:           now,
						UpdatedAt:           now,
					}},
				}}, nil
			},
		},
	}
	if err := svc.ReconcileOnce(t.Context(), now); err != nil {
		t.Fatalf("ReconcileOnce() error = %v", err)
	}
	if len(plane.createdRuns) != 1 || len(plane.enqueuedBatches) != 1 {
		t.Fatalf("runs=%d batches=%d, want 1 and 1", len(plane.createdRuns), len(plane.enqueuedBatches))
	}
}

func TestResolveScanIntervalAndScheduledPlanKey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	if got, err := ResolveScanInterval(`{}`, 30*time.Second); err != nil || got != 30*time.Second {
		t.Fatalf("ResolveScanInterval(unset) = (%s, %v), want (30s, nil)", got, err)
	}
	if got, err := ResolveScanInterval(`{"scan_interval":"5m"}`, 30*time.Second); err != nil || got != 5*time.Minute {
		t.Fatalf("ResolveScanInterval(5m) = (%s, %v), want (5m, nil)", got, err)
	}
	for _, bad := range []string{`{"scan_interval":"0s"}`, `{"scan_interval":"10s"}`, `{"scan_interval":"45s"}`, `{"scan_interval":null}`} {
		if _, err := ResolveScanInterval(bad, 30*time.Second); err == nil {
			t.Fatalf("ResolveScanInterval(%s) succeeded, want error", bad)
		}
	}
	if got := ScheduledPlanKey(workflow.CollectorInstance{InstanceID: "i1", Bootstrap: true}, now, time.Minute, 30*time.Second); got != "bootstrap" {
		t.Fatalf("bootstrap plan key = %q, want bootstrap", got)
	}
	if got := ScheduledPlanKey(workflow.CollectorInstance{InstanceID: "i1", Mode: workflow.CollectorModeScheduled}, now, time.Minute, 30*time.Second); !strings.HasPrefix(got, "scheduled-") {
		t.Fatalf("scheduled plan key = %q, want scheduled- prefix", got)
	}
}

// A non-positive reconcile interval falls back to the shared schedule
// default (30s) instead of dividing by zero or accepting every value:
// unset resolves to the default, a multiple of it is accepted, and a
// non-multiple is still rejected against the default.
func TestResolveScanIntervalDefaultsReconcileInterval(t *testing.T) {
	t.Parallel()

	if got, err := ResolveScanInterval(`{}`, 0); err != nil || got != 30*time.Second {
		t.Fatalf("ResolveScanInterval(unset, 0) = (%s, %v), want (30s, nil)", got, err)
	}
	if got, err := ResolveScanInterval(`{"scan_interval":"1m"}`, -1); err != nil || got != time.Minute {
		t.Fatalf("ResolveScanInterval(1m, -1) = (%s, %v), want (1m, nil)", got, err)
	}
	if _, err := ResolveScanInterval(`{"scan_interval":"45s"}`, 0); err == nil {
		t.Fatal("ResolveScanInterval(45s, 0) succeeded, want non-multiple-of-default error")
	}
	if _, err := ResolveScanInterval(`{"scan_interval":"10s"}`, 0); err == nil {
		t.Fatal("ResolveScanInterval(10s, 0) succeeded, want shorter-than-default error")
	}
}
