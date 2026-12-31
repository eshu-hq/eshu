// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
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
	var flagged []string
	notifies := 0
	for _, exec := range tx.execs {
		switch {
		case exec.query == flagInFlightRelationshipReplayQuery:
			flagged = append(flagged, exec.args[1].([]string)...)
		case exec.query == deleteMaintenanceReopenOwedQuery:
			scopes := exec.args[1].([]string)
			deleted = append(deleted, scopes...)
		case exec.query == insertMaintenanceReopenOwedQuery:
			t.Fatalf("unexpected owed insert: nothing was deferred")
		case strings.Contains(exec.query, "pg_notify"):
			notifies++
		default:
			reopened = append(reopened, []string(exec.args[1].(array.StringArray))...)
		}
	}
	if notifies != 1 {
		t.Fatalf("pg_notify execs = %d, want 1 coalesced notify", notifies)
	}
	// #12724: every owed partition's in-flight items are flagged for replay
	// before its owed row is cleared, the listed one and the gone one alike.
	if strings.Join(flagged, ",") != "scope-a,scope-gone" {
		t.Fatalf("in-flight replay flagged partitions = %v, want the owed set [scope-a scope-gone]", flagged)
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
	if reopenExecs, reopenedItems, notifies := countReopenAndNotifyExecs(tx.execs); reopenExecs != 1 || reopenedItems != 30 || notifies != 1 || len(tx.execs) != 2 {
		t.Fatalf("execs=%d reopenExecs=%d reopenedItems=%d notifies=%d, want 2 total (1 batch of 30 + 1 coalesced pg_notify, no owed write)", len(tx.execs), reopenExecs, reopenedItems, notifies)
	}
}

// TestMaintenanceReopenRollbackLeavesOwedUnchanged fails a pass after pass 1
// recorded owed rows: the rolled-back pass must leave the owed set exactly as
// pass 1 committed it, so the next pass still owes those replays.
func TestMaintenanceReopenRollbackLeavesOwedUnchanged(t *testing.T) {
	_ = logging.CaptureStandardLogger(t)

	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC) }
	database.setPass(1)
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
	database.setPass(2)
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
		if exec.query != insertMaintenanceReopenOwedQuery && exec.query != deleteMaintenanceReopenOwedQuery && !strings.Contains(exec.query, "pg_notify") {
			for _, id := range []string(exec.args[1].(array.StringArray)) {
				reopens++
				if id < "wi-0020" {
					t.Fatalf("reopened %s, which is already in flight", id)
				}
			}
		}
	}
	// pool = 20 still succeeded + 20 in flight = 40; budget = 20 - 20 = 0.
	if reopens != 0 {
		t.Fatalf("reopens = %d, want 0 (counting the concurrent reopens twice would admit 10)", reopens)
	}
}
