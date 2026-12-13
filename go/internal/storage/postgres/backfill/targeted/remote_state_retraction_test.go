// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestClosurePullsInReaderWhoseStoredEvidenceTargetsDroppedOwner is the
// #12724 drop arm: repo-own dropped the key, so the index names no owner and
// the reverse resolution pulls in nobody. The reader's stored evidence still
// targets repo-own, and that row alone must pull the reader's observed
// partition into the closure so the pass retracts it.
func TestClosurePullsInReaderWhoseStoredEvidenceTargetsDroppedOwner(t *testing.T) {
	t.Parallel()

	own := [3]string{"repo-own", "git:own", "own-2"}
	rdr := [3]string{"repo-rdr", "git:rdr", "rdr-1"}
	store := Store{
		Backfill: backfill.Store{DB: repositoryGenerationDB{
			owed: [][3]string{own}, affected: [][3]string{own, rdr}, stored: [][3]string{{"repo-rdr"}},
		}},
		PhaseCommitted: func(context.Context, db.ExecQueryer, backfill.ScopeGenerationPartition) (bool, error) {
			return true, nil
		},
	}
	index := observedReaderIndex("rdr-1")
	index.Owners = map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}
	active := map[backfill.ScopeGenerationPartition]struct{}{{ScopeID: "git:own", GenerationID: "own-2"}: {}}

	closure, _, err := store.resolveTargetedMaintenanceClosure(
		context.Background(), nil, backfill.DeferredScopedFactQueryParams{}, false, active, index)
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v", err)
	}
	if _, ok := closure.affectedRepos["repo-rdr"]; !ok {
		t.Fatalf("affected = %v, want repo-rdr pulled in by its stored evidence", closure.affectedRepos)
	}
	observed := backfill.ScopeGenerationPartition{ScopeID: "git:rdr", GenerationID: "rdr-1"}
	if _, ok := closure.load[observed]; !ok {
		t.Fatalf("load = %v, want the observed reader partition %v", closure.load, observed)
	}
	plan := backfill.TerraformRemoteStateRetractionFor(index, repoIDSet(closure.affectedRepos))
	if plan["repo-rdr"] != "rdr-1" {
		t.Fatalf("retraction plan = %v, want repo-rdr at rdr-1", plan)
	}
}

// TestClosureWithoutStoredEvidenceLeavesDroppedOwnerReaderOut pins the
// negative: with no stored row targeting the owed repository, the dropped
// key pulls no reader in.
func TestClosureWithoutStoredEvidenceLeavesDroppedOwnerReaderOut(t *testing.T) {
	t.Parallel()

	own := [3]string{"repo-own", "git:own", "own-2"}
	store := Store{
		Backfill: backfill.Store{DB: repositoryGenerationDB{owed: [][3]string{own}, affected: [][3]string{own}}},
		PhaseCommitted: func(context.Context, db.ExecQueryer, backfill.ScopeGenerationPartition) (bool, error) {
			return true, nil
		},
	}
	index := observedReaderIndex("rdr-1")
	index.Owners = map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}
	active := map[backfill.ScopeGenerationPartition]struct{}{{ScopeID: "git:own", GenerationID: "own-2"}: {}}

	closure, _, err := store.resolveTargetedMaintenanceClosure(
		context.Background(), nil, backfill.DeferredScopedFactQueryParams{}, false, active, index)
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v", err)
	}
	if _, ok := closure.affectedRepos["repo-rdr"]; ok {
		t.Fatalf("affected = %v, want repo-rdr left out", closure.affectedRepos)
	}
}
