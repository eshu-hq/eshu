// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestWorkPlannerSchedulesTerraformStateSeedWorkItems(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 10, 11, 0, 0, 0, time.UTC)
	instance := testTerraformStateCollectorInstance(observedAt)
	planner := WorkPlanner{}

	run, items, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "bootstrap",
	})
	if err != nil {
		t.Fatalf("PlanTerraformStateWork() error = %v, want nil", err)
	}
	if got, want := run.RunID, "terraform_state:collector-tfstate-primary:bootstrap:bootstrap"; got != want {
		t.Fatalf("RunID = %q, want %q", got, want)
	}
	if got, want := run.TriggerKind, workflow.TriggerKindBootstrap; got != want {
		t.Fatalf("TriggerKind = %q, want %q", got, want)
	}
	if got, want := run.RequestedCollector, string(scope.CollectorTerraformState); got != want {
		t.Fatalf("RequestedCollector = %q, want %q", got, want)
	}
	if got, want := len(items), 1; got != want {
		t.Fatalf("len(items) = %d, want %d", got, want)
	}

	item := items[0]
	expectedScope, err := scope.NewTerraformStateSnapshotScope(
		"platform-infra",
		string(coretfstate.BackendS3),
		"s3://tfstate-prod/services/api/terraform.tfstate",
		map[string]string{"repo_id": "platform-infra"},
	)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope() error = %v, want nil", err)
	}
	expectedCandidateID, err := coretfstate.CandidatePlanningID(coretfstate.DiscoveryCandidate{
		State: coretfstate.StateKey{
			BackendKind: coretfstate.BackendS3,
			Locator:     "s3://tfstate-prod/services/api/terraform.tfstate",
			VersionID:   "version-123",
		},
		Source: coretfstate.DiscoveryCandidateSourceSeed,
		RepoID: "platform-infra",
		Region: "us-east-1",
	})
	if err != nil {
		t.Fatalf("CandidatePlanningID() error = %v, want nil", err)
	}
	if got, want := item.CollectorKind, scope.CollectorTerraformState; got != want {
		t.Fatalf("CollectorKind = %q, want %q", got, want)
	}
	if got, want := item.CollectorInstanceID, instance.InstanceID; got != want {
		t.Fatalf("CollectorInstanceID = %q, want %q", got, want)
	}
	if got, want := item.SourceSystem, string(scope.CollectorTerraformState); got != want {
		t.Fatalf("SourceSystem = %q, want %q", got, want)
	}
	if got, want := item.ScopeID, expectedScope.ScopeID; got != want {
		t.Fatalf("ScopeID = %q, want %q", got, want)
	}
	if got, want := item.GenerationID, expectedCandidateID; got != want {
		t.Fatalf("GenerationID = %q, want candidate planning ID %q", got, want)
	}
	if got, want := item.SourceRunID, expectedCandidateID; got != want {
		t.Fatalf("SourceRunID = %q, want candidate planning ID %q", got, want)
	}
	if strings.Contains(item.WorkItemID, "tfstate-prod") || strings.Contains(item.WorkItemID, "services/api") {
		t.Fatalf("WorkItemID = %q, must not expose raw S3 locator", item.WorkItemID)
	}
	if err := item.Validate(); err != nil {
		t.Fatalf("planned WorkItem Validate() error = %v, want nil", err)
	}
}

// TestTerraformStatePlannedWorkItemIsRuntimeCompatible proves the
// planned work item's identity is exactly the identity the claimed
// collector runtime resolves back to a discovery candidate: the
// resolver rebuilds the seed candidate, its CandidatePlanningID equals
// the item's generation and source-run ids, and the state generation the
// collector will open for that candidate carries the lineage/serial
// freshness hint. The claiming runtime itself now lives in the satellite
// collector (#13256); this test pins the host side of that seam.
func TestTerraformStatePlannedWorkItemIsRuntimeCompatible(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 10, 11, 5, 0, 0, time.UTC)
	instance := testTerraformStateCollectorInstance(observedAt)
	planner := WorkPlanner{}
	_, items, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "bootstrap",
	})
	if err != nil {
		t.Fatalf("PlanTerraformStateWork() error = %v, want nil", err)
	}
	item := items[0]

	resolver := coretfstate.DiscoveryResolver{
		Config: coretfstate.DiscoveryConfig{
			Seeds: []coretfstate.DiscoverySeed{{
				Kind:      coretfstate.BackendS3,
				Bucket:    "tfstate-prod",
				Key:       "services/api/terraform.tfstate",
				Region:    "us-east-1",
				RepoID:    "platform-infra",
				VersionID: "version-123",
			}},
		},
	}
	candidates, err := resolver.Resolve(context.Background())
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	planningID, err := coretfstate.CandidatePlanningID(candidates[0])
	if err != nil {
		t.Fatalf("CandidatePlanningID() error = %v, want nil", err)
	}
	if planningID != item.GenerationID || planningID != item.SourceRunID {
		t.Fatalf("CandidatePlanningID = %q, want item generation/source-run %q/%q", planningID, item.GenerationID, item.SourceRunID)
	}

	generation, err := scope.NewTerraformStateSnapshotGeneration(item.ScopeID, 17, "lineage-123", observedAt)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration() error = %v, want nil", err)
	}
	if got, want := generation.FreshnessHint, "lineage=lineage-123 serial=17"; got != want {
		t.Fatalf("FreshnessHint = %q, want %q", got, want)
	}
}

func TestTerraformStatePlannerUsesPlanKeyForRecurringWorkIdentity(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 10, 11, 10, 0, 0, time.UTC)
	instance := testTerraformStateCollectorInstance(observedAt)
	instance.Bootstrap = false
	planner := WorkPlanner{}

	firstRun, firstItems, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "schedule-20260510T1100Z",
	})
	if err != nil {
		t.Fatalf("PlanTerraformStateWork() first error = %v, want nil", err)
	}
	secondRun, secondItems, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt.Add(time.Hour),
		PlanKey:    "schedule-20260510T1200Z",
	})
	if err != nil {
		t.Fatalf("PlanTerraformStateWork() second error = %v, want nil", err)
	}

	if firstRun.RunID == secondRun.RunID {
		t.Fatalf("RunID = %q for both plan keys, want distinct recurring runs", firstRun.RunID)
	}
	if firstItems[0].WorkItemID == secondItems[0].WorkItemID {
		t.Fatalf("WorkItemID = %q for both plan keys, want distinct recurring work", firstItems[0].WorkItemID)
	}
	if got, want := firstRun.TriggerKind, workflow.TriggerKindSchedule; got != want {
		t.Fatalf("TriggerKind = %q, want %q", got, want)
	}
}

func TestTerraformStatePlannerRejectsInvalidDurableConfig(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 10, 11, 15, 0, 0, time.UTC)
	instance := testTerraformStateCollectorInstance(observedAt)
	instance.Configuration = `{"discovery":{"graph":true}}`
	planner := WorkPlanner{}

	_, _, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "bootstrap",
	})
	if err == nil {
		t.Fatal("PlanTerraformStateWork() error = nil, want invalid Terraform-state config error")
	}
}

func TestTerraformStatePlannerRequestedScopeSetNamesHashedCandidates(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 10, 11, 20, 0, 0, time.UTC)
	instance := testTerraformStateCollectorInstance(observedAt)
	planner := WorkPlanner{}

	run, items, err := planner.PlanTerraformStateWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "bootstrap",
	})
	if err != nil {
		t.Fatalf("PlanTerraformStateWork() error = %v, want nil", err)
	}

	if !strings.Contains(run.RequestedScopeSet, items[0].ScopeID) {
		t.Fatalf("RequestedScopeSet = %q, want planned scope ID", run.RequestedScopeSet)
	}
	if !strings.Contains(run.RequestedScopeSet, items[0].GenerationID) {
		t.Fatalf("RequestedScopeSet = %q, want candidate planning ID", run.RequestedScopeSet)
	}
	for _, raw := range []string{"tfstate-prod", "services/api/terraform.tfstate", "version-123"} {
		if strings.Contains(run.RequestedScopeSet, raw) {
			t.Fatalf("RequestedScopeSet = %q, must not expose raw candidate identity %q", run.RequestedScopeSet, raw)
		}
	}
}

func testTerraformStateCollectorInstance(observedAt time.Time) workflow.CollectorInstance {
	return workflow.CollectorInstance{
		InstanceID:    "collector-tfstate-primary",
		CollectorKind: scope.CollectorTerraformState,
		Mode:          workflow.CollectorModeContinuous,
		Enabled:       true,
		Bootstrap:     true,
		ClaimsEnabled: true,
		Configuration: `{
			"discovery": {
				"seeds": [{
					"kind": "s3",
					"bucket": "tfstate-prod",
					"key": "services/api/terraform.tfstate",
					"region": "us-east-1",
					"repo_id": "platform-infra",
					"version_id": "version-123"
				}]
			},
			"aws": {"role_arn": "arn:aws:iam::123456789012:role/eshu-tfstate-reader"}
		}`,
		LastObservedAt: observedAt,
		CreatedAt:      observedAt,
		UpdatedAt:      observedAt,
	}
}
