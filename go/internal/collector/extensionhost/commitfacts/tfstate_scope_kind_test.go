// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"net/http"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// TestTerraformStateHandlerBuildTargetUsesStateSnapshotKind proves the
// CommitHandler maps a derived tfstate claim to the state-snapshot scope
// kind. It is the handler half of the split of
// TestTerraformStateDerivedScopeUsesStateSnapshotKind: the Source derivation
// half lives in the parent package, and the claim under test is built
// through the same exported scope-kind mapping the Source request builder
// calls, so the handler sees the identical scope the in-tree path derives.
func TestTerraformStateHandlerBuildTargetUsesStateSnapshotKind(t *testing.T) {
	t.Parallel()

	manifest := commitTestManifest()
	manifest.Metadata.ID = "dev.eshu.collector.terraform-state"
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}

	now := time.Date(2026, time.December, 6, 15, 0, 0, 0, time.UTC)
	derivedItem := workflow.WorkItem{
		WorkItemID:          "wi-tfstate-1",
		RunID:               "run-tfstate-1",
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeID:             "state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d",
		AcceptanceUnitID:    "repo-app",
		SourceRunID:         "cand-1",
		GenerationID:        "cand-1",
		FairnessKey:         "terraform_state:terraform-state-primary",
		Status:              workflow.WorkItemStatusClaimed,
		AttemptCount:        1,
		CurrentClaimID:      "claim-tfstate-1",
		CurrentFencingToken: 1,
		CurrentOwnerID:      "worker-1",
		LeaseExpiresAt:      now.Add(time.Minute),
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeKind:           scope.ScopeKind("component"),
		ControlStore:        &commitHandlerStubStore{},
		Committer:           &commitHandlerStubCommitter{fenced: true},
		Clock:               commitTestObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCommitHandler() error = %v, want nil", err)
	}
	targetScope, _, err := handler.buildTarget(sdkcollector.Result{
		Claim: commitTfstateClaim(manifest, derivedItem, now),
		Generation: sdkcollector.Generation{
			ID:            "terraform_state:state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d:lin-1:serial:1",
			ObservedAt:    now,
			FreshnessHint: "lineage=lin-1 serial=1",
		},
	})
	if err != nil {
		t.Fatalf("CommitHandler.buildTarget() error = %v, want nil", err)
	}
	if got, want := targetScope.ScopeKind, scope.KindStateSnapshot; got != want {
		t.Fatalf("CommitHandler.buildTarget() ScopeKind = %q, want %q", got, want)
	}
}

func TestTerraformStateCommitHandlerServeHTTPScopeKind(t *testing.T) {
	t.Parallel()

	manifest := commitTestManifest()
	manifest.Metadata.ID = "dev.eshu.collector.terraform-state"
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}

	hits := &commitHandlerPlaneHits{}
	server := commitHandlerOKPlaneStub(t, hits)
	committer := &commitHandlerStubCommitter{fenced: true}
	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeKind:           scope.ScopeKind("component"),
		ControlStore:        claimplane.NewClaimPlaneClient(server.URL, server.Client()),
		Committer:           committer,
		Clock:               commitTestObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCommitHandler() error = %v", err)
	}

	now := commitTestObservedAt()
	baseItem := workflow.WorkItem{
		WorkItemID:          "wi-tfstate-http-1",
		RunID:               "run-tfstate-http-1",
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeID:             "state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d",
		AcceptanceUnitID:    "repo-app",
		SourceRunID:         "cand-1",
		GenerationID:        "cand-1",
		FairnessKey:         "terraform_state:terraform-state-primary",
		Status:              workflow.WorkItemStatusClaimed,
		AttemptCount:        1,
		CurrentClaimID:      "claim-tfstate-1",
		CurrentFencingToken: 1,
		CurrentOwnerID:      "worker-1",
		LeaseExpiresAt:      now.Add(time.Minute),
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	toMutation := func(item workflow.WorkItem) workflow.ClaimMutation {
		return workflow.ClaimMutation{
			WorkItemID:    item.WorkItemID,
			ClaimID:       item.CurrentClaimID,
			FencingToken:  item.CurrentFencingToken,
			OwnerID:       item.CurrentOwnerID,
			ObservedAt:    now,
			LeaseDuration: time.Minute,
			ScopeID:       item.ScopeID,
			SourceRunID:   item.SourceRunID,
			GenerationID:  item.GenerationID,
		}
	}

	derivedResult := commitHandlerResult(baseItem, commitCapFact(baseItem))
	derivedResult.Claim = commitTfstateClaim(manifest, baseItem, now)
	derivedResult.Generation = sdkcollector.Generation{
		ID:            baseItem.GenerationID,
		ObservedAt:    now,
		FreshnessHint: "lineage=lin-1 serial=1",
	}

	rec := commitHandlerPost(t, handler, commitHandlerBody(t, toMutation(baseItem), derivedResult))
	if rec.Code != http.StatusOK {
		t.Fatalf("derived ServeHTTP status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if committer.calls != 1 {
		t.Fatalf("committer.calls = %d, want 1", committer.calls)
	}
	if got, want := committer.scopes[0].ScopeKind, scope.KindStateSnapshot; got != want {
		t.Fatalf("committed derived ScopeKind = %q, want %q", got, want)
	}

	hostItem := baseItem
	hostItem.WorkItemID = "wi-tfstate-http-host"
	hostItem.ScopeID = "component:terraform-state-primary"
	hostItem.CurrentClaimID = "claim-tfstate-host"
	hostResult := commitHandlerResult(hostItem, commitCapFact(hostItem))
	hostResult.Claim = commitTfstateClaim(manifest, hostItem, now)
	hostResult.Generation = sdkcollector.Generation{
		ID:            hostItem.GenerationID,
		ObservedAt:    now,
		FreshnessHint: "host=1",
	}
	rec = commitHandlerPost(t, handler, commitHandlerBody(t, toMutation(hostItem), hostResult))
	if rec.Code != http.StatusOK {
		t.Fatalf("host ServeHTTP status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if committer.calls != 2 {
		t.Fatalf("committer.calls = %d, want 2", committer.calls)
	}
	if got, want := committer.scopes[1].ScopeKind, scope.ScopeKind("component"); got != want {
		t.Fatalf("committed host ScopeKind = %q, want %q", got, want)
	}

	badDerived := derivedResult
	badDerived.Claim.Scope.Kind = "component"
	rec = commitHandlerPost(t, handler, commitHandlerBody(t, toMutation(baseItem), badDerived))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched derived scope kind status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if got := commitHandlerEnvelopeCode(t, rec); got != workflowv1.CodeInvalid {
		t.Fatalf("mismatched derived scope kind code = %q, want %q", got, workflowv1.CodeInvalid)
	}

	badHost := hostResult
	badHost.Claim.Scope.Kind = string(scope.KindStateSnapshot)
	rec = commitHandlerPost(t, handler, commitHandlerBody(t, toMutation(hostItem), badHost))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched host scope kind status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if got := commitHandlerEnvelopeCode(t, rec); got != workflowv1.CodeInvalid {
		t.Fatalf("mismatched host scope kind code = %q, want %q", got, workflowv1.CodeInvalid)
	}
	if committer.calls != 2 {
		t.Fatalf("committer.calls after rejections = %d, want 2", committer.calls)
	}
}
