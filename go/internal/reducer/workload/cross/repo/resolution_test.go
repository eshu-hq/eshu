// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repo

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// --- Tests ---

func TestCrossRepoResolutionSkipsWhenNoEvidence(t *testing.T) {
	t.Parallel()

	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: nil},
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("Resolve() = %d, want 0", count)
	}
	if len(intentWriter.rows) != 0 {
		t.Fatalf("expected 0 intent writes, got %d", len(intentWriter.rows))
	}
}

func TestCrossRepoResolutionUsesReadinessPrefetchWhenAvailable(t *testing.T) {
	t.Parallel()

	evidenceLoader := &fakeEvidenceFactLoader{
		facts: []relationships.EvidenceFact{
			{
				EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
				RelationshipType: relationships.RelProvisionsDependencyFor,
				SourceRepoID:     "infra-repo",
				TargetRepoID:     "app-repo",
				Confidence:       0.99,
			},
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	prefetchCalls := 0
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: evidenceLoader,
		IntentWriter:   intentWriter,
		ReadinessLookup: func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
			t.Fatal("ReadinessLookup should be replaced by prefetched lookup")
			return false, false
		},
		ReadinessPrefetch: func(_ context.Context, keys []readiness.PhaseKey, phase readiness.Phase) (readiness.ReadinessLookup, error) {
			prefetchCalls++
			if got, want := phase, readiness.PhaseBackwardEvidenceCommitted; got != want {
				t.Fatalf("phase = %q, want %q", got, want)
			}
			if len(keys) != 1 {
				t.Fatalf("prefetch keys = %d, want 1", len(keys))
			}
			key := keys[0]
			if got, want := key.ScopeID, "scope-1"; got != want {
				t.Fatalf("ScopeID = %q, want %q", got, want)
			}
			if got, want := key.AcceptanceUnitID, "scope-1"; got != want {
				t.Fatalf("AcceptanceUnitID = %q, want %q", got, want)
			}
			if got, want := key.SourceRunID, "gen-1"; got != want {
				t.Fatalf("SourceRunID = %q, want %q", got, want)
			}
			if got, want := key.GenerationID, "gen-1"; got != want {
				t.Fatalf("GenerationID = %q, want %q", got, want)
			}
			if got, want := key.Keyspace, readiness.KeyspaceCrossRepoEvidence; got != want {
				t.Fatalf("Keyspace = %q, want %q", got, want)
			}
			return func(lookupKey readiness.PhaseKey, lookupPhase readiness.Phase) (bool, bool) {
				if lookupKey != key {
					t.Fatalf("lookup key = %#v, want %#v", lookupKey, key)
				}
				if lookupPhase != phase {
					t.Fatalf("lookup phase = %q, want %q", lookupPhase, phase)
				}
				return true, true
			}, nil
		},
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want 1 when readiness is committed", count)
	}
	if prefetchCalls != 1 {
		t.Fatalf("prefetch calls = %d, want 1", prefetchCalls)
	}
	if evidenceLoader.calls != 1 {
		t.Fatalf("evidence loader calls = %d, want 1 after readiness", evidenceLoader.calls)
	}
	if len(intentWriter.rows) != 1 {
		t.Fatalf("intent writes = %d, want 1", len(intentWriter.rows))
	}
}

func TestCrossRepoResolutionWarnsWhenReadinessGateBypassed(t *testing.T) {
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
	})

	evidenceLoader := &fakeEvidenceFactLoader{
		facts: []relationships.EvidenceFact{
			{
				EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
				RelationshipType: relationships.RelProvisionsDependencyFor,
				SourceRepoID:     "infra-repo",
				TargetRepoID:     "app-repo",
				Confidence:       0.99,
			},
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: evidenceLoader,
		IntentWriter:   intentWriter,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want 1 when gate wiring is absent", count)
	}
	if !bytes.Contains(logs.Bytes(), []byte("cross-repo readiness lookup not configured")) {
		t.Fatalf("warning log = %q, want missing readiness warning", logs.String())
	}
}

func TestCrossRepoResolutionSkipsWhenNilLoader(t *testing.T) {
	t.Parallel()

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: nil,
		IntentWriter:   &recordingRepoDependencyIntentWriter{},
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("Resolve() = %d, want 0", count)
	}
}

func TestCrossRepoResolutionSkipsWhenNilIntentWriter(t *testing.T) {
	t.Parallel()

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{
			facts: []relationships.EvidenceFact{
				{
					EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
					RelationshipType: relationships.RelProvisionsDependencyFor,
					SourceRepoID:     "infra-repo",
					TargetRepoID:     "app-repo",
					Confidence:       0.99,
				},
			},
		},
		IntentWriter: nil,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("Resolve() = %d, want 0", count)
	}
}

func TestCrossRepoResolutionPropagatesEvidenceLoaderError(t *testing.T) {
	t.Parallel()

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{err: fmt.Errorf("db timeout")},
		IntentWriter:   &recordingRepoDependencyIntentWriter{},
	}

	_, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err == nil {
		t.Fatal("Resolve() error = nil, want non-nil")
	}
}

func TestCrossRepoResolutionWritesDependencyEdges(t *testing.T) {
	t.Parallel()

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "infra-repo",
			TargetRepoID:     "app-repo",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at the target repository",
		},
	}

	intentWriter := &recordingRepoDependencyIntentWriter{}
	persister := &fakeResolutionPersister{}

	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence},
		IntentWriter:   intentWriter,
		Persister:      persister,
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("Resolve() = %d, want 1", count)
	}

	if len(intentWriter.rows) != 1 {
		t.Fatalf("expected 1 intent write, got %d", len(intentWriter.rows))
	}
	if len(intentWriter.rows[0]) != 1 {
		t.Fatalf("expected 1 intent row, got %d", len(intentWriter.rows[0]))
	}

	row := intentWriter.rows[0][0]
	if got := row.Payload["repo_id"]; got != "infra-repo" {
		t.Fatalf("row repo_id = %v, want infra-repo", got)
	}
	if got := row.Payload["target_repo_id"]; got != "app-repo" {
		t.Fatalf("row target_repo_id = %v, want app-repo", got)
	}
	if got, want := row.Payload["evidence_type"], "terraform_app_repo"; got != want {
		t.Fatalf("row evidence_type = %v, want %q", got, want)
	}
	if got, want := row.ScopeID, "scope-1"; got != want {
		t.Fatalf("row ScopeID = %q, want %q", got, want)
	}
	if got, want := row.SourceRunID, crossRepoContributionSourceRunID("scope-1"); got != want {
		t.Fatalf("row SourceRunID = %q, want %q", got, want)
	}

	// Verify generation was activated for downstream consumers.
	if len(persister.activatedGenerations) != 1 {
		t.Fatalf("activatedGenerations count = %d, want 1", len(persister.activatedGenerations))
	}
	if got, want := persister.activatedGenerations[0], "gen-1"; got != want {
		t.Fatalf("activatedGenerations[0] = %q, want %q", got, want)
	}
}
