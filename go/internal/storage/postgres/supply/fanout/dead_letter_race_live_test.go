// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// deadLetterHoldRow locks one work item row in an open transaction, so the
// callers that race for it queue behind one lock; release commits it.
func deadLetterHoldRow(t *testing.T, ctx context.Context, db *sql.DB, id string) (release func()) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM fact_work_items WHERE work_item_id = $1 FOR UPDATE`, id); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	return func() {
		if err := tx.Commit(); err != nil {
			t.Errorf("release row lock: %v", err)
		}
	}
}

// deadLetterAwaitLockWaiters waits until want backends of this database are
// blocked on a lock, so the release starts every racer from the same point.
func deadLetterAwaitLockWaiters(t *testing.T, ctx context.Context, db *sql.DB, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Logf("only %d of %d racers blocked on the row lock after 10s; checking the outcome anyway", waiting, want)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestReopenHolderDeadLetterTwoConcurrentReopensMoveItOnceLive proves two fan-outs
// that reach one dead holder at once move it once: the first reopens it and
// the second, re-reading the locked row, sees a queued item and is a no-op.
func TestReopenHolderDeadLetterTwoConcurrentReopensMoveItOnceLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	store := deadLetterStore(db)
	fanOutSeedScope(t, ctx, db, "holder-race", "g1")
	id := fanOutSeedItem(t, ctx, db, "holder-race", "g1")
	deadLetterSeed(t, ctx, db, id, supplychaincore.SupplyChainImpactFanOutFailureClass)

	release := deadLetterHoldRow(t, ctx, db, id)
	results := make([]supplychaincore.FanOutReopen, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			origin := supplychaincore.FanOutOrigin{SourceScopeID: fmt.Sprintf("scope:racer-%d", i), SourceGenerationID: "g", SourceIntentID: "i"}
			results[i], errs[i] = store.ReopenHolderDetailed(ctx, "holder-race", origin)
		}(i)
	}
	deadLetterAwaitLockWaiters(t, ctx, db, 2)
	release()
	wg.Wait()

	counts := map[supplychaincore.FanOutOutcome]int{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racer %d error = %v", i, err)
		}
		counts[results[i].Outcome]++
	}
	if counts[supplychaincore.FanOutDeadLetterReopened] != 1 || counts[supplychaincore.FanOutPendingNoop] != 1 {
		t.Fatalf("outcomes = %v, want one dead_letter_reopened and one pending_noop", results)
	}
	assertGenuineReopen(t, deadLetterRead(t, ctx, db, id))
}

// TestReopenHolderDeadLetterInsideTheCallersTransactionLive proves the #10055
// commit-skew fence's in-transaction reopen covers a dead letter too: the
// reopen is invisible until the caller commits and vanishes on rollback.
func TestReopenHolderDeadLetterInsideTheCallersTransactionLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	for _, commit := range []bool{true, false} {
		scope := fmt.Sprintf("holder-tx-%v", commit)
		fanOutSeedScope(t, ctx, db, scope, "g1")
		id := fanOutSeedItem(t, ctx, db, scope, "g1")
		deadLetterSeed(t, ctx, db, id, "reducer_handler_timeout")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := supplyfanout.ReopenSupplyChainImpactHolderInTransaction(ctx, postgres.SQLTx{Tx: tx}, scope, "scope:retracted", "g-retracted", deadLetterNow); err != nil {
			_ = tx.Rollback()
			t.Fatalf("in-transaction reopen: %v", err)
		}
		if outside := deadLetterRead(t, ctx, db, id); outside.status != "dead_letter" {
			_ = tx.Rollback()
			t.Fatalf("before commit another session sees %q, want dead_letter", outside.status)
		}
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			assertGenuineReopen(t, deadLetterRead(t, ctx, db, id))
			continue
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if got := deadLetterRead(t, ctx, db, id); got.status != "dead_letter" || got.attempts != 4 || !got.hasStamp {
			t.Fatalf("after rollback row = %+v, want the dead letter unchanged", got)
		}
	}
}
