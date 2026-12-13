// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const remoteStateTestKey = "stack-infra/terraform.tfstate"

// appReadsInfraState is a canonical index in which repo-app reads the state
// repo-infra's S3 backend owns.
func appReadsInfraState() relationships.TerraformRemoteStateIndex {
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: remoteStateTestKey}
	return relationships.TerraformRemoteStateIndex{
		Reads: []relationships.TerraformRemoteStateRead{{
			ReaderRepoID: "repo-app", FilePath: "data.tf", DataName: "infra",
			Request: tfstatebackend.StateKeyRequest{Key: key, ConsumerRepoID: "repo-app"},
		}},
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{key: {{
			Row:      tfstatebackend.TerraformBackendRow{RepoID: "repo-infra", ScopeID: "scope-infra", CommitID: "gen-infra", BackendKind: "s3"},
			StateKey: remoteStateTestKey, Bucket: "tfstate-prod", BucketExact: true,
		}}},
	}
}

func remoteStateFacts(calls []evidenceCall) map[string][]relationships.EvidenceFact {
	out := map[string][]relationships.EvidenceFact{}
	for _, call := range calls {
		for _, fact := range call.facts {
			if fact.EvidenceKind == relationships.EvidenceKindTerraformRemoteState {
				out[call.generationID] = append(out[call.generationID], fact)
			}
		}
	}
	return out
}

// TestRunAllRelationshipEvidenceWritesRemoteStateUnderReaderGeneration pins
// the #12701 whole-pass step: a remote-state read resolved against the
// canonical owners is written once, sourced at the reader, under the
// reader's active generation, even though no loaded fact mentions it.
func TestRunAllRelationshipEvidenceWritesRemoteStateUnderReaderGeneration(t *testing.T) {
	t.Parallel()

	store, _ := newBlockPassStore(t)
	evidence := &recordingEvidenceStore{}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
	instruments, reader := newTestArgoCDInstruments(t)
	store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
		return appReadsInfraState(), nil
	}

	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, instruments); err != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v", err)
	}
	got := remoteStateFacts(evidence.calls)
	if len(got) != 1 || len(got["gen-app"]) != 1 {
		t.Fatalf("remote-state evidence by generation = %#v, want one fact under gen-app", got)
	}
	fact := got["gen-app"][0]
	if fact.SourceRepoID != "repo-app" || fact.TargetRepoID != "repo-infra" || fact.RelationshipType != relationships.RelReadsConfigFrom {
		t.Fatalf("fact = %#v, want repo-app READS_CONFIG_FROM repo-infra", fact)
	}
	if n := sumCounterByAttrs(t, reader, "eshu_dp_terraform_remote_state_resolution_total",
		map[string]string{"direction": "forward", "outcome": "linked"}); n != 1 {
		t.Fatalf("forward linked resolutions = %d, want 1", n)
	}
}

func TestRunAllRelationshipEvidenceFailsOnRemoteStateLoadError(t *testing.T) {
	t.Parallel()

	store, _ := newBlockPassStore(t)
	loadErr := errors.New("reader scan failed")
	store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
		return relationships.TerraformRemoteStateIndex{}, loadErr
	}
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); !errors.Is(err, loadErr) {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want it to wrap the load error", err)
	}
}

func TestRunAllRelationshipEvidenceRequiresRemoteStateLoader(t *testing.T) {
	t.Parallel()

	store, _ := newBlockPassStore(t)
	store.LoadTerraformRemoteState = nil
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); !errors.Is(err, ErrTerraformRemoteStateLoaderRequired) {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want ErrTerraformRemoteStateLoaderRequired", err)
	}
}

// TestAppendTerraformRemoteStateEvidenceDropsFactsMissingARepositoryID pins
// the whole pass's guard against evidence it cannot attribute: a fact with an
// empty source repository id is never filed, while a complete fact from the
// same resolution still is. The resolver never emits an empty target (it
// rejects owners without a repository id), so that half of the guard is
// defensive and has no reachable case here.
func TestAppendTerraformRemoteStateEvidenceDropsFactsMissingARepositoryID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		mutate    func(*relationships.TerraformRemoteStateIndex)
		wantAdded int64
	}{
		{"complete fact is filed", func(*relationships.TerraformRemoteStateIndex) {}, 1},
		{"empty source repository", func(index *relationships.TerraformRemoteStateIndex) {
			index.Reads[0].ReaderRepoID = ""
		}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			index := appReadsInfraState()
			tc.mutate(&index)
			store, _ := newBlockPassStore(t)
			store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
				return index, nil
			}
			evidence := map[string][]relationships.EvidenceFact{}
			added, _, err := store.appendTerraformRemoteStateEvidence(context.Background(), evidence, nil)
			if err != nil {
				t.Fatalf("appendTerraformRemoteStateEvidence() error = %v", err)
			}
			filed := 0
			for _, facts := range evidence {
				filed += len(facts)
			}
			if added != tc.wantAdded || int64(filed) != tc.wantAdded {
				t.Fatalf("added = %d, filed = %d (%v), want %d", added, filed, evidence, tc.wantAdded)
			}
		})
	}
}
