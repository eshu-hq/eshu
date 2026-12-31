// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recovery

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestRefinalizeRetirementBlocksReducerClaimBatchUntilCommit(t *testing.T) {
	for _, status := range []string{"pending", "retrying", "claimed", "running"} {
		t.Run(status, func(t *testing.T) {
			database, ctx := refinalizeRebuildResetLiveDB(t)
			suffix := testSuffix(t)
			scopeID, activeGeneration, _ := refinalizeResetScope(t, ctx, database, suffix)
			workItemID := seedRefinalizeResetReducerWork(t, ctx, database, scopeID, activeGeneration, "claim-fence-"+status, status)
			if status == "claimed" || status == "running" {
				armLiveLease(t, ctx, database, workItemID, -time.Minute)
			}
			seedActiveRelationshipGeneration(t, ctx, database, activeGeneration, scopeID)

			retired := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseRecovery := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(releaseRecovery)
			racingDB := &refinalizeRetirementPauseDB{SQLDB: SQLDB{DB: database}, retired: retired, release: release}
			recoveryDone := make(chan error, 1)
			go func() {
				_, err := NewRecoveryStore(racingDB).RefinalizeScopeProjections(ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeID}}, time.Now().UTC())
				recoveryDone <- err
			}()

			select {
			case <-retired:
			case err := <-recoveryDone:
				t.Fatalf("refinalize completed before retirement pause: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("refinalize did not reach retirement pause")
			}

			claimConn, err := database.Conn(ctx)
			if err != nil {
				t.Fatalf("open dedicated claim connection: %v", err)
			}
			defer func() { _ = claimConn.Close() }()
			queue := reducerqueue.NewReducerQueue(claimFenceConn{Conn: claimConn}, "claim-fence-worker", time.Minute)
			queue.ClaimDomain = reducer.DomainCodeCallMaterialization
			// ClaimBatch uses FOR UPDATE SKIP LOCKED, so while recovery holds
			// FOR NO KEY UPDATE on workItemID it must skip the fenced row
			// immediately without blocking and return zero intents.
			duringFence, claimErr := queue.ClaimBatch(ctx, 1)
			if claimErr != nil {
				releaseRecovery()
				<-recoveryDone
				t.Fatalf("ClaimBatch during recovery fence error = %v, want nil", claimErr)
			}
			if len(duringFence) != 0 {
				releaseRecovery()
				<-recoveryDone
				t.Fatalf("ClaimBatch claimed fenced row before recovery commit: intents=%#v", duringFence)
			}

			releaseRecovery()
			if err := <-recoveryDone; err != nil {
				t.Fatalf("RefinalizeScopeProjections() error = %v", err)
			}
			if got := relationshipGenerationStatus(t, ctx, database, activeGeneration); got != "superseded" {
				t.Fatalf("relationship generation status = %q, want superseded", got)
			}
			afterCommit, claimErr := queue.ClaimBatch(ctx, 1)
			if claimErr != nil {
				t.Fatalf("ClaimBatch() error after recovery commit = %v", claimErr)
			}
			if len(afterCommit) != 1 || afterCommit[0].IntentID != workItemID {
				t.Fatalf("ClaimBatch() intents = %#v, want only %q", afterCommit, workItemID)
			}
		})
	}
}

func TestConcurrentRefinalizesSerializeWithoutDeadlock(t *testing.T) {
	database, ctx := refinalizeRebuildResetLiveDB(t)
	suffix := testSuffix(t)
	scopeID, activeGeneration, _ := refinalizeResetScope(t, ctx, database, suffix)
	seedRefinalizeResetReducerWork(t, ctx, database, scopeID, activeGeneration, "concurrent-fence", "pending")
	seedActiveRelationshipGeneration(t, ctx, database, activeGeneration, scopeID)

	firstConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open first recovery connection: %v", err)
	}
	defer func() { _ = firstConn.Close() }()
	var firstPID int
	if err := firstConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&firstPID); err != nil {
		t.Fatalf("read first recovery backend pid: %v", err)
	}

	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFirst := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFirst)
	firstDone := make(chan error, 1)
	go func() {
		_, err := NewRecoveryStore(&refinalizeRowLockPauseDB{
			beginner: claimFenceConn{Conn: firstConn}, locked: locked, release: release,
		}).RefinalizeScopeProjections(ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeID}}, time.Now().UTC())
		firstDone <- err
	}()
	select {
	case <-locked:
	case err := <-firstDone:
		t.Fatalf("first refinalize completed before lock pause: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("first refinalize did not acquire row-lock fence")
	}

	secondConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open second recovery connection: %v", err)
	}
	defer func() { _ = secondConn.Close() }()
	var secondPID int
	if err := secondConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&secondPID); err != nil {
		t.Fatalf("read second recovery backend pid: %v", err)
	}
	secondDone := make(chan error, 1)
	go func() {
		_, err := NewRecoveryStore(claimFenceConn{Conn: secondConn}).RefinalizeScopeProjections(ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeID}}, time.Now().UTC())
		secondDone <- err
	}()
	assertBackendBlockedByPID(t, ctx, database, secondPID, firstPID)

	releaseFirst()
	for _, done := range []<-chan error{firstDone, secondDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("concurrent RefinalizeScopeProjections() error = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("concurrent refinalizes did not serialize within 10s")
		}
	}
}

type claimFenceConn struct{ *sql.Conn }

func (c claimFenceConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.Conn.QueryContext(ctx, query, args...)
}

// Begin opens the transaction on the dedicated connection. RefinalizeScopeProjections
// requires a db.Beginner; without this the second recovery in
// TestConcurrentRefinalizesSerializeWithoutDeadlock failed at once with "database
// must support Begin" instead of waiting on the fence from the backend whose pid
// the test watches (#7479).
func (c claimFenceConn) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return SQLTx{Tx: tx}, nil
}

type refinalizeRetirementPauseDB struct {
	SQLDB
	retired chan<- struct{}
	release <-chan struct{}
}

func (d *refinalizeRetirementPauseDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &refinalizeRetirementPauseTx{Transaction: tx, retired: d.retired, release: d.release}, nil
}

type refinalizeRetirementPauseTx struct {
	db.Transaction
	retired chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func (t *refinalizeRetirementPauseTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := t.Transaction.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(query, "UPDATE relationship_generations") {
		t.once.Do(func() { close(t.retired) })
		select {
		case <-t.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return result, err
}

type refinalizeRowLockPauseDB struct {
	beginner db.Beginner
	locked   chan<- struct{}
	release  <-chan struct{}
}

func (d *refinalizeRowLockPauseDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.beginner.(db.Queryer).QueryContext(ctx, query, args...)
}

func (d *refinalizeRowLockPauseDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.beginner.(db.ExecQueryer).ExecContext(ctx, query, args...)
}

func (d *refinalizeRowLockPauseDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &refinalizeRowLockPauseTx{Transaction: tx, locked: d.locked, release: d.release}, nil
}

type refinalizeRowLockPauseTx struct {
	db.Transaction
	locked  chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func isRowLockFenceQuery(query string) bool {
	return strings.Contains(query, "FOR NO KEY UPDATE") && strings.Contains(query, "fact_work_items")
}

func (t *refinalizeRowLockPauseTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := t.Transaction.QueryContext(ctx, query, args...)
	if err == nil && isRowLockFenceQuery(query) {
		return &pauseAfterCloseRows{Rows: rows, ctx: ctx, locked: t.locked, release: t.release, once: &t.once}, nil
	}
	return rows, err
}

type pauseAfterCloseRows struct {
	db.Rows
	ctx     context.Context
	locked  chan<- struct{}
	release <-chan struct{}
	once    *sync.Once
}

func (r *pauseAfterCloseRows) Close() error {
	err := r.Rows.Close()
	if err == nil {
		r.once.Do(func() { close(r.locked) })
		select {
		case <-r.release:
		case <-r.ctx.Done():
			return r.ctx.Err()
		}
	}
	return err
}

func assertBackendBlockedByPID(t *testing.T, ctx context.Context, database *sql.DB, waitingPID, holderPID int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		err := database.QueryRowContext(ctx,
			`SELECT $2 = ANY(pg_blocking_pids($1))`, waitingPID, holderPID,
		).Scan(&blocked)
		if err != nil {
			t.Fatalf("read pg_blocking_pids(%d): %v", waitingPID, err)
		}
		if blocked {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("backend pid %d was not blocked by holder pid %d within 5s", waitingPID, holderPID)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context canceled while waiting for pid %d to block on %d: %v", waitingPID, holderPID, ctx.Err())
		case <-ticker.C:
		}
	}
}
