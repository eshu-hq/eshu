// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

const remoteStateTestKey = "stack-owner/terraform.tfstate"

func remoteStateTestIndex(ownerRepoIDs ...string) relationships.TerraformRemoteStateIndex {
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: remoteStateTestKey}
	owners := make([]tfstatebackend.StateKeyOwner, 0, len(ownerRepoIDs))
	for _, repoID := range ownerRepoIDs {
		owners = append(owners, tfstatebackend.StateKeyOwner{
			Row:      tfstatebackend.TerraformBackendRow{RepoID: repoID, ScopeID: "git:" + repoID, CommitID: "gen-" + repoID, BackendKind: "s3"},
			StateKey: remoteStateTestKey,
		})
	}
	return relationships.TerraformRemoteStateIndex{
		Reads: []relationships.TerraformRemoteStateRead{{
			ReaderRepoID: "repo-reader", FilePath: "data.tf", DataName: "owner",
			Request: tfstatebackend.StateKeyRequest{Key: key, ConsumerRepoID: "repo-reader"},
		}},
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{key: owners},
	}
}

func owedIdentities(repoIDs ...string) map[string]backfill.RepositoryGenerationIdentity {
	out := make(map[string]backfill.RepositoryGenerationIdentity, len(repoIDs))
	for _, repoID := range repoIDs {
		out[repoID] = backfill.RepositoryGenerationIdentity{RepoID: repoID, ScopeID: "git:" + repoID, GenerationID: "gen-" + repoID}
	}
	return out
}

// TestRemoteStateClosureReaders pins which readers the targeted closure adds
// as affected sources (#12701, #12724): the reader when it is owed (forward),
// the reader when an owed repository owns the key it reads (reverse), also
// when that owner made the key ambiguous, so the stale link is retracted, and
// no one when the read touches no owed repository.
func TestRemoteStateClosureReaders(t *testing.T) {
	t.Parallel()

	reader := map[string]struct{}{"repo-reader": {}}
	cases := []struct {
		name  string
		index relationships.TerraformRemoteStateIndex
		owed  map[string]backfill.RepositoryGenerationIdentity
		want  map[string]struct{}
	}{
		{"forward: owed reader", remoteStateTestIndex("repo-owner"), owedIdentities("repo-reader"), reader},
		{"reverse: owed owner", remoteStateTestIndex("repo-owner"), owedIdentities("repo-owner"), reader},
		{"unrelated owed repository", remoteStateTestIndex("repo-owner"), owedIdentities("repo-other"), map[string]struct{}{}},
		{"ambiguous owners: owed first owner", remoteStateTestIndex("repo-owner", "repo-other"), owedIdentities("repo-owner"), reader},
		{"ambiguous owners: owed second owner", remoteStateTestIndex("repo-owner", "repo-other"), owedIdentities("repo-other"), reader},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := remoteStateClosureReaders(tc.index, tc.owed); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("readers = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRemoteStateAffectedEvidence pins that the pass writes the remote-state
// evidence of every affected reader, as the whole pass would for that
// partition, while the telemetry tallies stay relative to the owed set.
func TestRemoteStateAffectedEvidence(t *testing.T) {
	t.Parallel()

	index := remoteStateTestIndex("repo-owner")
	evidence, tallies := remoteStateAffectedEvidence(index, owedIdentities("repo-reader", "repo-owner"), owedIdentities("repo-owner"))
	if len(evidence) != 1 || evidence[0].SourceRepoID != "repo-reader" || evidence[0].TargetRepoID != "repo-owner" {
		t.Fatalf("evidence = %#v, want one repo-reader -> repo-owner fact", evidence)
	}
	if tallies.Reverse.Linked != 1 || tallies.Forward.Linked != 0 {
		t.Fatalf("tallies = %+v, want one reverse link relative to the owed owner", tallies)
	}

	if evidence, _ := remoteStateAffectedEvidence(index, owedIdentities("repo-owner"), owedIdentities("repo-owner")); len(evidence) != 0 {
		t.Fatalf("evidence = %#v, want none when the reader is not affected", evidence)
	}
}
