// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type interceptingSweepDB struct {
	raw     *sql.DB
	inner   postgres.SQLDB
	mu      sync.Mutex
	lockPID int
	onQuery func(ctx context.Context, query string) error
	onBegin func(ctx context.Context) error
}

func newInterceptingSweepDB(raw *sql.DB, onQuery func(ctx context.Context, query string) error) *interceptingSweepDB {
	return &interceptingSweepDB{
		raw:     raw,
		inner:   postgres.SQLDB{DB: raw},
		onQuery: onQuery,
	}
}

func (d *interceptingSweepDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if d.onQuery != nil {
		if err := d.onQuery(ctx, query); err != nil {
			return nil, err
		}
	}
	return d.inner.QueryContext(ctx, query, args...)
}

func (d *interceptingSweepDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.inner.ExecContext(ctx, query, args...)
}

func (d *interceptingSweepDB) Begin(ctx context.Context) (db.Transaction, error) {
	if d.onBegin != nil {
		if err := d.onBegin(ctx); err != nil {
			return nil, err
		}
	}
	return d.inner.Begin(ctx)
}

func (d *interceptingSweepDB) Conn(ctx context.Context) (*sql.Conn, error) {
	conn, err := d.raw.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var pid int
	if err := conn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		_ = conn.Close()
		return nil, err
	}
	d.mu.Lock()
	d.lockPID = pid
	d.mu.Unlock()
	return conn, nil
}

func (d *interceptingSweepDB) backendPID() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lockPID
}

func activateSingleCVEScope(t *testing.T, ctx context.Context, rawDB *sql.DB, now time.Time, scopeID, genID, factID, cveID string) {
	t.Helper()
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin activate scope %s: %v", scopeID, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ($1, 'vulnerability_intelligence', 'vulnerability_intelligence', $1, 'vulnerability_intelligence', $1, $2, $2, 'active', NULL)
		ON CONFLICT (scope_id) DO NOTHING`, scopeID, now); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO scope_generations
		(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ($1, $2, 'schedule', $3, $3, 'pending')`, scopeID, genID, now); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert gen %s: %v", genID, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		VALUES ($1, $2, $3, 'vulnerability.cve', $1, 'vulnerability_intelligence', $1, $4, $4, FALSE,
		        jsonb_build_object('cve_id', $5::text, 'source', 'nvd', 'severity_label', 'HIGH', 'cvss_score', 8.5), fact_domain_family('vulnerability.cve'))`,
		factID, scopeID, genID, now, cveID); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert fact %s: %v", factID, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'active' WHERE generation_id = $1`, genID); err != nil {
		_ = tx.Rollback()
		t.Fatalf("activate gen %s: %v", genID, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		_ = tx.Rollback()
		t.Fatalf("flip scope %s: %v", scopeID, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit scope %s: %v", scopeID, err)
	}
}

// proveSweepLockTerminationFenceAndKeepAliveCancel proves both halves of P1-2:
//  1. Terminating Replica A's pinned sweep-flight lock backend after
//     flushBatch(true) while Replica B acquires the lock, advances sweep_id,
//     and commits new dirty marks causes Replica A's catchup drain to hit the
//     (contract_version, sweep_id) fence and abort WITHOUT deleting any dirty
//     marks.
//  2. When keep-alive SELECT 1 fails on a terminated lock backend, sweep_lock
//     cancels lockCtx immediately with a descriptive cause error.
func proveSweepLockTerminationFenceAndKeepAliveCancel(
	t *testing.T,
	ctx context.Context,
	rawDB *sql.DB,
	now time.Time,
) {
	t.Helper()

	// Part A: Sweep-epoch fence on catchup drain after flushBatch(true).
	activateSingleCVEScope(t, ctx, rawDB, now, "vuln-intel://proof/fence-d1", "generation:fence-d1", "fence-fact-d1", "CVE-2026-88001")

	pausedAtCatchup := make(chan struct{})
	resumeReplicaA := make(chan struct{})
	var pauseOnce sync.Once
	wrapA := newInterceptingSweepDB(rawDB, func(_ context.Context, query string) error {
		if query == rollup.DirtyQueueSnapshotSQL {
			pauseOnce.Do(func() {
				close(pausedAtCatchup)
				<-resumeReplicaA
			})
		}
		return nil
	})
	storeA := rollup.NewStoreWithExecQueryer(wrapA)
	storeA.BatchSize = 1000

	var (
		resA rollup.SweepResult
		errA error
		wgA  sync.WaitGroup
	)
	wgA.Add(1)
	go func() {
		defer wgA.Done()
		resA, errA = storeA.RunFullSweep(ctx)
	}()

	select {
	case <-pausedAtCatchup:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for Replica A to reach post-flushBatch catchup")
	}

	pidA := wrapA.backendPID()
	if pidA <= 0 {
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatalf("invalid Replica A lock backend pid %d", pidA)
	}
	if _, err := rawDB.ExecContext(ctx, `SELECT pg_terminate_backend($1)`, pidA); err != nil {
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatalf("pg_terminate_backend(%d): %v", pidA, err)
	}

	connB, err := rawDB.Conn(ctx)
	if err != nil {
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatalf("open Replica B conn: %v", err)
	}
	var lockedB bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := connB.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, rollup.RollupSweepFlightLockKey).Scan(&lockedB); err != nil {
			_ = connB.Close()
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("Replica B try lock: %v", err)
		}
		if lockedB {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !lockedB {
		_ = connB.Close()
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatal("Replica B could not acquire sweep-flight lock after terminating Replica A backend")
	}
	var sweepIDB int64
	var cursorB string
	if err := connB.QueryRowContext(ctx, rollup.StateStartSweepSQL, rollup.ContractVersion).Scan(&sweepIDB, &cursorB); err != nil {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatalf("Replica B advance sweep_id: %v", err)
	}
	activateSingleCVEScope(t, ctx, rawDB, now, "vuln-intel://proof/fence-d2", "generation:fence-d2", "fence-fact-d2", "CVE-2026-88002")

	var dirtyBefore int64
	if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM advisory_catalog_dirty_scopes`).Scan(&dirtyBefore); err != nil || dirtyBefore < 2 {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		close(resumeReplicaA)
		wgA.Wait()
		t.Fatalf("dirty count before Replica A resume = %d (err=%v), want >= 2", dirtyBefore, err)
	}

	close(resumeReplicaA)
	wgA.Wait()
	if errA != nil {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		t.Fatalf("Replica A RunFullSweep returned unexpected error = %v (want clean fenced SkippedLockBusy)", errA)
	}
	if !resA.SkippedLockBusy || resA.Completed {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		t.Fatalf("Replica A RunFullSweep = %+v, want SkippedLockBusy=true Completed=false", resA)
	}
	var dirtyAfter int64
	if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM advisory_catalog_dirty_scopes`).Scan(&dirtyAfter); err != nil {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		t.Fatalf("count dirty scopes after Replica A abort: %v", err)
	}
	if dirtyAfter != dirtyBefore {
		_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
		_ = connB.Close()
		t.Fatalf("fenced Replica A deleted dirty rows: before=%d after=%d", dirtyBefore, dirtyAfter)
	}

	_, _ = connB.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey)
	_ = connB.Close()

	plainStore := rollup.NewStore(rawDB)
	if _, err := plainStore.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("post-fence DrainDirtyScopes: %v", err)
	}

	// Part B: Keep-alive SELECT 1 failure cancels lockCtx immediately.
	reachedStream := make(chan struct{})
	var streamOnce sync.Once
	wrapKA := newInterceptingSweepDB(rawDB, func(qctx context.Context, query string) error {
		if query == rollup.FullSweepStreamQuery {
			streamOnce.Do(func() { close(reachedStream) })
			select {
			case <-qctx.Done():
				return qctx.Err()
			case <-time.After(5 * time.Second):
				return fmt.Errorf("timed out waiting for lockCtx cancellation after keep-alive failure")
			}
		}
		return nil
	})
	storeKA := rollup.NewStoreWithExecQueryer(wrapKA)
	storeKA.SweepLockKeepAliveInterval = 20 * time.Millisecond

	var (
		resKA rollup.SweepResult
		errKA error
		wgKA  sync.WaitGroup
	)
	wgKA.Add(1)
	go func() {
		defer wgKA.Done()
		resKA, errKA = storeKA.RunFullSweep(ctx)
	}()

	select {
	case <-reachedStream:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for keep-alive test to reach FullSweepStreamQuery")
	}
	if _, err := rawDB.ExecContext(ctx, `SELECT pg_terminate_backend($1)`, wrapKA.backendPID()); err != nil {
		t.Fatalf("pg_terminate_backend for keep-alive test: %v", err)
	}
	wgKA.Wait()
	if errKA == nil || !strings.Contains(errKA.Error(), "sweep-flight lock keep-alive failed") || resKA.Completed {
		t.Fatalf("keep-alive termination result = (%+v, %v), want keep-alive failure error and Completed=false", resKA, errKA)
	}
	t.Logf("P1-2 live proof PASS: fenced Replica A preserved %d/%d dirty rows across sweep_id %d->%d; keep-alive cancel err=%v",
		dirtyAfter, dirtyBefore, resA.SweepID, sweepIDB, errKA)
}

// proveZombieSweepFencedByExternalDrain proves P1-1:
//  1. Replica A starts RunFullSweep (sweep_id = S) with the default 30s
//     keep-alive interval (so keep-alive has not fired) and opens/scans its
//     FullSweepStreamQuery snapshot BEFORE advisory K exists.
//  2. Scope X commits advisory K ("CVE-2026-00001Z", strictly inside Replica
//     A's first batch range), emitting dirty mark seq = D.
//  3. Replica A's pinned sweep-flight lock backend is terminated via
//     pg_terminate_backend, releasing RollupSweepFlightLockKey while Replica
//     A's lockCtx remains uncancelled.
//  4. External DrainDirtyScopes (NOT RunFullSweep) acquires the free lock,
//     recomputes & upserts K, deletes dirty mark seq = D, AND bumps sweep_id
//     via StateBumpSweepEpochSQL.
//  5. Zombie Replica A resumes commitSweepBatch with stale sweep_id = S and
//     MUST hit the (contract_version, sweep_id) fence (SkippedLockBusy=true,
//     Completed=false) rather than deleting newly drained K via
//     DeleteStaleRollupRangeSQL.
func proveZombieSweepFencedByExternalDrain(
	t *testing.T,
	ctx context.Context,
	rawDB *sql.DB,
	now time.Time,
) {
	t.Helper()
	t.Run("zombie_sweep_fenced_by_external_drain", func(t *testing.T) {
		const targetKey = "CVE-2026-00001Z"

		pausedBeforeCommit := make(chan struct{})
		resumeReplicaA := make(chan struct{})
		var (
			sawStreamMu sync.Mutex
			sawStream   bool
			pauseOnce   sync.Once
		)
		wrapA := newInterceptingSweepDB(rawDB, func(_ context.Context, query string) error {
			if query == rollup.FullSweepStreamQuery {
				sawStreamMu.Lock()
				sawStream = true
				sawStreamMu.Unlock()
			}
			return nil
		})
		wrapA.onBegin = func(_ context.Context) error {
			sawStreamMu.Lock()
			ready := sawStream
			sawStreamMu.Unlock()
			if ready {
				pauseOnce.Do(func() {
					close(pausedBeforeCommit)
					<-resumeReplicaA
				})
			}
			return nil
		}
		storeA := rollup.NewStoreWithExecQueryer(wrapA)
		storeA.BatchSize = 1000
		// Default 30s keep-alive so lockCtx stays uncancelled across backend drop.

		var (
			resA rollup.SweepResult
			errA error
			wgA  sync.WaitGroup
		)
		wgA.Add(1)
		go func() {
			defer wgA.Done()
			resA, errA = storeA.RunFullSweep(ctx)
		}()

		select {
		case <-pausedBeforeCommit:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for Replica A to pause before commitSweepBatch")
		}

		plainStore := rollup.NewStore(rawDB)
		stateBefore, err := plainStore.ReadState(ctx)
		if err != nil {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("read state before external drain: %v", err)
		}

		activateSingleCVEScope(t, ctx, rawDB, now, "vuln-intel://proof/p1-1-zombie-fence", "generation:p1-1-zombie-fence", "p1-1-fact-k", targetKey)

		pidA := wrapA.backendPID()
		if pidA <= 0 {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("invalid Replica A lock backend pid %d", pidA)
		}
		if _, err := rawDB.ExecContext(ctx, `SELECT pg_terminate_backend($1)`, pidA); err != nil {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("pg_terminate_backend(%d): %v", pidA, err)
		}

		var drainRes rollup.DrainResult
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			drainRes, err = plainStore.DrainDirtyScopes(ctx)
			if err != nil {
				close(resumeReplicaA)
				wgA.Wait()
				t.Fatalf("external DrainDirtyScopes after lock termination: %v", err)
			}
			if !drainRes.SkippedLockBusy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if drainRes.SkippedLockBusy || drainRes.DirtyRowsDrained < 1 || drainRes.Upserted < 1 {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("external DrainDirtyScopes = %+v, want SkippedLockBusy=false DirtyRowsDrained>=1 Upserted>=1", drainRes)
		}

		var countAfterDrain int
		if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM advisory_catalog_rollup WHERE advisory_key = $1`, targetKey).Scan(&countAfterDrain); err != nil || countAfterDrain != 1 {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("rollup count for %s after DrainDirtyScopes = %d (err=%v), want 1", targetKey, countAfterDrain, err)
		}
		var dirtyRemaining int64
		if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM advisory_catalog_dirty_scopes`).Scan(&dirtyRemaining); err != nil || dirtyRemaining != 0 {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("dirty rows remaining after DrainDirtyScopes = %d (err=%v), want 0", dirtyRemaining, err)
		}

		stateAfterDrain, err := plainStore.ReadState(ctx)
		if err != nil {
			close(resumeReplicaA)
			wgA.Wait()
			t.Fatalf("read state after external drain: %v", err)
		}

		close(resumeReplicaA)
		wgA.Wait()

		if stateAfterDrain.SweepID <= stateBefore.SweepID {
			t.Errorf("external DrainDirtyScopes did not bump sweep_id: before=%d after=%d", stateBefore.SweepID, stateAfterDrain.SweepID)
		}
		if errA != nil {
			t.Errorf("zombie Replica A RunFullSweep returned unexpected error = %v (want clean fenced SkippedLockBusy)", errA)
		}
		if !resA.SkippedLockBusy || resA.Completed {
			t.Errorf("zombie Replica A RunFullSweep = %+v, want SkippedLockBusy=true Completed=false", resA)
		}
		var countAfterZombie int
		if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM advisory_catalog_rollup WHERE advisory_key = $1`, targetKey).Scan(&countAfterZombie); err != nil {
			t.Fatalf("count %s after zombie Replica A resume: %v", targetKey, err)
		}
		if countAfterZombie != 1 {
			t.Errorf("zombie Replica A deleted newly drained %s from advisory_catalog_rollup: count=%d, want 1", targetKey, countAfterZombie)
		}
		if !t.Failed() {
			t.Logf("P1-1 live proof PASS: external DrainDirtyScopes bumped sweep_id %d->%d, fenced zombie Replica A (sweep_id=%d, SkippedLockBusy=%v), and preserved %s (count=%d)",
				stateBefore.SweepID, stateAfterDrain.SweepID, resA.SweepID, resA.SkippedLockBusy, targetKey, countAfterZombie)
		}
	})
}
