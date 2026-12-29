// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
)

// lockSessionCancelPasses is how many leader passes are cancelled between two
// of their statements. Every pass opens a new lock session, because the lock
// pool keeps no idle connection.
const lockSessionCancelPasses = 300

// The places, between two statements, where a pass is cancelled.
const (
	cancelBeforeFirstStatement = iota
	cancelBetweenStatements
	cancelBeforeCommit
	cancelBetweenTransactions
	lockSessionCancelPoints
)

// lockSessionRowsPerPage is how many statements one transaction of a pass runs.
const lockSessionRowsPerPage = 2

// writeLockSessionPage runs one transaction on the lock session the way the
// paging backfills do, calling at before each place a cancel can arrive.
func writeLockSessionPage(
	ctx context.Context,
	conn packageManifestBackfillConn,
	pass, page int,
	at func(point int),
) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	at(cancelBeforeFirstStatement)
	for range lockSessionRowsPerPage {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO lock_session_cancel_proof (pass, page) VALUES ($1, $2)", pass, page); err != nil {
			return err
		}
		at(cancelBetweenStatements)
	}
	at(cancelBeforeCommit)
	return tx.Commit()
}

// runCancelledLeaderPass runs one elected two-page pass and cancels it at the
// point pass selects. Every other round of points leaves a gap after the
// cancel, standing for the Go-side work between two statements, which lets any
// goroutine woken by the cancel run first. The rest carry on at once.
func runCancelledLeaderPass(ctx context.Context, lockPool *sql.DB, pass int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	point, gap := pass%lockSessionCancelPoints, (pass/lockSessionCancelPoints)%2 == 1
	cancelled := false
	at := func(reached int) {
		if cancelled || reached != point {
			return
		}
		cancelled = true
		cancel()
		if gap {
			time.Sleep(time.Millisecond)
		}
	}
	return withPackageManifestBackfillLeadership(ctx, lockPool, func(passCtx context.Context, conn *sql.Conn) error {
		bound := packageManifestBackfillConn{conn: conn}
		if err := writeLockSessionPage(passCtx, bound, pass, 0, at); err != nil {
			return err
		}
		at(cancelBetweenTransactions)
		return writeLockSessionPage(passCtx, bound, pass, 1, at)
	})
}

// TestLeaderSessionCancelKeepsAdvisoryUnlockLive is the real-driver form of
// #12525. The production lock pool and leadership helper run passes on
// PostgreSQL, and each pass is cancelled between two statements. Every pass
// must still release its advisory lock on its own session, without a panic, and
// must commit nothing it had not committed before the cancel.
func TestLeaderSessionCancelKeepsAdvisoryUnlockLive(t *testing.T) {
	adminDSN := os.Getenv("ESHU_TEST_REDUCER_LOCK_SESSION_POSTGRES_DSN")
	optIn := os.Getenv("ESHU_TEST_REDUCER_LOCK_SESSION_POSTGRES_DISPOSABLE")
	ctx, observer := postgresproof.OpenDisposableDatabase(t, adminDSN, optIn, 2*time.Minute)

	count := func(query string) int {
		t.Helper()
		var got int
		if err := observer.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatalf("count with %q: %v", query, err)
		}
		return got
	}
	const heldLocks = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

	var databaseName string
	if err := observer.QueryRowContext(ctx, "SELECT current_database()").Scan(&databaseName); err != nil {
		t.Fatalf("read disposable database name: %v", err)
	}
	if _, err := observer.ExecContext(ctx,
		"CREATE TABLE lock_session_cancel_proof (pass integer NOT NULL, page integer NOT NULL)"); err != nil {
		t.Fatalf("create proof table: %v", err)
	}
	dsn, err := postgresproof.WithDatabase(adminDSN, databaseName)
	if err != nil {
		t.Fatalf("retarget DSN at the disposable database: %v", err)
	}
	lockPool, err := OpenDedicatedAdvisoryLockPool(ctx, func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return dsn
		}
		return ""
	})
	if err != nil {
		t.Fatalf("open the production advisory lock pool: %v", err)
	}
	t.Cleanup(func() { _ = lockPool.Close() })

	// An undisturbed pass commits, and the observer sees its lock, so the zero
	// counts below mean something.
	ran, err := withPackageManifestBackfillLeadership(ctx, lockPool, func(passCtx context.Context, conn *sql.Conn) error {
		if held := count(heldLocks); held != 1 {
			t.Errorf("advisory locks seen during a pass = %d, want 1", held)
		}
		return writeLockSessionPage(passCtx, packageManifestBackfillConn{conn: conn}, -1, 0, func(int) {})
	})
	if err != nil || !ran {
		t.Fatalf("undisturbed pass = (ran=%t, err=%v), want a successful pass", ran, err)
	}

	var panics, unlockFailures, otherFailures, committedBeforeCancel int
	var firstPanic any
	var firstUnlockFailure, firstOtherFailure error
	for pass := range lockSessionCancelPasses {
		var ran bool
		var err error
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					panics++
					if firstPanic == nil {
						firstPanic = recovered
					}
				}
			}()
			ran, err = runCancelledLeaderPass(ctx, lockPool, pass)
			switch {
			case err != nil && strings.Contains(err.Error(), "release package manifest backfill lock"):
				unlockFailures++
				if firstUnlockFailure == nil {
					firstUnlockFailure = err
				}
			case !ran || !errors.Is(err, context.Canceled):
				otherFailures++
				if firstOtherFailure == nil {
					firstOtherFailure = err
				}
			}
		}()
		if pass%lockSessionCancelPoints == cancelBetweenTransactions {
			committedBeforeCancel += lockSessionRowsPerPage
		}
		if !ran && err != nil {
			break // The lock session is unavailable; later passes cannot start.
		}
	}

	if panics != 0 || unlockFailures != 0 || otherFailures != 0 {
		t.Errorf("over %d cancelled passes: %d panics (first: %v), %d unlock failures (first: %v), "+
			"%d other failures (first: %v)", lockSessionCancelPasses, panics, firstPanic,
			unlockFailures, firstUnlockFailure, otherFailures, firstOtherFailure)
	}
	if held := count(heldLocks); held != 0 {
		t.Errorf("advisory locks still held after the passes = %d, want 0", held)
	}
	committed := count("SELECT count(*) FROM lock_session_cancel_proof WHERE pass >= 0")
	if committed != committedBeforeCancel {
		t.Errorf("rows committed by cancelled passes = %d, want only the %d committed before each cancel",
			committed, committedBeforeCancel)
	}

	// #12922: verify SET LOCAL statement_timeout is applied by default on
	// lock-session transactions, remains transaction-local, and enforces a short
	// server-side bound (SQLSTATE 57014) without leaking the advisory lock.
	t.Run("statement_timeout_enforced", func(t *testing.T) {
		ran, err := withPackageManifestBackfillLeadership(ctx, lockPool, func(passCtx context.Context, conn *sql.Conn) error {
			var before string
			if err := conn.QueryRowContext(passCtx, "SHOW statement_timeout").Scan(&before); err != nil {
				return err
			}
			bound := packageManifestBackfillConn{conn: conn}
			tx, err := bound.Begin(passCtx)
			if err != nil {
				return err
			}
			rows, err := tx.QueryContext(passCtx, "SHOW statement_timeout")
			if err != nil {
				_ = tx.Rollback()
				return err
			}
			var inside string
			if rows.Next() {
				err = rows.Scan(&inside)
			}
			_ = rows.Close()
			if err != nil {
				_ = tx.Rollback()
				return err
			}
			if inside != "1min" && inside != "60s" && inside != "60000ms" {
				_ = tx.Rollback()
				t.Errorf("default tx statement_timeout = %q, want 1min/60s", inside)
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			var after string
			if err := conn.QueryRowContext(passCtx, "SHOW statement_timeout").Scan(&after); err != nil {
				return err
			}
			if after != before {
				t.Errorf("session statement_timeout changed from %q to %q; SET LOCAL must not leak", before, after)
			}
			return nil
		})
		if err != nil || !ran {
			t.Fatalf("default statement_timeout check = (ran=%v, err=%v), want (true, nil)", ran, err)
		}

		ran, err = withPackageManifestBackfillLeadership(ctx, lockPool, func(passCtx context.Context, conn *sql.Conn) error {
			bound := packageManifestBackfillConn{conn: conn, statementTimeout: 50 * time.Millisecond}
			tx, err := bound.Begin(passCtx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			_, execErr := tx.ExecContext(passCtx, "SELECT pg_sleep(1)")
			return execErr
		})
		if !ran {
			t.Fatalf("short statement_timeout pass did not acquire lock: err=%v", err)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "57014" {
			t.Fatalf("pg_sleep(1) under 50ms SET LOCAL statement_timeout err = %v, want SQLSTATE 57014", err)
		}
		if strings.Contains(err.Error(), "release package manifest backfill lock") {
			t.Fatalf("advisory unlock failed after statement_timeout: %v", err)
		}
		if held := count(heldLocks); held != 0 {
			t.Fatalf("advisory locks still held after statement_timeout = %d, want 0", held)
		}
	})
}
