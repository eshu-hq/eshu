// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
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
