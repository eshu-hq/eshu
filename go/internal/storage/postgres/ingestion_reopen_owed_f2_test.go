// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// #11728 F2: a whole maintenance pass publishes partition memo rows in its
// fan-in and only then opens the reopen transaction. A failure after the
// first memo commit (the reopen transaction, a later fan-in partition, or a
// process death) used to leave a memo row and no owed row, so the next pass
// memo-skipped the replay for good. The fix records the pass's owed rows
// before the fan-in starts (site A). These tests drive the real
// RunDeferredRelationshipMaintenance over the stateful twoPassDB.

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"regexp"
	"testing"
	"time"
)

var twoPassNow = time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)

// captureTwoPassLogs routes the standard logger into a buffer for the test.
func captureTwoPassLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	var logs bytes.Buffer
	log.SetOutput(&logs)
	return &logs
}

// runTwoPass runs pass n and fails the test unless the error matches wantErr.
func runTwoPass(t *testing.T, store IngestionStore, database *twoPassDB, n int, wantErr bool, logs *bytes.Buffer) {
	t.Helper()
	database.setPass(n)
	err := store.RunDeferredRelationshipMaintenance(context.Background(), nil, nil)
	if wantErr && err == nil {
		t.Fatalf("pass %d error = nil, want the injected failure", n)
	}
	if !wantErr && err != nil {
		t.Fatalf("pass %d error = %v\nunknown=%v\nlogs:\n%s", n, err, database.unknown, logs.String())
	}
}

// assertReplayedWithin drains and runs passes from..to and fails unless every
// listed item of the given partitions reopened in one of them (or is already
// in replayed) and the owed set ends empty.
func assertReplayedWithin(t *testing.T, store IngestionStore, database *twoPassDB, from, to int, partitions []int, replayed map[string]bool, logs *bytes.Buffer) {
	t.Helper()
	if replayed == nil {
		replayed = map[string]bool{}
	}
	for pass := from; pass <= to; pass++ {
		database.drain()
		runTwoPass(t, store, database, pass, false, logs)
		for _, id := range database.reopened[pass] {
			replayed[id] = true
		}
	}
	for _, i := range partitions {
		for _, id := range []string{fmt.Sprintf("wi-dm-%02d", i), fmt.Sprintf("wi-ci-%02d", i)} {
			if !replayed[id] {
				t.Fatalf("%s never reopened in passes %d..%d: the replay was dropped\nlogs:\n%s", id, from, to, logs.String())
			}
		}
	}
	if got := len(database.owed); got != 0 {
		t.Fatalf("owed rows after pass %d = %d, want 0", to, got)
	}
}

func allTwoPassPartitions() []int {
	all := make([]int, twoPassPartitions)
	for i := range all {
		all[i] = i
	}
	return all
}

// TestMaintenanceReopenFailedReopenTxLeavesReplayOwed is the F2 probe as a
// normal test. Pass 1's fan-in publishes 25 memo rows, then its reopen
// transaction fails. The owed rows written before the fan-in survive, so pass
// 2 replays 12 per domain although every partition is now a memo hit with no
// new evidence, and every item replays within ceil(25/12)+1 passes.
func TestMaintenanceReopenFailedReopenTxLeavesReplayOwed(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }

	database.failReopenExecPass = 1
	runTwoPass(t, store, database, 1, true, logs)
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d published before the reopen failed", len(database.memo), twoPassPartitions)
	}
	if len(database.reopened[1]) != 0 {
		t.Fatalf("failed pass 1 committed %d reopens, want 0", len(database.reopened[1]))
	}
	if got := len(database.owed); got != 2*twoPassPartitions {
		t.Fatalf("F2: owed rows after the failed pass 1 = %d, want %d (every changed partition owed in both domains before the fan-in)", got, 2*twoPassPartitions)
	}
	runTwoPass(t, store, database, 2, false, logs)
	if got := len(database.reopened[2]); got != 2*12 {
		t.Fatalf("F2: pass 2 reopened %d rows, want 24 (12 owed partitions per domain)\nlogs:\n%s", got, logs.String())
	}
	replayed := map[string]bool{}
	for _, id := range database.reopened[2] {
		replayed[id] = true
	}
	assertReplayedWithin(t, store, database, 3, 4, allTwoPassPartitions(), replayed, logs)
}

// TestMaintenanceReopenPartialFanInFailureLeavesReplayOwed fails the fan-in
// after some partitions published their memo rows: the reopen never starts.
// The published partitions are memo hits with no new evidence on the next
// pass, and must still replay.
func TestMaintenanceReopenPartialFanInFailureLeavesReplayOwed(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTwoPassDB()
	store := NewIngestionStoreWithMaintenanceConfig(database, 0, 1)
	store.Now = func() time.Time { return twoPassNow }

	database.failMemoUpsertPass, database.failMemoUpsertAt = 1, 11
	runTwoPass(t, store, database, 1, true, logs)
	published := make([]int, 0, twoPassPartitions)
	for i := 0; i < twoPassPartitions; i++ {
		if _, ok := database.memo[twoPassPartitionKey(i)]; ok {
			published = append(published, i)
		}
	}
	if len(published) == 0 || len(published) == twoPassPartitions {
		t.Fatalf("pass 1 published %d memo rows, want a partial fan-in", len(published))
	}
	if len(database.reopened[1]) != 0 {
		t.Fatalf("pass 1 reopened %d rows; the reopen must not start after a fan-in failure", len(database.reopened[1]))
	}
	assertReplayedWithin(t, store, database, 2, 5, published, nil, logs)
}

// TestMaintenanceReopenOwedRecordedBeforeAnyMemo pins the order: the first
// owed insert of a pass precedes its first memo upsert, and a failing owed
// insert stops the pass before any memo row is published.
func TestMaintenanceReopenOwedRecordedBeforeAnyMemo(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }
	runTwoPass(t, store, database, 1, false, logs)
	firstOwed, firstMemo := -1, -1
	for i, event := range database.events[1] {
		if firstOwed < 0 && event == "owed_insert_autocommit" {
			firstOwed = i
		}
		if firstMemo < 0 && event == "memo_upsert" {
			firstMemo = i
		}
	}
	if firstOwed < 0 || firstMemo < 0 || firstOwed > firstMemo {
		t.Fatalf("first owed insert at %d, first memo upsert at %d; want an owed insert before any memo\nevents=%v", firstOwed, firstMemo, database.events[1])
	}

	failing := newTwoPassDB()
	failingStore := NewIngestionStore(failing)
	failingStore.Now = func() time.Time { return twoPassNow }
	failing.failOwedAutocommitPass = 1
	runTwoPass(t, failingStore, failing, 1, true, logs)
	if len(failing.memo) != 0 || len(failing.reopened[1]) != 0 {
		t.Fatalf("owed insert failure left memo=%d reopened=%d, want 0 and 0", len(failing.memo), len(failing.reopened[1]))
	}
}

var owedReplayedLine = regexp.MustCompile(`(deployment_mapping|code_import_repo_edge)_reopened count=\d+ .* owed_replayed=(\d+) `)

// owedReplayedSince returns each domain's owed_replayed value from the log
// text after offset.
func owedReplayedSince(logs *bytes.Buffer, offset int) map[string]string {
	got := map[string]string{}
	for _, match := range owedReplayedLine.FindAllStringSubmatch(logs.String()[offset:], -1) {
		got[match[1]] = match[2]
	}
	return got
}

// TestMaintenanceReopenOwedReplayedCountsOnlyDebtFromEarlierPasses pins
// OwedReplayed: a clean first pass replays nothing owed (its own changed
// partitions are owed by this pass's site A rows, not by an earlier pass),
// and the F2 recovery pass counts the partitions it replays from debt.
func TestMaintenanceReopenOwedReplayedCountsOnlyDebtFromEarlierPasses(t *testing.T) {
	logs := captureTwoPassLogs(t)
	clean := newTwoPassDB()
	cleanStore := NewIngestionStore(clean)
	cleanStore.Now = func() time.Time { return twoPassNow }
	runTwoPass(t, cleanStore, clean, 1, false, logs)
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if got := owedReplayedSince(logs, 0)[domain]; got != "0" {
			t.Fatalf("clean first pass %s owed_replayed = %q, want 0\nlogs:\n%s", domain, got, logs.String())
		}
	}

	failed := newTwoPassDB()
	failedStore := NewIngestionStore(failed)
	failedStore.Now = func() time.Time { return twoPassNow }
	failed.failReopenExecPass = 1
	runTwoPass(t, failedStore, failed, 1, true, logs)
	offset := logs.Len()
	runTwoPass(t, failedStore, failed, 2, false, logs)
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if got := owedReplayedSince(logs, offset)[domain]; got != "12" {
			t.Fatalf("F2 recovery pass %s owed_replayed = %q, want 12\nlogs:\n%s", domain, got, logs.String()[offset:])
		}
	}
}
