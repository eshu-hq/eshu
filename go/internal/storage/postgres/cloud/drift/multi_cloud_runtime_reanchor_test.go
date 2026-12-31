// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	awsdrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

type sequencedMultiCloudConfigResolver struct {
	anchors []tfstatebackend.CommitAnchor
	calls   []string
}

func (s *sequencedMultiCloudConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if i := len(s.calls) - 1; i < len(s.anchors) {
		return s.anchors[i], nil
	}
	return s.anchors[len(s.anchors)-1], nil
}

type stubMultiCloudReanchoringOverlaidConfig struct {
	stale map[string]string
	rows  map[string]*tfconfigstate.ResourceRow
}

func (s *stubMultiCloudReanchoringOverlaidConfig) load(
	_ context.Context,
	scopeID string,
	generationID string,
) (tfstate.OverlaidConfig, error) {
	if live, ok := s.stale[generationID]; ok {
		return tfstate.OverlaidConfig{}, &awsdrift.DriftConfigGenerationMismatchError{
			ScopeID:          scopeID,
			AnchorGeneration: generationID,
			ActiveGeneration: live,
		}
	}
	return tfstate.NewOverlaidConfig(s.rows, nil, nil), nil
}

func TestMultiCloudRuntimeDriftReanchorRecoversTransientMismatch(t *testing.T) {
	t.Parallel()

	const (
		reanchorARN         = "arn:aws:sqs:us-east-1:123456789012:reanchor-queue"
		reanchorStateScope  = "state_snapshot:s3:hash-reanchor"
		reanchorStateGen    = "state-gen-9"
		reanchorStateAddr   = "aws_sqs_queue.reanchor"
		reanchorConfigScope = "repository:infra"
	)
	anchor := func(commitID string) tfstatebackend.CommitAnchor {
		return tfstatebackend.CommitAnchor{
			RepoID:      "infra",
			ScopeID:     reanchorConfigScope,
			CommitID:    commitID,
			BackendKind: "s3",
			LocatorHash: "hash-reanchor",
		}
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{cloud.AWSResourceFactKind, reanchorARN, []byte(`{"arn":"` + reanchorARN + `","resource_type":"aws_sqs_queue"}`)}}},
		{rows: [][]any{{reanchorStateScope, reanchorStateGen, reanchorStateAddr, reanchorARN, fixtureMultiCloudStatePayload(reanchorStateAddr, "aws_sqs_queue", "arn", reanchorARN)}}},
	}}
	overlaid := &stubMultiCloudReanchoringOverlaidConfig{
		stale: map[string]string{"gen-old": "gen-new"},
		rows: map[string]*tfconfigstate.ResourceRow{
			reanchorStateAddr: {Address: reanchorStateAddr, ResourceType: "aws_sqs_queue"},
		},
	}
	resolver := &sequencedMultiCloudConfigResolver{anchors: []tfstatebackend.CommitAnchor{anchor("gen-old"), anchor("gen-new")}}
	loader := PostgresMultiCloudRuntimeDriftEvidenceLoader{DB: db, ConfigResolver: resolver, OverlaidConfig: overlaid.load}

	rows, err := loader.LoadMultiCloudRuntimeDriftEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadMultiCloudRuntimeDriftEvidence() error = %v, want nil after re-anchor", err)
	}
	if len(rows) != 1 || rows[0].Config == nil || rows[0].Config.Address != reanchorStateAddr {
		t.Fatalf("rows = %#v, want one row joined to config %q", rows, reanchorStateAddr)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2", got)
	}
}
