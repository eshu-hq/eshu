// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// execQueryerOnly is a store handle that cannot send a locked write batch,
// like the db.Transaction the repo-dependency acceptance gate builds its store
// over.
type execQueryerOnly struct{ statements int }

func (e *execQueryerOnly) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	e.statements++
	return sharedIntentResult{}, nil
}

func (e *execQueryerOnly) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	e.statements++
	return nil, errors.New("unexpected query")
}

// leaseClaimResult is a lease statement result affecting the given row count.
type leaseClaimResult int64

func (leaseClaimResult) LastInsertId() (int64, error)   { return 0, nil }
func (r leaseClaimResult) RowsAffected() (int64, error) { return int64(r), nil }

// isLeaseDomainLock reports whether query is the domain lock a claim or release
// batch runs before its lease statement.
func isLeaseDomainLock(query string) bool { return query == lockPartitionLeaseDomainSQL }

// execLockedWriteBatchOver runs a lease batch on a fake handle that answers the
// lease statements itself: the lock, then the lease statement, each through
// ExecContext. The live proofs cover the real batch.
func execLockedWriteBatchOver(ctx context.Context, e db.Executor, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	if _, err := e.ExecContext(ctx, batch.LockSQL, batch.LockArgs...); err != nil {
		return db.LockedWriteResult{}, err
	}
	result, err := e.ExecContext(ctx, batch.WriteSQL, batch.WriteArgs...)
	if err != nil {
		return db.LockedWriteResult{LockGranted: true}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return db.LockedWriteResult{LockGranted: true}, err
	}
	return db.LockedWriteResult{LockGranted: true, RowsAffected: affected}, nil
}

// leaseBatchRecorder records each locked write batch a claim or release sends
// and answers every one with result and err. Its ExecContext and QueryContext
// count statements run outside a batch.
type leaseBatchRecorder struct {
	execQueryerOnly
	batches []db.LockedWriteBatch
	ctxs    []context.Context
	result  db.LockedWriteResult
	err     error
	// onExec, when set, runs while the batch executes, with the batch's
	// context.
	onExec func(context.Context)
}

func (r *leaseBatchRecorder) ExecLockedWriteBatch(ctx context.Context, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	r.batches = append(r.batches, batch)
	r.ctxs = append(r.ctxs, ctx)
	if r.onExec != nil {
		r.onExec(ctx)
	}
	return r.result, r.err
}

// TestPartitionLeaseRequiresLockedWriteBatch pins the handle requirement
// (#12508, #12568): over a handle that cannot send a locked write batch, claim
// and release fail with db.ErrLockedWriteBatchUnsupported and run no
// statement, instead of falling back to a single statement (whose
// partition_count fence reads a snapshot from before the lock wait) or to
// separate round trips (which hold the domain lock across them).
func TestPartitionLeaseRequiresLockedWriteBatch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		run  func(*SharedIntentStore) (bool, error)
	}{
		{name: "claim", run: func(store *SharedIntentStore) (bool, error) {
			return store.ClaimPartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1", time.Minute)
		}},
		{name: "release", run: func(store *SharedIntentStore) (bool, error) {
			return false, store.ReleasePartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handle := &execQueryerOnly{}
			claimed, err := tc.run(NewSharedIntentStore(handle))
			if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
				t.Fatalf("%s error = %v, want db.ErrLockedWriteBatchUnsupported", tc.name, err)
			}
			if claimed {
				t.Fatalf("%s reported claimed over an unsupported handle", tc.name)
			}
			if handle.statements != 0 {
				t.Fatalf("%s ran %d statements, want 0", tc.name, handle.statements)
			}
		})
	}
}

// TestReleasePartitionLeaseRunsTheBatchUnderTheCallersDeadline pins, without
// a database, that the release batch honors the caller's context (#12508):
//  1. The context passed to ExecLockedWriteBatch carries the caller's exact
//     deadline. The batch sends BEGIN through COMMIT in one flush on that
//     context, so a substituted or stripped deadline fails here.
//  2. Cancelling the caller while the batch runs makes the batch's context
//     report context.Canceled at once. This catches a context rebuilt as
//     WithDeadline(WithoutCancel(ctx), callerDeadline): it keeps the deadline
//     but ignores the cancel.
//
// Both checks run over the bare recorder and over a traced InstrumentedDB,
// whose span wraps the forwarded context. Server-side COMMIT behavior is
// proven by TestReleasePartitionLeaseCommitHonorsCallerDeadlineAgainstPostgres.
func TestReleasePartitionLeaseRunsTheBatchUnderTheCallersDeadline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		wrap func(*leaseBatchRecorder) db.ExecQueryer
	}{
		{name: "bare recorder", wrap: func(r *leaseBatchRecorder) db.ExecQueryer { return r }},
		{
			name: "InstrumentedDB",
			wrap: func(r *leaseBatchRecorder) db.ExecQueryer {
				return &InstrumentedDB{
					Inner:     r,
					Tracer:    tracenoop.NewTracerProvider().Tracer("release-commit-deadline-test"),
					StoreName: "test",
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			callerDeadline := time.Now().Add(time.Hour)
			ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
			defer cancel()
			recorder := &leaseBatchRecorder{result: db.LockedWriteResult{LockGranted: true}}
			if err := NewSharedIntentStore(tc.wrap(recorder)).ReleasePartitionLease(
				ctx, "repo_dependency", 0, 4, "worker-1"); err != nil {
				t.Fatalf("ReleasePartitionLease() error = %v", err)
			}
			if len(recorder.ctxs) != 1 {
				t.Fatalf("release sent %d batches, want 1", len(recorder.ctxs))
			}
			deadline, ok := recorder.ctxs[0].Deadline()
			if !ok || !deadline.Equal(callerDeadline) {
				t.Fatalf("batch deadline = (%v, %t), want the caller's %v", deadline, ok, callerDeadline)
			}

			probeCtx, probeCancel := context.WithDeadline(context.Background(), callerDeadline)
			defer probeCancel()
			var errAtCancel error
			probe := &leaseBatchRecorder{
				result: db.LockedWriteResult{LockGranted: true},
				onExec: func(batchCtx context.Context) {
					probeCancel()
					errAtCancel = batchCtx.Err()
				},
			}
			// The release may fail once the caller is cancelled; only the
			// batch's view of the cancel matters here.
			_ = NewSharedIntentStore(tc.wrap(probe)).ReleasePartitionLease(
				probeCtx, "repo_dependency", 0, 4, "worker-1")
			if len(probe.ctxs) != 1 {
				t.Fatalf("probe release sent %d batches, want 1", len(probe.ctxs))
			}
			if !errors.Is(errAtCancel, context.Canceled) {
				t.Fatalf("batch ctx.Err() while the caller is cancelled = %v, want context.Canceled", errAtCancel)
			}
		})
	}
}

// TestClaimPartitionLeaseSendsLockThenUpsertAsOneBatch pins the #12568 fix at
// the batch: the claim sends the domain lock and the upsert as separate
// statements of one locked write batch, so the upsert's partition_count fence
// gets a snapshot taken after the lock is granted. An upsert that takes the
// lock itself fails here. claimed follows the upsert's affected-row count.
func TestClaimPartitionLeaseSendsLockThenUpsertAsOneBatch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		affected    int64
		wantClaimed bool
	}{{affected: 1, wantClaimed: true}, {affected: 0, wantClaimed: false}} {
		recorder := &leaseBatchRecorder{result: db.LockedWriteResult{LockGranted: true, RowsAffected: tc.affected}}
		claimed, err := NewSharedIntentStore(recorder).ClaimPartitionLease(
			context.Background(), "repo_dependency", 2, 4, "worker-1", time.Minute)
		if err != nil || claimed != tc.wantClaimed {
			t.Fatalf("ClaimPartitionLease() with %d affected = (%t, %v), want (%t, nil)", tc.affected, claimed, err, tc.wantClaimed)
		}
		if recorder.statements != 0 {
			t.Fatalf("claim ran %d statements outside its batch, want 0", recorder.statements)
		}
		if len(recorder.batches) != 1 {
			t.Fatalf("claim sent %d batches, want 1", len(recorder.batches))
		}
		batch := recorder.batches[0]
		if batch.Summary != partitionLeaseClaimSummary {
			t.Fatalf("claim batch summary = %q, want %q", batch.Summary, partitionLeaseClaimSummary)
		}
		if batch.LockSQL != lockPartitionLeaseDomainSQL || !slices.Equal(batch.LockArgs, []any{"repo_dependency"}) {
			t.Fatalf("claim batch lock = %q %v, want the domain lock keyed on the domain", batch.LockSQL, batch.LockArgs)
		}
		if batch.WriteSQL != claimPartitionLeaseSQL {
			t.Fatalf("claim batch write = %q, want claimPartitionLeaseSQL", batch.WriteSQL)
		}
		if len(batch.WriteArgs) != 6 || batch.WriteArgs[0] != "repo_dependency" || batch.WriteArgs[1] != 2 ||
			batch.WriteArgs[2] != 4 || batch.WriteArgs[3] != "worker-1" || batch.WriteArgs[4] != time.Minute.Seconds() {
			t.Fatalf("claim batch write args = %v, want domain, partition, count, owner, TTL seconds, updated_at", batch.WriteArgs)
		}
	}
	if locks := partitionLeaseDomainLockCall.FindAllString(claimPartitionLeaseSQL, -1); len(locks) != 0 {
		t.Fatalf("claimPartitionLeaseSQL takes %d advisory locks, want 0: the fence must not share a statement with the lock wait", len(locks))
	}
}

// TestReleasePartitionLeaseSendsLockThenUpdateAsOneBatch pins the release's
// batch (#12508): the domain lock, then the UPDATE, so a claim holding the lock
// when the release asks for it commits first and the UPDATE sees its row.
func TestReleasePartitionLeaseSendsLockThenUpdateAsOneBatch(t *testing.T) {
	t.Parallel()

	recorder := &leaseBatchRecorder{result: db.LockedWriteResult{LockGranted: true}}
	if err := NewSharedIntentStore(recorder).ReleasePartitionLease(
		context.Background(), "repo_dependency", 2, 4, "worker-1"); err != nil {
		t.Fatalf("ReleasePartitionLease() error = %v", err)
	}
	if recorder.statements != 0 || len(recorder.batches) != 1 {
		t.Fatalf("release ran %d statements and %d batches, want 0 and 1", recorder.statements, len(recorder.batches))
	}
	batch := recorder.batches[0]
	if batch.Summary != partitionLeaseReleaseSummary {
		t.Fatalf("release batch summary = %q, want %q", batch.Summary, partitionLeaseReleaseSummary)
	}
	if batch.LockSQL != lockPartitionLeaseDomainSQL || !slices.Equal(batch.LockArgs, []any{"repo_dependency"}) {
		t.Fatalf("release batch lock = %q %v, want the domain lock keyed on the domain", batch.LockSQL, batch.LockArgs)
	}
	if batch.WriteSQL != releasePartitionLeaseSQL || len(batch.WriteArgs) != 5 || batch.WriteArgs[3] != "worker-1" {
		t.Fatalf("release batch write = %q %v, want releasePartitionLeaseSQL for worker-1", batch.WriteSQL, batch.WriteArgs)
	}
}

// TestPartitionLeaseBatchErrorIsNotClaimed pins the result contract: claimed
// is true only when the batch committed, so a batch error reports not claimed
// with the cause wrapped, even when the upsert itself had affected a row.
func TestPartitionLeaseBatchErrorIsNotClaimed(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection reset")
	recorder := &leaseBatchRecorder{
		result: db.LockedWriteResult{LockGranted: true, RowsAffected: 1},
		err:    cause,
	}
	store := NewSharedIntentStore(recorder)
	claimed, err := store.ClaimPartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1", time.Minute)
	if !errors.Is(err, cause) {
		t.Fatalf("ClaimPartitionLease() error = %v, want the batch error wrapped", err)
	}
	if claimed {
		t.Fatal("ClaimPartitionLease() claimed = true after a batch error, want false")
	}
	if err := store.ReleasePartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1"); !errors.Is(err, cause) {
		t.Fatalf("ReleasePartitionLease() error = %v, want the batch error wrapped", err)
	}
}

// partitionLeaseDomainLockCall matches one pg_advisory_xact_lock call with its
// two hashtext arguments.
var partitionLeaseDomainLockCall = regexp.MustCompile(`pg_advisory_xact_lock\(\s*hashtext\([^()]*\)\s*,\s*hashtext\([^()]*\)\s*\)`)

// TestPartitionLeaseDomainLockKey pins the domain lock claim and release both
// take (#12508, #12568) to one advisory lock call keyed on the domain, run in
// a materialized CTE so the wait it reports is read only after the lock is
// granted. The live proofs hold this exact key to queue claims and releases
// behind them.
func TestPartitionLeaseDomainLockKey(t *testing.T) {
	t.Parallel()

	const want = "WITH domain_lock AS MATERIALIZED ( " +
		"SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1)) ) " +
		"SELECT EXTRACT(EPOCH FROM clock_timestamp() - transaction_timestamp())::double precision FROM domain_lock"
	if got := strings.Join(strings.Fields(lockPartitionLeaseDomainSQL), " "); got != want {
		t.Fatalf("lockPartitionLeaseDomainSQL = %q, want %q", got, want)
	}
	if locks := partitionLeaseDomainLockCall.FindAllString(lockPartitionLeaseDomainSQL, -1); len(locks) != 1 {
		t.Fatalf("lockPartitionLeaseDomainSQL has %d advisory lock calls, want 1: %q", len(locks), locks)
	}
}
