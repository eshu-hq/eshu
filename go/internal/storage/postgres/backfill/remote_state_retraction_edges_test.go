// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// failingRetractStore is a recordingEvidenceStore whose retract call fails.
type failingRetractStore struct {
	*recordingEvidenceStore
	err error
}

func (f failingRetractStore) RetractTerraformRemoteStateEvidence(
	context.Context, string, string, []relationships.EvidenceFact,
) (int64, error) {
	return 0, f.err
}

func (f failingRetractStore) RetractTerraformModuleSourceEvidence(
	context.Context, string, string, []relationships.EvidenceFact,
) (int64, error) {
	return 0, f.err
}

// TestTerraformRemoteStateRetractionForSkipsReadsMissingEitherIdentity pins
// that a read missing its reader repository OR its observed generation plans
// nothing: a plan entry keyed by an empty repository would retract rows of no
// reader, and a repository with an empty generation would read as the
// "observed in many generations" marker instead of an unobserved read.
func TestTerraformRemoteStateRetractionForSkipsReadsMissingEitherIdentity(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		repoID       string
		generationID string
	}{
		{"missing_repo_only", "  ", "gen-app"},
		{"missing_generation_only", "repo-app", "  "},
		{"missing_both", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := observedAppReadsInfraState("gen-app")
			index.Reads[0].ReaderRepoID = tc.repoID
			index.Reads[0].ReaderGenerationID = tc.generationID
			if plan := TerraformRemoteStateRetractionFor(index, nil); len(plan) != 0 {
				t.Fatalf("plan = %#v, want empty for a read with repo %q and generation %q",
					plan, tc.repoID, tc.generationID)
			}
		})
	}
}

// TestRetractStaleRemoteStateEvidenceWrapsStoreError pins that a failed
// retract keeps its cause reachable through errors.Is and names the reader, so
// the batch's retry and dead-letter classification still sees the typed error.
func TestRetractStaleRemoteStateEvidenceWrapsStoreError(t *testing.T) {
	t.Parallel()

	cause := errors.New("retract delete failed")
	store := Store{}.WithTerraformRemoteStateRetraction(
		TerraformRemoteStateRetraction{"repo-app": "gen-app"}, nil)
	deleted, err := store.retractStaleTerraformRemoteStateEvidence(
		context.Background(),
		failingRetractStore{recordingEvidenceStore: &recordingEvidenceStore{}, err: cause},
		"repo-app", "gen-app", nil,
	)
	if !errors.Is(err, cause) {
		t.Fatalf("retract error = %v, want it to wrap %v", err, cause)
	}
	if deleted != 0 {
		t.Fatalf("deleted = %d, want 0 on error", deleted)
	}
	if !strings.Contains(err.Error(), `"repo-app"`) {
		t.Fatalf("retract error = %q, want it to name the reader repo", err)
	}
}

func TestRetractStaleTerraformModuleSourceEvidenceWrapsStoreError(t *testing.T) {
	t.Parallel()

	cause := errors.New("module retract failed")
	partition := ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}
	store := Store{}.WithTerraformModuleSourceRetraction(
		TerraformModuleSourceRetraction{partition: {}}, nil)
	deleted, err := store.retractStaleTerraformModuleSourceEvidence(
		context.Background(),
		failingRetractStore{recordingEvidenceStore: &recordingEvidenceStore{}, err: cause},
		"repo-app", partition, nil,
	)
	if !errors.Is(err, cause) {
		t.Fatalf("retract error = %v, want wrapped %v", err, cause)
	}
	if deleted != 0 {
		t.Fatalf("deleted = %d, want 0 on error", deleted)
	}
	if !strings.Contains(err.Error(), `"repo-app"`) {
		t.Fatalf("retract error = %q, want it to name the source repo", err)
	}
}
