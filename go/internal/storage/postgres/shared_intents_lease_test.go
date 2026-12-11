// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// execQueryerOnly is a store handle that cannot begin a transaction, like the
// db.Transaction the repo-dependency acceptance gate builds its store over.
type execQueryerOnly struct{ statements int }

func (e *execQueryerOnly) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	e.statements++
	return sharedIntentResult{}, nil
}

func (e *execQueryerOnly) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	e.statements++
	return nil, errors.New("unexpected query")
}

// TestReleasePartitionLeaseRequiresBeginner pins the release's handle
// requirement (#12508 review): over a handle that cannot begin a transaction,
// release fails with a typed error and runs no statement, instead of falling
// back to an unordered single UPDATE.
func TestReleasePartitionLeaseRequiresBeginner(t *testing.T) {
	t.Parallel()

	handle := &execQueryerOnly{}
	err := NewSharedIntentStore(handle).ReleasePartitionLease(
		context.Background(), "repo_dependency", 0, 4, "worker-1")
	if !errors.Is(err, errPartitionLeaseReleaseNeedsBeginner) {
		t.Fatalf("ReleasePartitionLease() error = %v, want errPartitionLeaseReleaseNeedsBeginner", err)
	}
	if handle.statements != 0 {
		t.Fatalf("ReleasePartitionLease() ran %d statements, want 0", handle.statements)
	}
}

// releaseStatementRecorder is a Beginner whose transaction records each
// statement the release runs, in order.
type releaseStatementRecorder struct{ statements []string }

func (r *releaseStatementRecorder) Begin(context.Context) (db.Transaction, error) {
	return releaseRecordingTx{r}, nil
}

// ExecContext and QueryContext fail: the release must run every statement
// inside its transaction, never on the pool handle.
func (*releaseStatementRecorder) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("statement outside the release transaction")
}

func (*releaseStatementRecorder) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("statement outside the release transaction")
}

type releaseRecordingTx struct{ *releaseStatementRecorder }

func (tx releaseRecordingTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.statements = append(tx.statements, query)
	return sharedIntentResult{}, nil
}

func (releaseRecordingTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (releaseRecordingTx) Commit() error   { return nil }
func (releaseRecordingTx) Rollback() error { return nil }

// TestReleasePartitionLeaseBoundsIdleTransactionBeforeDomainLock pins the
// #12508 review fix: the release holds the fleet-wide domain lock across
// client round trips, so it must bound idle-in-transaction time on the
// server before it takes that lock. A client that stalls mid-release then
// loses its session after the bound, which drops the lock, instead of
// blocking every claim in the domain until TCP notices the dead peer.
func TestReleasePartitionLeaseBoundsIdleTransactionBeforeDomainLock(t *testing.T) {
	t.Parallel()

	recorder := &releaseStatementRecorder{}
	if err := NewSharedIntentStore(recorder).ReleasePartitionLease(
		context.Background(), "repo_dependency", 0, 4, "worker-1"); err != nil {
		t.Fatalf("ReleasePartitionLease() error = %v", err)
	}
	got := recorder.statements
	if len(got) != 4 {
		t.Fatalf("release ran %d statements, want 4 (isolation, idle bound, lock, update): %q", len(got), got)
	}
	if got[0] != pinLeaseReadCommittedSQL {
		t.Fatalf("statement 1 = %q, want the isolation pin first", got[0])
	}
	if !strings.Contains(got[1], "idle_in_transaction_session_timeout") || !strings.Contains(got[1], "true)") {
		t.Fatalf("statement 2 = %q, want a transaction-local idle_in_transaction_session_timeout before the domain lock", got[1])
	}
	if got[2] != lockPartitionLeaseDomainSQL {
		t.Fatalf("statement 3 = %q, want the domain lock after the idle bound", got[2])
	}
	if !strings.Contains(got[3], "UPDATE shared_projection_partition_leases") {
		t.Fatalf("statement 4 = %q, want the release UPDATE last", got[3])
	}
}
