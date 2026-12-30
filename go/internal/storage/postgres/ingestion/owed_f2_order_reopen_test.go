// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func twoPassPartitionKey(i int) backfill.ScopeGenerationPartition {
	return backfill.ScopeGenerationPartition{ScopeID: twoPassScope(i), GenerationID: twoPassGen(i)}
}

// settleTwoPass runs pass 1 and drained passes 2..4, leaving every partition
// a published memo hit with an empty owed set.
func settleTwoPass(t *testing.T, store IngestionStore, database *twoPassDB) {
	t.Helper()
	logs := captureTwoPassLogs(t)
	runTwoPass(t, store, database, 1, false, logs)
	for pass := 2; pass <= 4; pass++ {
		database.drain()
		runTwoPass(t, store, database, pass, false, logs)
	}
	if len(database.owed) != 0 || len(database.memo) != twoPassPartitions {
		t.Fatalf("settled state owed=%d memo=%d, want 0 and %d", len(database.owed), len(database.memo), twoPassPartitions)
	}
}

// TestMaintenanceReopenEvidenceUnderMemoHitSurvivesFailedBatchPass is the F3
// probe: partition 0 is a memo hit, and a memo-miss partition's fact gives it
// new evidence in pass 5. Pass 5's first evidence batch commits that row,
// then the second batch fails, so neither the fan-in nor site A runs. Pass 6
// sees partition 0 as a memo hit whose evidence is already present (zero
// inserted rows): only an owed row written in the batch transaction keeps its
// replay.
func TestMaintenanceReopenEvidenceUnderMemoHitSurvivesFailedBatchPass(t *testing.T) {
	database := newTwoPassDB()
	store := NewIngestionStoreWithMaintenanceConfig(database, 13, 1)
	store.Now = func() time.Time { return twoPassNow }
	settleTwoPass(t, store, database)

	logs := captureTwoPassLogs(t)
	delete(database.memo, twoPassPartitionKey(5))
	database.extraFacts[twoPassScope(5)] = [][]any{twoPassContentFact("fact-cross-05", 5, twoPassRepo(0), 10)}
	database.failBeginPass, database.failBeginOrdinal = 5, 2
	database.drain()
	runTwoPass(t, store, database, 5, true, logs)
	if database.insertedPerPass[5] == 0 {
		t.Fatalf("pass 5 inserted no evidence; the probe needs batch 1 to commit the cross-partition row\nlogs:\n%s", logs.String())
	}
	database.drain()
	runTwoPass(t, store, database, 6, false, logs)
	reopened := map[string]bool{}
	for _, id := range database.reopened[6] {
		reopened[id] = true
	}
	for _, id := range []string{"wi-dm-00", "wi-ci-00"} {
		if !reopened[id] {
			t.Fatalf("F3 RED: %s not reopened after its new evidence committed in a pass that failed before the fan-in\nreopened=%v\nlogs:\n%s",
				id, database.reopened[6], logs.String())
		}
	}
}

// TestMaintenanceReopenSteadyStateSendsNoOwedStatements pins the steady
// state: a pass over an unchanged corpus sends no owed statement and
// reopens nothing.
func TestMaintenanceReopenSteadyStateSendsNoOwedStatements(t *testing.T) {
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }
	settleTwoPass(t, store, database)
	logs := captureTwoPassLogs(t)
	database.drain()
	runTwoPass(t, store, database, 5, false, logs)
	if got := database.owedStatements(5); got != 0 {
		t.Fatalf("unchanged pass sent %d owed statements, want 0 (events=%v)", got, database.events[5])
	}
	if got := len(database.reopened[5]); got != 0 {
		t.Fatalf("unchanged pass reopened %d rows, want 0", got)
	}
}

// TestBackfillWithoutOwedConsumerSendsNoOwedStatements pins the seam wiring:
// the shared constructor bootstrap-index builds on leaves the seam unset, and
// BackfillAllRelationshipEvidence sends no owed statement. Only
// RunDeferredRelationshipMaintenance and targetedStore() set it, each on its
// own copy (TestTargetedStoreWiresTheOwedSeam).
func TestBackfillWithoutOwedConsumerSendsNoOwedStatements(t *testing.T) {
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	if store.BackfillStore().RecordReopenOwed != nil {
		t.Fatal("backfillStore() sets RecordReopenOwed; bootstrap-index has no owed consumer")
	}
	logs := captureTwoPassLogs(t)
	database.setPass(1)
	if err := store.BackfillAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
		t.Fatalf("BackfillAllRelationshipEvidence() error = %v\nlogs:\n%s", err, logs.String())
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("memo rows = %d, want %d", len(database.memo), twoPassPartitions)
	}
	if got := database.owedStatements(1); got != 0 {
		t.Fatalf("BackfillAllRelationshipEvidence sent %d owed statements, want 0", got)
	}
}

// TestPlanMaintenanceReopenWaveOwedReplayedExcludesThisPassMisses pins
// OwedReplayed: an admitted owed partition that is also a gate miss of this
// pass was owed by this pass's own pre-fan-in rows, not by an earlier pass.
func TestPlanMaintenanceReopenWaveOwedReplayedExcludesThisPassMisses(t *testing.T) {
	t.Parallel()
	listed := wavePartitionItems(4)
	owed := make([]maintenanceReopenOwedRow, 0, 4)
	for _, item := range listed {
		owed = append(owed, maintenanceReopenOwedRow{Partition: item.Partition, OwedSince: twoPassNow})
	}
	plan := planMaintenanceReopenWave(listed, listed[:2], owed, 0, twoPassNow)
	if len(plan.Admitted) != 4 || len(plan.DeleteOwed) != 4 {
		t.Fatalf("admitted=%d deleteOwed=%d, want 4 and 4", len(plan.Admitted), len(plan.DeleteOwed))
	}
	if plan.OwedReplayed != 2 {
		t.Fatalf("owed replayed = %d, want 2 (the two partitions this pass did not miss)", plan.OwedReplayed)
	}
}

// TestMaintenanceReopenWaveSendsOwedInsertBeforeDelete pins lock-order rule
// L3: within a domain the reopen transaction sends its owed INSERT before its
// owed DELETE, so it never holds a deleted key while it waits on a backfill
// writer's insert (see ingestion_reopen_owed.go).
func TestMaintenanceReopenWaveSendsOwedInsertBeforeDelete(t *testing.T) {
	t.Parallel()
	listed := wavePartitionItems(40)
	rows := make([][3]string, 0, len(listed))
	for _, item := range listed {
		rows = append(rows, [3]string{item.WorkItemID, item.Partition.ScopeID, item.Partition.GenerationID})
	}
	owedRows := make([][]any, 0, 10)
	for i := 30; i < 40; i++ {
		owedRows = append(owedRows, []any{listed[i].Partition.ScopeID, listed[i].Partition.GenerationID, twoPassNow.Add(-time.Hour)})
	}
	skip := map[backfill.ScopeGenerationPartition]struct{}{}
	for i := 30; i < 40; i++ {
		skip[listed[i].Partition] = struct{}{}
	}
	tx := &fakeTx{
		queryResponses: []queueFakeRows{reopenListingRows(rows...)},
		owed:           &fakeOwedState{rows: owedRows, inflight: 12},
	}
	store := NewIngestionStore(tx)
	store.Now = func() time.Time { return twoPassNow }
	if _, err := store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), nil, nil, skip); err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	insertAt, deleteAt := -1, -1
	for i, exec := range tx.execs {
		switch exec.query {
		case insertMaintenanceReopenOwedQuery:
			insertAt = i
		case deleteMaintenanceReopenOwedQuery:
			deleteAt = i
		}
	}
	if insertAt < 0 || deleteAt < 0 {
		t.Fatalf("insert at %d, delete at %d; the fixture must send both", insertAt, deleteAt)
	}
	if insertAt > deleteAt {
		t.Fatalf("owed insert sent at %d after the owed delete at %d; L3 requires INSERT then DELETE", insertAt, deleteAt)
	}
}
