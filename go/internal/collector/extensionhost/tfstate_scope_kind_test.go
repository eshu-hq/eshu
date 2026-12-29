// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"net/http"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func TestTerraformStateDerivedScopeUsesStateSnapshotKind(t *testing.T) {
	t.Parallel()

	manifest := testManifest()
	manifest.Metadata.ID = "dev.eshu.collector.terraform-state"
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}

	source, err := NewSource(Config{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		ScopeKind:           scope.ScopeKind("component"),
		ConfigHandle:        "cfg-tfstate",
		Runner:              &recordingRunner{},
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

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
		CurrentFencingToken: 1,
		LeaseExpiresAt:      now.Add(time.Minute),
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	req, err := source.requestForWorkItem(context.Background(), derivedItem)
	if err != nil {
		t.Fatalf("requestForWorkItem(derived) error = %v", err)
	}
	if got, want := req.Claim.Scope.Kind, string(scope.KindStateSnapshot); got != want {
		t.Fatalf("request Claim.Scope.Kind = %q, want %q", got, want)
	}

	collected := source.collectedGeneration(derivedItem, sdkcollector.Result{
		Claim: req.Claim,
		Generation: sdkcollector.Generation{
			ID:            "terraform_state:state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d:lin-1:serial:1",
			ObservedAt:    now,
			FreshnessHint: "lineage=lin-1 serial=1",
		},
	}, nil, "")
	if got, want := collected.Scope.ScopeKind, scope.KindStateSnapshot; got != want {
		t.Fatalf("collectedGeneration Scope.ScopeKind = %q, want %q", got, want)
	}

	hostItem := derivedItem
	hostItem.ScopeID = "component:terraform-state-primary"
	hostReq, err := source.requestForWorkItem(context.Background(), hostItem)
	if err != nil {
		t.Fatalf("requestForWorkItem(host) error = %v", err)
	}
	if got, want := hostReq.Claim.Scope.Kind, "component"; got != want {
		t.Fatalf("host request Claim.Scope.Kind = %q, want %q", got, want)
	}
	hostCollected := source.collectedGeneration(hostItem, sdkcollector.Result{
		Claim: hostReq.Claim,
		Generation: sdkcollector.Generation{
			ID:         "cand-1",
			ObservedAt: now,
		},
	}, nil, "")
	if got, want := hostCollected.Scope.ScopeKind, scope.ScopeKind("component"); got != want {
		t.Fatalf("host collectedGeneration Scope.ScopeKind = %q, want %q", got, want)
	}

	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeKind:           scope.ScopeKind("component"),
		ControlStore:        &commitHandlerStubStore{},
		Committer:           &commitHandlerStubCommitter{fenced: true},
		Clock:               testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCommitHandler() error = %v", err)
	}
	targetScope, _, err := handler.buildTarget(sdkcollector.Result{
		Claim: req.Claim,
		Generation: sdkcollector.Generation{
			ID:            "terraform_state:state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2d:lin-1:serial:1",
			ObservedAt:    now,
			FreshnessHint: "lineage=lin-1 serial=1",
		},
	})
	if err != nil {
		t.Fatalf("CommitHandler.buildTarget() error = %v", err)
	}
	if got, want := targetScope.ScopeKind, scope.KindStateSnapshot; got != want {
		t.Fatalf("CommitHandler.buildTarget() ScopeKind = %q, want %q", got, want)
	}
	_ = component.Manifest{}
}

func TestTerraformStateCommitHandlerServeHTTPScopeKind(t *testing.T) {
	t.Parallel()

	manifest := testManifest()
	manifest.Metadata.ID = "dev.eshu.collector.terraform-state"
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}

	source, err := NewSource(Config{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		ScopeKind:           scope.ScopeKind("component"),
		ConfigHandle:        "cfg-tfstate",
		Runner:              &recordingRunner{},
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	hits := &commitHandlerPlaneHits{}
	server := commitHandlerOKPlaneStub(t, hits)
	committer := &commitHandlerStubCommitter{fenced: true}
	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            manifest,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeKind:           scope.ScopeKind("component"),
		ControlStore:        workflow.NewClaimPlaneClient(server.URL, server.Client()),
		Committer:           committer,
		Clock:               testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCommitHandler() error = %v", err)
	}

	now := testObservedAt()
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

	derivedReq, err := source.requestForWorkItem(context.Background(), baseItem)
	if err != nil {
		t.Fatalf("requestForWorkItem(derived) error = %v", err)
	}
	derivedResult := commitHandlerResult(baseItem, testSDKFact(baseItem))
	derivedResult.Claim = derivedReq.Claim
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
	hostReq, err := source.requestForWorkItem(context.Background(), hostItem)
	if err != nil {
		t.Fatalf("requestForWorkItem(host) error = %v", err)
	}
	hostResult := commitHandlerResult(hostItem, testSDKFact(hostItem))
	hostResult.Claim = hostReq.Claim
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
