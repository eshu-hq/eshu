// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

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
// statement the release runs, in order, together with the context the release
// passed to Begin and to each statement.
type releaseStatementRecorder struct {
	statements []string
	beginCtx   context.Context
	stmtCtxs   []context.Context

	// cancelAt, when cancelCaller is set, names the step (0 is Begin, 1..4
	// the statements) that cancels the caller's context while it runs and
	// records that step's own ctx.Err() at that instant, before any
	// deferred cancel in the release can fire.
	cancelAt     int
	cancelCaller context.CancelFunc
	errAtCancel  error
	cancelSeen   bool
}

// probeCancel runs at each step; at step cancelAt it cancels the caller and
// records whether the step's context saw it.
func (r *releaseStatementRecorder) probeCancel(step int, ctx context.Context) {
	if r.cancelCaller == nil || step != r.cancelAt {
		return
	}
	r.cancelCaller()
	r.errAtCancel = ctx.Err()
	r.cancelSeen = true
}

func (r *releaseStatementRecorder) Begin(ctx context.Context) (db.Transaction, error) {
	r.beginCtx = ctx
	r.probeCancel(0, ctx)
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

func (tx releaseRecordingTx) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	tx.statements = append(tx.statements, query)
	tx.stmtCtxs = append(tx.stmtCtxs, ctx)
	tx.probeCancel(len(tx.stmtCtxs), ctx)
	return sharedIntentResult{}, nil
}

func (releaseRecordingTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (releaseRecordingTx) Commit() error   { return nil }
func (releaseRecordingTx) Rollback() error { return nil }

// TestReleasePartitionLeaseRunsEveryStepUnderTheCallersDeadline pins, without a
// database, that the release hands the caller's exact deadline to Begin and to
// each statement it runs, and that cancelling the caller's context reaches
// every recorded context. The driver commits on the context Begin received, so
// a Begin that substitutes its own bound (a shorter or longer WithTimeout, or a
// context stripped of the caller's deadline) fails here, as does a pin, idle
// bound, lock, or UPDATE statement that runs on a context with a different or
// missing deadline. Deadline equality alone would still pass a statement
// context rebuilt as WithDeadline(WithoutCancel(ctx), callerDeadline), so the
// test also cancels the caller from inside each step in turn and requires
// that step's own context to report context.Canceled at that instant. A
// check after the release returns would miss such a context, because its
// deferred cancel has already fired by then. Both handles run: the bare recorder, and the
// InstrumentedDB wrapper production releases through, whose Begin could strip
// cancellation before the recorder ever sees the context. It does not exercise
// the server-side COMMIT: the live proof does that.
func TestReleasePartitionLeaseRunsEveryStepUnderTheCallersDeadline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		wrap func(*releaseStatementRecorder) db.ExecQueryer
	}{
		{name: "bare recorder", wrap: func(r *releaseStatementRecorder) db.ExecQueryer { return r }},
		{
			name: "InstrumentedDB",
			wrap: func(r *releaseStatementRecorder) db.ExecQueryer {
				return &InstrumentedDB{Inner: r, StoreName: "test"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			callerDeadline := time.Now().Add(time.Hour)
			ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
			defer cancel()
			recorder := &releaseStatementRecorder{}
			if err := NewSharedIntentStore(tc.wrap(recorder)).ReleasePartitionLease(
				ctx, "repo_dependency", 0, 4, "worker-1"); err != nil {
				t.Fatalf("ReleasePartitionLease() error = %v", err)
			}
			assertCallerDeadline := func(name string, got context.Context) {
				t.Helper()
				if got == nil {
					t.Fatalf("%s: release passed no context", name)
				}
				deadline, ok := got.Deadline()
				if !ok || !deadline.Equal(callerDeadline) {
					t.Fatalf("%s deadline = (%v, %t), want the caller's %v", name, deadline, ok, callerDeadline)
				}
			}
			assertCallerDeadline("Begin", recorder.beginCtx)
			if len(recorder.stmtCtxs) != 4 {
				t.Fatalf("release ran %d statements, want 4 (isolation, idle bound, lock, update)", len(recorder.stmtCtxs))
			}
			for i, stmtCtx := range recorder.stmtCtxs {
				assertCallerDeadline(fmt.Sprintf("statement %d", i+1), stmtCtx)
			}
			// Cancellation must propagate, not only the deadline instant: a
			// context rebuilt with WithoutCancel keeps the deadline above
			// but does not report context.Canceled while its step runs.
			for step := 0; step <= 4; step++ {
				stepCtx, stepCancel := context.WithDeadline(context.Background(), callerDeadline)
				probe := &releaseStatementRecorder{cancelAt: step, cancelCaller: stepCancel}
				// The release may fail once the caller is cancelled; only the
				// step's view of the cancel matters here.
				_ = NewSharedIntentStore(tc.wrap(probe)).ReleasePartitionLease(
					stepCtx, "repo_dependency", 0, 4, "worker-1")
				stepCancel()
				name := "Begin"
				if step > 0 {
					name = fmt.Sprintf("statement %d", step)
				}
				if !probe.cancelSeen {
					t.Fatalf("%s: release never reached this step", name)
				}
				if !errors.Is(probe.errAtCancel, context.Canceled) {
					t.Fatalf("%s ctx.Err() while the caller is cancelled = %v, want context.Canceled", name, probe.errAtCancel)
				}
			}
		})
	}
}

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
	// Pinned as a literal, not the constant: the 10s value is the bound on how
	// long a stalled release can hold the domain lock, so changing it (or
	// disabling it with '0') must fail here.
	const wantIdleBound = `SELECT set_config('idle_in_transaction_session_timeout', '10s', true)`
	if got[1] != wantIdleBound {
		t.Fatalf("statement 2 = %q, want the transaction-local 10s idle bound %q before the domain lock", got[1], wantIdleBound)
	}
	if got[2] != lockPartitionLeaseDomainSQL {
		t.Fatalf("statement 3 = %q, want the domain lock after the idle bound", got[2])
	}
	if !strings.Contains(got[3], "UPDATE shared_projection_partition_leases") {
		t.Fatalf("statement 4 = %q, want the release UPDATE last", got[3])
	}
}

// partitionLeaseDomainLockCall matches one pg_advisory_xact_lock call with its
// two hashtext arguments.
var partitionLeaseDomainLockCall = regexp.MustCompile(`pg_advisory_xact_lock\(\s*hashtext\([^()]*\)\s*,\s*hashtext\([^()]*\)\s*\)`)

// TestReleasePartitionLeaseLocksTheClaimDomainKey pins the #12508 ordering
// contract at the SQL text: the release's domain lock must be the exact lock
// the claim's domain_claim_lock CTE takes. Both sides come from the shipped
// constants, so a release lock with a different key (which would never queue
// behind a claim) fails here without a database.
func TestReleasePartitionLeaseLocksTheClaimDomainKey(t *testing.T) {
	t.Parallel()

	claimLocks := partitionLeaseDomainLockCall.FindAllString(claimPartitionLeaseSQL, -1)
	if len(claimLocks) != 1 {
		t.Fatalf("claimPartitionLeaseSQL has %d advisory lock calls, want 1: %q", len(claimLocks), claimLocks)
	}
	releaseLocks := partitionLeaseDomainLockCall.FindAllString(lockPartitionLeaseDomainSQL, -1)
	if len(releaseLocks) != 1 {
		t.Fatalf("lockPartitionLeaseDomainSQL has %d advisory lock calls, want 1: %q", len(releaseLocks), releaseLocks)
	}
	if got, want := strings.Join(strings.Fields(releaseLocks[0]), " "), strings.Join(strings.Fields(claimLocks[0]), " "); got != want {
		t.Fatalf("release domain lock = %q, want the claim's domain lock %q", got, want)
	}
	if got := strings.Join(strings.Fields(lockPartitionLeaseDomainSQL), " "); got != "SELECT "+releaseLocks[0] {
		t.Fatalf("lockPartitionLeaseDomainSQL = %q, want only the claim's domain lock", got)
	}
}

// TestReleasePartitionLeasePinsReadCommitted pins the isolation the release
// transaction sets. Under REPEATABLE READ or SERIALIZABLE the UPDATE's snapshot
// is taken at the first statement, before the domain lock is granted, so it
// misses a claim that commits while the release waits (#12508).
func TestReleasePartitionLeasePinsReadCommitted(t *testing.T) {
	t.Parallel()

	if got := strings.Join(strings.Fields(pinLeaseReadCommittedSQL), " "); got != "SET TRANSACTION ISOLATION LEVEL READ COMMITTED" {
		t.Fatalf("pinLeaseReadCommittedSQL = %q, want SET TRANSACTION ISOLATION LEVEL READ COMMITTED", got)
	}
}
