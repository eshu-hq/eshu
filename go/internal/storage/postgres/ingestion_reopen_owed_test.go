// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// TestPlanMaintenanceReopenWaveDrainsOwedOldestFirst pins the overflow order:
// owed partitions are admitted before fresh misses, oldest owed_since first,
// and an owed partition the budget does not reach keeps its original
// owed_since instead of being re-stamped.
func TestPlanMaintenanceReopenWaveDrainsOwedOldestFirst(t *testing.T) {
	t.Parallel()

	listed := wavePartitionItems(40)
	base := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	now := base.Add(72 * time.Hour)
	// Partitions 30..39 owed, 39 oldest; 0..29 fresh misses.
	owed := make([]maintenanceReopenOwedRow, 0, 10)
	for i := 39; i >= 30; i-- {
		owed = append(owed, maintenanceReopenOwedRow{Partition: listed[i].Partition, OwedSince: base.Add(time.Duration(39-i) * time.Hour)})
	}
	// pool 40 + 12 in flight = 52; budget = 26 - 12 = 14.
	plan := planMaintenanceReopenWave(listed, listed[:30], owed, 12, now)
	if plan.Budget != 14 || len(plan.Admitted) != 14 {
		t.Fatalf("budget=%d admitted=%d, want 14 and 14", plan.Budget, len(plan.Admitted))
	}
	if plan.OwedReplayed != 10 {
		t.Fatalf("owed replayed = %d, want all 10 owed partitions before any fresh miss", plan.OwedReplayed)
	}
	admitted := map[string]bool{}
	for _, item := range plan.Admitted {
		admitted[item.WorkItemID] = true
	}
	for i := 30; i < 40; i++ {
		if !admitted[listed[i].WorkItemID] {
			t.Fatalf("owed %s not admitted", listed[i].WorkItemID)
		}
	}
	for i := 0; i < 4; i++ {
		if !admitted[listed[i].WorkItemID] {
			t.Fatalf("fresh miss %s not admitted in listing order", listed[i].WorkItemID)
		}
	}
	if len(plan.InsertOwed) != 26 || plan.Deferred != 26 || len(plan.OwedAfter) != 26 {
		t.Fatalf("insert=%d deferred=%d owedAfter=%d, want 26 each", len(plan.InsertOwed), plan.Deferred, len(plan.OwedAfter))
	}
	if len(plan.DeleteOwed) != 10 {
		t.Fatalf("delete owed = %d, want the 10 replayed", len(plan.DeleteOwed))
	}

	// Next pass, budget 2: only the two oldest survivors are admitted, the
	// rest keep their first owed_since (now), and nothing is re-inserted.
	owedNext := plan.OwedAfter
	later := now.Add(time.Hour)
	next := planMaintenanceReopenWave(listed, nil, owedNext, 24, later)
	if next.Budget != 8 {
		t.Fatalf("next budget = %d, want 8 (floor(64/2) - 24)", next.Budget)
	}
	if len(next.InsertOwed) != 0 {
		t.Fatalf("next re-inserted %d owed partitions, want 0", len(next.InsertOwed))
	}
	for _, row := range next.OwedAfter {
		if !row.OwedSince.Equal(now) {
			t.Fatalf("owed %v re-stamped to %v, want the first owed_since %v", row.Partition, row.OwedSince, now)
		}
	}
	if got := oldestOwedAge(next.OwedAfter, later); got != time.Hour {
		t.Fatalf("oldest owed age = %v, want 1h", got)
	}
}

// TestMaintenanceReopenOwedPartitionReopensWhileSkipSetMember pins the core
// #11728 rule: a partition the same-pass skip-set marks redundant is still
// reopened when it is owed, and its owed row is cleared.
func TestMaintenanceReopenOwedPartitionReopensWhileSkipSetMember(t *testing.T) {
	t.Parallel()

	owedSince := time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC)
	skipped := map[backfill.ScopeGenerationPartition]struct{}{
		{ScopeID: "scope-a", GenerationID: "gen-a"}: {},
		{ScopeID: "scope-b", GenerationID: "gen-b"}: {},
	}
	tx := &fakeTx{
		queryResponses: []queueFakeRows{reopenListingRows(
			[3]string{"wi-a", "scope-a", "gen-a"},
			[3]string{"wi-b", "scope-b", "gen-b"},
		)},
		// scope-a is owed; scope-gone is owed but no longer listed.
		owed: &fakeOwedState{rows: [][]any{
			{"scope-a", "gen-a", owedSince},
			{"scope-gone", "gen-gone", owedSince},
		}},
	}
	store := NewIngestionStore(tx)
	if _, err := store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), nil, nil, skipped); err != nil {
		t.Fatalf("reopen error = %v, want nil", err)
	}
	var reopened []string
	var deleted []string
	for _, exec := range tx.execs {
		switch exec.query {
		case deleteMaintenanceReopenOwedQuery:
			scopes := exec.args[1].([]string)
			deleted = append(deleted, scopes...)
		case insertMaintenanceReopenOwedQuery:
			t.Fatalf("unexpected owed insert: nothing was deferred")
		default:
			reopened = append(reopened, exec.args[1].(string))
		}
	}
	if len(reopened) != 1 || reopened[0] != "wi-a" {
		t.Fatalf("reopened = %v, want [wi-a] (owed beats the memo skip; wi-b stays skipped)", reopened)
	}
	if strings.Join(deleted, ",") != "scope-a,scope-gone" {
		t.Fatalf("owed deletes = %v, want [scope-a scope-gone] in primary-key order", deleted)
	}
}

// TestMaintenanceReopenStandaloneNilSkipSetNeverTouchesOwed pins the nil
// skip-set contract: a standalone one-shot reopens every candidate and issues
// no owed-set statement at all.
func TestMaintenanceReopenStandaloneNilSkipSetNeverTouchesOwed(t *testing.T) {
	t.Parallel()

	rows := make([][3]string, 0, 30)
	for _, item := range wavePartitionItems(30) {
		rows = append(rows, [3]string{item.WorkItemID, item.Partition.ScopeID, item.Partition.GenerationID})
	}
	tx := &fakeTx{queryResponses: []queueFakeRows{reopenListingRows(rows...)}}
	store := NewIngestionStore(tx)
	if _, err := store.reopenCodeImportRepoEdgeWorkItemsWithSkipSet(context.Background(), nil, nil, nil); err != nil {
		t.Fatalf("reopen error = %v, want nil", err)
	}
	for _, query := range tx.queries {
		if query.query == listMaintenanceReopenOwedQuery || query.query == listMaintenanceReopenInFlightQuery {
			t.Fatalf("nil skip-set issued owed-set read %q", firstLineOf(query.query))
		}
	}
	if len(tx.execs) != 30 {
		t.Fatalf("execs = %d, want 30 reopens and no owed write", len(tx.execs))
	}
}

// TestMaintenanceReopenRollbackLeavesOwedUnchanged fails a pass after pass 1
// recorded owed rows: the rolled-back pass must leave the owed set exactly as
// pass 1 committed it, so the next pass still owes those replays.
func TestMaintenanceReopenRollbackLeavesOwedUnchanged(t *testing.T) {
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	log.SetOutput(&bytes.Buffer{})

	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC) }
	database.pass = 1
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
		t.Fatalf("pass 1 error = %v", err)
	}
	before := make(map[twoPassOwedKey]time.Time, len(database.owed))
	for key, since := range database.owed {
		before[key] = since
	}
	if len(before) == 0 {
		t.Fatal("pass 1 recorded no owed rows; the fixture no longer exercises the wave")
	}
	database.drain()
	database.pass = 2
	database.failReopenExecPass = 2
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err == nil {
		t.Fatal("pass 2 error = nil, want the injected reopen failure")
	}
	if len(database.reopened[2]) != 0 {
		t.Fatalf("rolled-back pass committed %d reopens", len(database.reopened[2]))
	}
	if len(database.owed) != len(before) {
		t.Fatalf("owed rows after rollback = %d, want %d", len(database.owed), len(before))
	}
	for key, since := range before {
		if got, ok := database.owed[key]; !ok || !got.Equal(since) {
			t.Fatalf("owed row %v changed by a rolled-back pass", key)
		}
	}
}

// TestMaintenanceReopenF2ProbeFailedFirstReopenTx is the F2 probe from the
// #11728 ruling: pass 1's fan-in publishes the memo rows in its own
// transaction, then pass 1's reopen transaction fails, so neither a reopen
// nor an owed row commits. Pass 2 then sees every partition as a memo hit
// with no new evidence. The probe asks whether pass 2 still replays.
//
// Opt-in (ESHU_11728_F2_PROBE=1): the ruling forbids fixing F2 before its
// own ruling, and the probe is RED on this branch, so it must not fail the
// default suite.
func TestMaintenanceReopenF2ProbeFailedFirstReopenTx(t *testing.T) {
	if os.Getenv("ESHU_11728_F2_PROBE") == "" {
		t.Skip("F2 probe (#11728): set ESHU_11728_F2_PROBE=1; RED by design until the stacked F2 fix lands")
	}
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	var logs bytes.Buffer
	log.SetOutput(&logs)

	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC) }
	database.pass = 1
	database.failReopenExecPass = 1
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err == nil {
		t.Fatal("pass 1 error = nil, want the injected reopen failure")
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d published before the reopen failed", len(database.memo), twoPassPartitions)
	}
	if len(database.owed) != 0 || len(database.reopened[1]) != 0 {
		t.Fatalf("failed pass 1 committed owed=%d reopened=%d, want 0 and 0", len(database.owed), len(database.reopened[1]))
	}
	database.pass = 2
	if err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil); err != nil {
		t.Fatalf("pass 2 error = %v", err)
	}
	if got := len(database.reopened[2]); got == 0 {
		t.Fatalf("F2 RED: pass 2 reopened 0 rows after pass 1's reopen transaction failed post-memo-publication; "+
			"the owed debt was never recorded and the memo skip-set erases it\nlogs:\n%s", logs.String())
	}
}

// TestMaintenanceReopenWaveCountsCommittedConcurrentReopenOnce models a
// concurrent pass that committed reopens between this pass's succeeded
// listing and its in-flight read: those rows appear in both. They must count
// once (in flight), or the pool doubles and the budget overshoots.
func TestMaintenanceReopenWaveCountsCommittedConcurrentReopenOnce(t *testing.T) {
	t.Parallel()

	rows := make([][3]string, 0, 40)
	var concurrent []string
	for i, item := range wavePartitionItems(40) {
		rows = append(rows, [3]string{item.WorkItemID, item.Partition.ScopeID, item.Partition.GenerationID})
		if i < 20 {
			concurrent = append(concurrent, item.WorkItemID)
		}
	}
	tx := &fakeTx{
		queryResponses: []queueFakeRows{reopenListingRows(rows...)},
		owed:           &fakeOwedState{inflightIDs: concurrent},
	}
	store := NewIngestionStore(tx)
	if _, err := store.reopenDeploymentMappingWorkItemsWithSkipSet(context.Background(), nil, nil, map[backfill.ScopeGenerationPartition]struct{}{}); err != nil {
		t.Fatalf("reopen error = %v, want nil", err)
	}
	reopens := 0
	for _, exec := range tx.execs {
		if exec.query != insertMaintenanceReopenOwedQuery && exec.query != deleteMaintenanceReopenOwedQuery {
			reopens++
			if id := exec.args[1].(string); id < "wi-0020" {
				t.Fatalf("reopened %s, which is already in flight", id)
			}
		}
	}
	// pool = 20 still succeeded + 20 in flight = 40; budget = 20 - 20 = 0.
	if reopens != 0 {
		t.Fatalf("reopens = %d, want 0 (counting the concurrent reopens twice would admit 10)", reopens)
	}
}
