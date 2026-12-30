// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

// #11593 residual: the periodic maintenance pass must never reach the reopen
// with a nil skip-set. The backfill engine returns nil when the memo gate
// never ran (a memo lookup error), when there are zero active partitions, or
// when the catalog has no anchor. A nil skip-set means "standalone one-shot:
// reopen every candidate and ignore the owed set", which bypassed the storm
// bound for exactly the passes where the redundancy signal is already
// broken. These tests drive the real RunDeferredRelationshipMaintenance over
// the stateful twoPassDB with the engine's nil path forced.

import (
	"strings"
	"testing"
	"time"
)

// assertBoundedFirstWave runs pass 1 of the maintenance pass (the caller has
// already armed the fake's failure) and asserts the wave bounded the reopen
// to floor(0.5 x 25) = 12 whole partitions per domain, owed the other 13, and
// replays every item within ceil(25/12)+1 passes.
func assertBoundedFirstWave(t *testing.T, store IngestionStore, database *twoPassDB) {
	t.Helper()
	logs := captureTwoPassLogs(t)
	runTwoPass(t, store, database, 1, false, logs)
	if got, want := len(database.reopened[1]), 2*12; got != want {
		t.Fatalf("pass 1 reopened %d rows, want %d (12 whole partitions per domain, not the whole pool of %d)\nlogs:\n%s",
			got, want, 2*twoPassPartitions, logs.String())
	}
	if got, want := len(database.owed), 2*13; got != want {
		t.Fatalf("pass 1 owed rows = %d, want %d (13 deferred partitions per domain)", got, want)
	}
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if !strings.Contains(logs.String(), "maintenance_reopen_circuit_breaker_open domain="+domain) {
			t.Fatalf("pass 1 deferred %s but emitted no breaker line an operator can alert on\nlogs:\n%s", domain, logs.String())
		}
	}
	replayed := map[string]bool{}
	for _, id := range database.reopened[1] {
		replayed[id] = true
	}
	assertReplayedWithin(t, store, database, 2, 4, allTwoPassPartitions(), replayed, logs)
}

// TestMaintenanceReopenMemoGateLookupErrorRunsBoundedWave fails the memo
// lookup in pass 1. The gate degrades to a full load and leaves the engine's
// skip-set nil; the pass must still run the bounded wave.
func TestMaintenanceReopenMemoGateLookupErrorRunsBoundedWave(t *testing.T) {
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }
	database.failMemoLookupPass = 1
	assertBoundedFirstWave(t, store, database)
}

// TestMaintenanceReopenZeroPartitionPassRunsBoundedWave answers the active
// partition list empty in pass 1 (the engine returns a nil skip-set) while
// the reopen still lists a 25-item pool per domain.
func TestMaintenanceReopenZeroPartitionPassRunsBoundedWave(t *testing.T) {
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }
	database.zeroPartitionsPass = 1
	assertBoundedFirstWave(t, store, database)
}
