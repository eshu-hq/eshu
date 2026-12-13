// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// observedReaderIndex is a one-read index in which git:rdr's repo-rdr reads the
// state key repo-own owns, observed in the partition (git:rdr, observedGen).
// An empty observedGen builds a synthetic read with no observed partition.
func observedReaderIndex(observedGen string) relationships.TerraformRemoteStateIndex {
	index := remoteStateTestIndex("repo-own")
	index.Reads[0].ReaderRepoID = "repo-rdr"
	index.Reads[0].Request.ConsumerRepoID = "repo-rdr"
	if observedGen != "" {
		index.Reads[0].ReaderScopeID = "git:rdr"
		index.Reads[0].ReaderGenerationID = observedGen
	}
	return index
}

func readerIdentity(generationID string) map[string]backfill.RepositoryGenerationIdentity {
	return map[string]backfill.RepositoryGenerationIdentity{
		"repo-rdr": {RepoID: "repo-rdr", ScopeID: "git:rdr", GenerationID: generationID},
	}
}

// TestRemoteStateReaderPartitions pins the observed reader partition the
// closure loads for a linked reader (#12701): the partition the read was
// observed in, nothing for a read with no observed partition, and nothing for
// a repository that is not a closure reader.
func TestRemoteStateReaderPartitions(t *testing.T) {
	t.Parallel()

	rdr1 := backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-1"}
	readers := map[string]struct{}{"repo-rdr": {}}
	cases := []struct {
		name    string
		index   relationships.TerraformRemoteStateIndex
		readers map[string]struct{}
		want    map[string]map[backfill.ScopeGenerationPartition]struct{}
	}{
		{
			"observed partition", observedReaderIndex("rdr-1"), readers,
			map[string]map[backfill.ScopeGenerationPartition]struct{}{"repo-rdr": {rdr1: {}}},
		},
		{
			"synthetic read has no observed partition", observedReaderIndex(""), readers,
			map[string]map[backfill.ScopeGenerationPartition]struct{}{},
		},
		{
			"not a closure reader", observedReaderIndex("rdr-1"),
			map[string]struct{}{"repo-other": {}},
			map[string]map[backfill.ScopeGenerationPartition]struct{}{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := remoteStateReaderPartitions(tc.index, tc.readers); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("partitions = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRemoteStateAffectedEvidenceRefusesStaleReader pins that evidence is only
// written for a read the affected partition itself declared: a read observed in
// an older generation of the reader (which may have dropped it since) emits
// nothing and is not tallied, while a matching, synthetic or non-affected read
// behaves as before.
func TestRemoteStateAffectedEvidenceRefusesStaleReader(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		index        relationships.TerraformRemoteStateIndex
		affectedGen  string
		wantEvidence int
	}{
		{"observed generation matches", observedReaderIndex("rdr-1"), "rdr-1", 1},
		{"reader advanced after the index load", observedReaderIndex("rdr-1"), "rdr-2", 0},
		{"synthetic read has no observed generation", observedReaderIndex(""), "rdr-2", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			affected := readerIdentity(tc.affectedGen)
			owed := owedIdentities("repo-own")
			evidence, tallies := remoteStateAffectedEvidence(tc.index, affected, owed)
			if len(evidence) != tc.wantEvidence {
				t.Fatalf("evidence = %#v, want %d facts", evidence, tc.wantEvidence)
			}
			if tallies.Reverse.Linked != tc.wantEvidence {
				t.Fatalf("reverse linked = %d, want %d (a refused read must not be tallied)", tallies.Reverse.Linked, tc.wantEvidence)
			}
		})
	}

	t.Run("observed scope mismatch", func(t *testing.T) {
		t.Parallel()
		index := observedReaderIndex("rdr-1")
		index.Reads[0].ReaderScopeID = "git:other"
		if evidence, _ := remoteStateAffectedEvidence(index, readerIdentity("rdr-1"), owedIdentities("repo-own")); len(evidence) != 0 {
			t.Fatalf("evidence = %#v, want none for a read observed in another scope", evidence)
		}
	})

	t.Run("reader outside the affected set is untouched", func(t *testing.T) {
		t.Parallel()
		affected := owedIdentities("repo-own")
		evidence, tallies := remoteStateAffectedEvidence(observedReaderIndex("rdr-1"), affected, affected)
		if len(evidence) != 0 || tallies.Reverse.Linked != 1 {
			t.Fatalf("evidence = %#v tallies = %+v, want no evidence and the owed owner's reverse link tallied", evidence, tallies)
		}
	})
}

// partitionRows is a fake db.Rows over (repo_id, scope_id, generation_id).
type partitionRows struct {
	rows [][3]string
	pos  int
}

func (r *partitionRows) Next() bool { r.pos++; return r.pos <= len(r.rows) }
func (r *partitionRows) Scan(dest ...any) error {
	for i := range dest {
		*dest[i].(*string) = r.rows[r.pos-1][i]
	}
	return nil
}
func (r *partitionRows) Err() error   { return nil }
func (r *partitionRows) Close() error { return nil }

// repositoryGenerationDB answers the two active-repository-generation reads
// the closure issues and its stored remote-state reader read (#12724); any
// other statement fails the test by erroring.
type repositoryGenerationDB struct {
	owed     [][3]string
	affected [][3]string
	// stored are the source_repo_id rows the stored-reader read returns.
	stored [][3]string
}

func (f repositoryGenerationDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case activeRepositoryGenerationsForPartitionsQuery:
		return &partitionRows{rows: f.owed}, nil
	case activeRepositoryGenerationsForReposQuery:
		return &partitionRows{rows: f.affected}, nil
	case listStoredRemoteStateReadersSQL:
		return &partitionRows{rows: f.stored}, nil
	}
	return nil, fmt.Errorf("unexpected query %q", query)
}

func (repositoryGenerationDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected exec")
}

// TestClosureLoadsObservedReaderPartitionAndFlagsAdvance is the #12701 race
// regression. The remote-state index observed git:rdr at rdr-1 (which held the
// read), then rdr-2 activated (which dropped it) before the closure read the
// affected repositories' active generations. The closure must load the
// partition the index observed, so the snapshot sees git:rdr at two
// generations and skips it, instead of re-labelling rdr-1's read as rdr-2's.
func TestClosureLoadsObservedReaderPartitionAndFlagsAdvance(t *testing.T) {
	t.Parallel()

	own := [3]string{"repo-own", "git:own", "own-2"}
	store := Store{
		Backfill: backfill.Store{DB: repositoryGenerationDB{owed: [][3]string{own}, affected: [][3]string{own, {"repo-rdr", "git:rdr", "rdr-2"}}}},
		PhaseCommitted: func(context.Context, db.ExecQueryer, backfill.ScopeGenerationPartition) (bool, error) {
			return true, nil
		},
	}
	active := map[backfill.ScopeGenerationPartition]struct{}{{ScopeID: "git:own", GenerationID: "own-2"}: {}}

	closure, _, err := store.resolveTargetedMaintenanceClosure(context.Background(), nil, backfill.DeferredScopedFactQueryParams{}, false, active, observedReaderIndex("rdr-1"))
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v", err)
	}
	observed := backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-1"}
	if _, ok := closure.load[observed]; !ok {
		t.Fatalf("load = %v, want the observed reader partition %v", closure.load, observed)
	}
	snapshot, conflicts := buildTargetedMaintenanceSnapshot(closure.load, closure.affectedPartitions())
	if !reflect.DeepEqual(conflicts, []string{"git:rdr"}) {
		t.Fatalf("snapshot conflicts = %v, want [git:rdr]", conflicts)
	}
	if _, ok := snapshot["git:rdr"]; ok {
		t.Fatalf("snapshot = %v, want git:rdr left out so the writers skip it", snapshot)
	}

	// Without the advance the observed partition is the affected one: no conflict.
	store.Backfill.DB = repositoryGenerationDB{owed: [][3]string{own}, affected: [][3]string{own, {"repo-rdr", "git:rdr", "rdr-1"}}}
	closure, _, err = store.resolveTargetedMaintenanceClosure(context.Background(), nil, backfill.DeferredScopedFactQueryParams{}, false, active, observedReaderIndex("rdr-1"))
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v", err)
	}
	if _, conflicts := buildTargetedMaintenanceSnapshot(closure.load, closure.affectedPartitions()); len(conflicts) != 0 {
		t.Fatalf("snapshot conflicts = %v, want none when the reader did not advance", conflicts)
	}

	// A synthetic read has no observed partition: the closure falls back to the
	// affected partition, as before.
	closure, _, err = store.resolveTargetedMaintenanceClosure(context.Background(), nil, backfill.DeferredScopedFactQueryParams{}, false, active, observedReaderIndex(""))
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v", err)
	}
	if _, ok := closure.load[backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-1"}]; !ok {
		t.Fatalf("load = %v, want the affected reader partition as fallback", closure.load)
	}
}

// TestTargetedMaintenanceSnapshotForPass pins that the generation guard exists
// whenever a pass has affected partitions, with or without catalog anchors (an
// anchorless pass still writes remote-state evidence), and is absent only when
// nothing is affected.
func TestTargetedMaintenanceSnapshotForPass(t *testing.T) {
	t.Parallel()

	rdr1 := backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-1"}
	rdr2 := backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-2"}
	closure := targetedMaintenanceClosure{
		load:          map[backfill.ScopeGenerationPartition]struct{}{rdr1: {}},
		affectedRepos: map[string]backfill.RepositoryGenerationIdentity{"repo-rdr": {RepoID: "repo-rdr", ScopeID: "git:rdr", GenerationID: "rdr-2"}},
	}
	snapshot, conflicts := targetedMaintenanceSnapshotForPass(closure)
	if snapshot == nil || !reflect.DeepEqual(conflicts, []string{"git:rdr"}) {
		t.Fatalf("snapshot = %v conflicts = %v, want a guard with a git:rdr conflict", snapshot, conflicts)
	}

	closure.load = map[backfill.ScopeGenerationPartition]struct{}{rdr2: {}}
	snapshot, conflicts = targetedMaintenanceSnapshotForPass(closure)
	if want := map[string]string{"git:rdr": "rdr-2"}; !reflect.DeepEqual(snapshot, want) || len(conflicts) != 0 {
		t.Fatalf("snapshot = %v conflicts = %v, want %v and no conflicts", snapshot, conflicts, want)
	}

	if snapshot, conflicts := targetedMaintenanceSnapshotForPass(targetedMaintenanceClosure{}); snapshot != nil || len(conflicts) != 0 {
		t.Fatalf("snapshot = %v conflicts = %v, want no guard for an empty affected set", snapshot, conflicts)
	}
	_ = tfstatebackend.BackendStateKey{}
}
