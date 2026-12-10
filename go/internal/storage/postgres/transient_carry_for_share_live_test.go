// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12471 disposable PostgreSQL two-connection proof that the carry verification's FOR SHARE on the source generation row is load-bearing: a second connection holding an uncommitted status change on the source row blocks the verify statement (observed in pg_locks and pg_blocking_pids), after that commit the verify affects 0 rows and the writer returns ErrSourceChanged, and while the verify transaction is open a second connection's UPDATE of the source row fails with SQLSTATE 55P03 under lock_timeout and succeeds after the verify transaction rolls back
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	forShareWaitDeadline = 20 * time.Second
	forShareProbeTag     = "/* carry-for-share-probe */"
)

// carryRowCountExecutor runs statements on tx and keeps the last rows-affected
// count, so a proof can assert the verify statement matched 0 or 1 rows.
type carryRowCountExecutor struct {
	tx       *sql.Tx
	affected int64
	recorded bool
}

func (r *carryRowCountExecutor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := r.tx.ExecContext(ctx, query, args...)
	if err == nil {
		if n, rowsErr := result.RowsAffected(); rowsErr == nil {
			r.affected, r.recorded = n, true
		}
	}
	return result, err
}

// insertCarryPendingGeneration copies gen-1's scope_generations row as a newer
// pending gen-2 inside tx, the row the verify statement's UPDATE targets.
func insertCarryPendingGeneration(t *testing.T, tx *sql.Tx) {
	t.Helper()
	if _, err := tx.ExecContext(context.Background(), `
INSERT INTO scope_generations
SELECT (jsonb_populate_record(NULL::scope_generations, to_jsonb(sg)
  || jsonb_build_object('generation_id', 'gen-2', 'status', 'pending',
       'freshness_hint', 'hint-gen-2', 'ingested_at', sg.ingested_at + interval '1 hour'))).*
FROM scope_generations sg WHERE sg.generation_id = 'gen-1'`); err != nil {
		t.Fatalf("insert pending gen-2: %v", err)
	}
}

// carryBackendPID returns the Postgres backend pid serving tx.
func carryBackendPID(t *testing.T, tx *sql.Tx) int {
	t.Helper()
	var pid int
	if err := tx.QueryRowContext(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatalf("pg_backend_pid: %v", err)
	}
	return pid
}

// waitCarryStatementBlockedBy polls pg_stat_activity, pg_blocking_pids, and pg_locks until
// a backend whose query contains queryTag is waiting, ungranted, behind
// blockerPID. It polls without sleeping and fails after forShareWaitDeadline.
func waitCarryStatementBlockedBy(t *testing.T, observer *sql.DB, blockerPID int, queryTag string) {
	t.Helper()
	deadline := time.Now().Add(forShareWaitDeadline)
	for time.Now().Before(deadline) {
		var blocked int
		if err := observer.QueryRowContext(context.Background(), `
SELECT count(*) FROM pg_stat_activity a
WHERE a.wait_event_type = 'Lock'
  AND $1 = ANY (pg_blocking_pids(a.pid))
  AND position($2 in a.query) > 0
  AND EXISTS (SELECT 1 FROM pg_locks l WHERE l.pid = a.pid AND NOT l.granted)`,
			blockerPID, queryTag).Scan(&blocked); err != nil {
			t.Fatalf("poll pg_locks: %v", err)
		}
		if blocked > 0 {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("no statement containing %q became blocked behind backend %d within %s", queryTag, blockerPID, forShareWaitDeadline)
}

// carryWriterFor plans gen-2 over the proof's gen-1 baseline and returns the
// production verification writer for it.
func carryWriterFor(t *testing.T, p *awsCarryProof) func(context.Context, *carryRowCountExecutor) error {
	t.Helper()
	now := p.clock.Add(time.Minute)
	result := p.plan("gen-2", []facts.Envelope{
		awsCarryWarning(t, "gen-2", "guardduty", "throttled", now),
		awsCarryFinding("gen-2", "securityhub", "sh-1", "ACTIVE", now),
		awsCarryResource("gen-2", "s3", "bucket-1", now),
	})
	if len(result.Facts) != 2 || result.StateWriter == nil {
		t.Fatalf("plan carried %d rows (writer %v), want 2 with a verification writer", len(result.Facts), result.StateWriter != nil)
	}
	return func(ctx context.Context, exec *carryRowCountExecutor) error { return result.StateWriter(ctx, exec) }
}

// TestAWSCarryForwardVerifyWaitsOnUncommittedSourceChangeLive is proof P9 leg
// (a). A second connection changes the source generation's status without
// committing. The verify statement, run in the commit transaction, blocks on
// the source row. When the second connection commits, the verify's recheck
// drops the row, the UPDATE affects 0 rows, and the writer returns
// ErrSourceChanged. Without FOR SHARE the statement never blocks and the
// poll fails.
func TestAWSCarryForwardVerifyWaitsOnUncommittedSourceChangeLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryBaseline(p)
	ctx := context.Background()
	write := carryWriterFor(t, p)
	holder := openIngestionTxLockSplitProofClaimerDB(t, ctx, p.dsn, p.schema)
	observer := openIngestionTxLockSplitProofClaimerDB(t, ctx, p.dsn, p.schema)

	change, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin source change: %v", err)
	}
	t.Cleanup(func() { _ = change.Rollback() })
	changePID := carryBackendPID(t, change)
	if _, err := change.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-1'`); err != nil {
		t.Fatalf("uncommitted status change: %v", err)
	}

	verify, err := p.database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin verify transaction: %v", err)
	}
	t.Cleanup(func() { _ = verify.Rollback() })
	insertCarryPendingGeneration(t, verify)
	exec := &carryRowCountExecutor{tx: verify}
	done := make(chan error, 1)
	go func() { done <- write(ctx, exec) }()

	waitCarryStatementBlockedBy(t, observer, changePID, "aws_carry_forward")
	select {
	case err := <-done:
		t.Fatalf("verify returned %v while the source row change was uncommitted, want it blocked", err)
	default:
	}
	if err := change.Commit(); err != nil {
		t.Fatalf("commit source change: %v", err)
	}

	select {
	case err := <-done:
		if !errors.Is(err, awscarry.ErrSourceChanged) {
			t.Fatalf("verify error = %v, want ErrSourceChanged after the source moved", err)
		}
	case <-time.After(forShareWaitDeadline):
		t.Fatal("verify did not finish after the source change committed")
	}
	if !exec.recorded || exec.affected != 0 {
		t.Fatalf("verify affected %d rows (recorded %v), want 0 after the source moved", exec.affected, exec.recorded)
	}
}

// TestAWSCarryForwardVerifyHoldsSourceRowAgainstUpdatesLive is proof P9 leg
// (b). While the verify transaction is open and has matched its source, a
// second connection's UPDATE of the source row waits on the FOR SHARE lock and
// fails with SQLSTATE 55P03 under lock_timeout. After the verify transaction
// rolls back the same UPDATE succeeds. Without FOR SHARE the UPDATE never
// waits and the poll fails.
func TestAWSCarryForwardVerifyHoldsSourceRowAgainstUpdatesLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryBaseline(p)
	ctx := context.Background()
	write := carryWriterFor(t, p)
	other := openIngestionTxLockSplitProofClaimerDB(t, ctx, p.dsn, p.schema)
	observer := openIngestionTxLockSplitProofClaimerDB(t, ctx, p.dsn, p.schema)

	verify, err := p.database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin verify transaction: %v", err)
	}
	t.Cleanup(func() { _ = verify.Rollback() })
	verifyPID := carryBackendPID(t, verify)
	insertCarryPendingGeneration(t, verify)
	exec := &carryRowCountExecutor{tx: verify}
	if err := write(ctx, exec); err != nil || exec.affected != 1 {
		t.Fatalf("verify = %v affected %d, want success on 1 row while the source is unchanged", err, exec.affected)
	}

	attempt, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin competing update: %v", err)
	}
	t.Cleanup(func() { _ = attempt.Rollback() })
	if _, err := attempt.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		t.Fatalf("set lock_timeout: %v", err)
	}
	updated := make(chan error, 1)
	go func() {
		_, err := attempt.ExecContext(ctx, forShareProbeTag+
			` UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-1'`)
		updated <- err
	}()
	waitCarryStatementBlockedBy(t, observer, verifyPID, forShareProbeTag)
	select {
	case err := <-updated:
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Fatalf("competing update error = %v, want SQLSTATE 55P03 lock_not_available", err)
		}
	case <-time.After(forShareWaitDeadline):
		t.Fatal("competing update neither failed nor finished")
	}
	if err := attempt.Rollback(); err != nil && !strings.Contains(err.Error(), "tx is already closed") {
		t.Fatalf("rollback competing update: %v", err)
	}

	if err := verify.Rollback(); err != nil {
		t.Fatalf("rollback verify transaction: %v", err)
	}
	result, err := other.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-1'`)
	if err != nil {
		t.Fatalf("update after verify rollback: %v", err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		t.Fatalf("update after verify rollback affected %d rows, want 1", n)
	}
}
