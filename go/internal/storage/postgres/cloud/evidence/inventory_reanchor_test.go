// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

const (
	inventoryReanchorARN         = "arn:aws:sqs:us-east-1:123456789012:reanchor-queue"
	inventoryReanchorStateScope  = "state_snapshot:s3:hash-reanchor"
	inventoryReanchorStateAddr   = "aws_sqs_queue.reanchor"
	inventoryReanchorConfigScope = "repository:infra"
)

type sequencedInventoryConfigResolver struct {
	anchors []tfstatebackend.CommitAnchor
	errs    map[int]error
	calls   []string
}

func (s *sequencedInventoryConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if err := s.errs[len(s.calls)-1]; err != nil {
		return tfstatebackend.CommitAnchor{}, err
	}
	if i := len(s.calls) - 1; i < len(s.anchors) {
		return s.anchors[i], nil
	}
	return s.anchors[len(s.anchors)-1], nil
}

type stubInventoryReanchoringOverlaidConfig struct {
	stale map[string]string
	rows  map[string]*tfconfigstate.ResourceRow
	calls []string
}

func (s *stubInventoryReanchoringOverlaidConfig) load(
	_ context.Context,
	scopeID string,
	generationID string,
) (tfstate.OverlaidConfig, error) {
	s.calls = append(s.calls, scopeID+"\x00"+generationID)
	if live, ok := s.stale[generationID]; ok {
		return tfstate.OverlaidConfig{}, &drift.DriftConfigGenerationMismatchError{
			ScopeID:          scopeID,
			AnchorGeneration: generationID,
			ActiveGeneration: live,
		}
	}
	return tfstate.NewOverlaidConfig(s.rows, nil, nil), nil
}

func inventoryReanchorAnchor(commitID string) tfstatebackend.CommitAnchor {
	return tfstatebackend.CommitAnchor{
		RepoID:      "infra",
		ScopeID:     inventoryReanchorConfigScope,
		CommitID:    commitID,
		BackendKind: "s3",
		LocatorHash: "hash-reanchor",
	}
}

func inventoryReanchorDeclaredRows() map[string]*tfconfigstate.ResourceRow {
	return map[string]*tfconfigstate.ResourceRow{
		inventoryReanchorStateAddr: {Address: inventoryReanchorStateAddr, ResourceType: "aws_sqs_queue"},
	}
}

func TestCloudInventoryReanchorRecoversTransientMismatch(t *testing.T) {
	t.Parallel()

	overlaid := &stubInventoryReanchoringOverlaidConfig{
		stale: map[string]string{"gen-old": "gen-new"},
		rows:  inventoryReanchorDeclaredRows(),
	}
	resolver := &sequencedInventoryConfigResolver{
		anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old"), inventoryReanchorAnchor("gen-new")},
	}
	loader := PostgresCloudInventoryEvidenceLoader{
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
	}
	matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
		"key": {ARN: inventoryReanchorARN, StateScopeID: inventoryReanchorStateScope, Address: inventoryReanchorStateAddr},
	}

	got, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
	if err != nil {
		t.Fatalf("loadTerraformConfigByStateScope() error = %v, want nil after re-anchor", err)
	}
	rows, ok := got[inventoryReanchorStateScope]
	if !ok || rows[inventoryReanchorStateAddr] == nil {
		t.Fatalf("config for %q = %#v, want row at %q", inventoryReanchorStateScope, got, inventoryReanchorStateAddr)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2 (initial + one re-anchor)", got)
	}
}

func TestCloudInventoryReanchorSkipsOwnerErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		anchors []tfstatebackend.CommitAnchor
		errs    map[int]error
		stale   map[string]string
		want    int
	}{
		{
			name:    "first resolve without owner skips scope",
			anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old")},
			errs:    map[int]error{0: tfstatebackend.ErrNoConfigRepoOwnsBackend},
			want:    1,
		},
		{
			name:    "first resolve ambiguous skips scope",
			anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old")},
			errs:    map[int]error{0: tfstatebackend.ErrAmbiguousBackendOwner},
			want:    1,
		},
		{
			name:    "re-resolve without owner skips scope",
			anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old")},
			errs:    map[int]error{1: tfstatebackend.ErrNoConfigRepoOwnsBackend},
			stale:   map[string]string{"gen-old": "gen-new"},
			want:    2,
		},
		{
			name:    "re-resolve ambiguous skips scope",
			anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old")},
			errs:    map[int]error{1: tfstatebackend.ErrAmbiguousBackendOwner},
			stale:   map[string]string{"gen-old": "gen-new"},
			want:    2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			overlaid := &stubInventoryReanchoringOverlaidConfig{stale: tc.stale, rows: inventoryReanchorDeclaredRows()}
			resolver := &sequencedInventoryConfigResolver{anchors: tc.anchors, errs: tc.errs}
			loader := PostgresCloudInventoryEvidenceLoader{
				ConfigResolver: resolver,
				OverlaidConfig: overlaid.load,
			}
			matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
				"key": {ARN: inventoryReanchorARN, StateScopeID: inventoryReanchorStateScope, Address: inventoryReanchorStateAddr},
			}

			got, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
			if err != nil {
				t.Fatalf("loadTerraformConfigByStateScope() error = %v, want nil (owner errors skip)", err)
			}
			if len(got) != 0 {
				t.Fatalf("config = %#v, want empty (scope skipped without a provable owner)", got)
			}
			if len(resolver.calls) != tc.want {
				t.Fatalf("resolve calls = %d, want %d", len(resolver.calls), tc.want)
			}
		})
	}
}

func TestCloudInventoryReanchorPropagatesPersistentMismatch(t *testing.T) {
	t.Parallel()

	overlaid := &stubInventoryReanchoringOverlaidConfig{stale: map[string]string{"gen-old": "gen-new"}, rows: inventoryReanchorDeclaredRows()}
	resolver := &sequencedInventoryConfigResolver{anchors: []tfstatebackend.CommitAnchor{inventoryReanchorAnchor("gen-old")}}
	loader := PostgresCloudInventoryEvidenceLoader{ConfigResolver: resolver, OverlaidConfig: overlaid.load}
	matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
		"key": {ARN: inventoryReanchorARN, StateScopeID: inventoryReanchorStateScope, Address: inventoryReanchorStateAddr},
	}
	_, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
	var mismatch *drift.DriftConfigGenerationMismatchError
	if !errors.As(err, &mismatch) || !mismatch.Retryable() {
		t.Fatalf("loadTerraformConfigByStateScope() error = %v, want retryable *drift.DriftConfigGenerationMismatchError", err)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2", got)
	}
}
