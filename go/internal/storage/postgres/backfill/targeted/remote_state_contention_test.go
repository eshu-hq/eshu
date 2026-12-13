// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// overlappingRemoteStateIndex builds a corpus where every reader names a key
// with one owner, an ambiguous key (two owners), or an unowned key, and
// several readers share each key. Owed sets drawn from it overlap on owners,
// on readers, and on both at once.
func overlappingRemoteStateIndex() (relationships.TerraformRemoteStateIndex, []string) {
	index := relationships.TerraformRemoteStateIndex{
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{},
	}
	var repos []string
	addOwner := func(key tfstatebackend.BackendStateKey, repoID string) {
		index.Owners[key] = append(index.Owners[key], tfstatebackend.StateKeyOwner{
			Row:      tfstatebackend.TerraformBackendRow{RepoID: repoID, ScopeID: "git:" + repoID, CommitID: "gen-" + repoID, BackendKind: "s3"},
			StateKey: key.StateKey,
		})
		repos = append(repos, repoID)
	}
	for k := 0; k < 4; k++ {
		key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: fmt.Sprintf("stack-%d/terraform.tfstate", k)}
		addOwner(key, fmt.Sprintf("repo-owner-%d", k))
		if k == 3 {
			addOwner(key, "repo-owner-3-copy") // ambiguous: two owners fail closed
		}
		for r := 0; r < 3; r++ {
			reader := fmt.Sprintf("repo-reader-%d-%d", k, r)
			repos = append(repos, reader)
			index.Reads = append(index.Reads, relationships.TerraformRemoteStateRead{
				ReaderRepoID: reader, FilePath: "data.tf", DataName: "stack",
				Request: tfstatebackend.StateKeyRequest{Key: key, ConsumerRepoID: reader},
			})
		}
	}
	unowned := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "unowned/terraform.tfstate"}
	index.Reads = append(index.Reads, relationships.TerraformRemoteStateRead{
		ReaderRepoID: "repo-reader-orphan", FilePath: "data.tf", DataName: "stack",
		Request: tfstatebackend.StateKeyRequest{Key: unowned, ConsumerRepoID: "repo-reader-orphan"},
	})
	repos = append(repos, "repo-reader-orphan")
	return index, repos
}

// sortedEvidence orders facts so two resolutions compare independent of
// read order.
func sortedEvidence(facts []relationships.EvidenceFact) []relationships.EvidenceFact {
	out := append([]relationships.EvidenceFact(nil), facts...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].SourceRepoID != out[j].SourceRepoID {
			return out[i].SourceRepoID < out[j].SourceRepoID
		}
		return out[i].TargetRepoID < out[j].TargetRepoID
	})
	return out
}

// remoteStateObservation is everything one targeted-pass resolution decides
// for an owed set: the closure readers it adds, the evidence it writes for
// the affected partitions, and its owed-relative tallies.
type remoteStateObservation struct {
	Readers  map[string]struct{}
	Evidence []relationships.EvidenceFact
	Tallies  relationships.TerraformRemoteStateResolution
}

func observeRemoteState(index relationships.TerraformRemoteStateIndex, owed, affected map[string]backfill.RepositoryGenerationIdentity) remoteStateObservation {
	evidence, tallies := remoteStateAffectedEvidence(index, affected, owed)
	return remoteStateObservation{
		Readers:  remoteStateClosureReaders(index, owed),
		Evidence: sortedEvidence(evidence),
		Tallies:  tallies,
	}
}

// TestRemoteStateResolutionConcurrentOverlappingPassesAreIdempotent is the
// #12701 contention proof for the targeted pass. Many passes resolve
// overlapping owed sets (owners, readers, both, and every repository) over one
// shared reader/owner index while whole-corpus resolutions run beside them.
// Each result must equal its serial baseline (so the shared index is only
// read), and the union of the affected evidence must equal the whole pass's,
// so the targeted arm never files a row the whole arm would not.
func TestRemoteStateResolutionConcurrentOverlappingPassesAreIdempotent(t *testing.T) {
	t.Parallel()

	index, repos := overlappingRemoteStateIndex()
	everyone := owedIdentities(repos...)
	owedSets := []map[string]backfill.RepositoryGenerationIdentity{
		owedIdentities("repo-owner-0"),
		owedIdentities("repo-reader-1-0"),
		owedIdentities("repo-owner-0", "repo-owner-1", "repo-reader-2-1"),
		owedIdentities("repo-owner-3", "repo-owner-3-copy"),
		owedIdentities("repo-reader-orphan"),
		everyone,
	}

	baselines := make([]remoteStateObservation, len(owedSets))
	for i, owed := range owedSets {
		baselines[i] = observeRemoteState(index, owed, everyone)
	}
	whole := sortedEvidence(relationships.ResolveTerraformRemoteStateEvidence(index, nil).Evidence)
	if len(whole) != 9 {
		t.Fatalf("whole-corpus evidence = %d facts, want 9 (3 readers x 3 single-owner keys; the ambiguous and unowned keys fail closed)", len(whole))
	}
	if !reflect.DeepEqual(baselines[len(baselines)-1].Evidence, whole) {
		t.Fatalf("targeted evidence with every repository affected differs from the whole pass:\n got %#v\nwant %#v", baselines[len(baselines)-1].Evidence, whole)
	}

	const repeats = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([][]remoteStateObservation, len(owedSets))
	for i := range results {
		results[i] = make([]remoteStateObservation, repeats)
	}
	wholeRuns := make([][]relationships.EvidenceFact, repeats)
	for r := 0; r < repeats; r++ {
		for i, owed := range owedSets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i][r] = observeRemoteState(index, owed, everyone)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			wholeRuns[r] = sortedEvidence(relationships.ResolveTerraformRemoteStateEvidence(index, nil).Evidence)
		}()
	}
	close(start)
	wg.Wait()

	for i := range owedSets {
		for r := 0; r < repeats; r++ {
			if !reflect.DeepEqual(results[i][r], baselines[i]) {
				t.Fatalf("owed set %d repeat %d = %+v, want the serial baseline %+v", i, r, results[i][r], baselines[i])
			}
		}
	}
	for r, got := range wholeRuns {
		if !reflect.DeepEqual(got, whole) {
			t.Fatalf("concurrent whole resolution %d differs from the serial whole resolution", r)
		}
	}
}
