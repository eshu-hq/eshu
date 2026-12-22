// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestTryEnsureContentSearchIndexesBuildsUnderNonWaitingLocks(t *testing.T) {
	t.Parallel()

	exec := &tryLockScriptExecutor{locks: []bool{true, true}}
	outcome, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if err != nil {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want nil", err)
	}
	if outcome != ContentSearchIndexTryBuilt {
		t.Fatalf("outcome = %q, want %q", outcome, ContentSearchIndexTryBuilt)
	}
	wantOrder := []string{
		"pg_try_advisory_xact_lock",
		"state = 'building'",
		"pg_try_advisory_xact_lock",
		"state = 'building'",
		"CREATE INDEX IF NOT EXISTS content_files_content_trgm_idx",
		"CREATE INDEX IF NOT EXISTS content_entities_source_trgm_idx",
		"CREATE INDEX IF NOT EXISTS content_entities_name_trgm_idx",
		"CREATE INDEX IF NOT EXISTS content_files_relative_path_trgm_idx",
		"ANALYZE content_files",
		"state = 'ready'",
	}
	exec.assertOrder(t, wantOrder)
	for _, statement := range exec.statements {
		if strings.Contains(statement, "pg_advisory_xact_lock(") {
			t.Fatalf("statement %q waits on the finalizer lock; the try path must never wait", statement)
		}
	}
}

func TestTryEnsureContentSearchIndexesClaimLockBusySkipsWithoutWaiting(t *testing.T) {
	t.Parallel()

	exec := &tryLockScriptExecutor{locks: []bool{false}}
	outcome, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if err != nil {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want nil", err)
	}
	if outcome != ContentSearchIndexTryLockBusy {
		t.Fatalf("outcome = %q, want %q", outcome, ContentSearchIndexTryLockBusy)
	}
	exec.assertOrder(t, []string{"pg_try_advisory_xact_lock"})
}

func TestTryEnsureContentSearchIndexesReadyClaimIsNoOp(t *testing.T) {
	t.Parallel()

	exec := &tryLockScriptExecutor{locks: []bool{true}, rowsAffected: []int64{0}}
	outcome, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if err != nil {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want nil", err)
	}
	if outcome != ContentSearchIndexTryAlreadyReady {
		t.Fatalf("outcome = %q, want %q", outcome, ContentSearchIndexTryAlreadyReady)
	}
	exec.assertOrder(t, []string{"pg_try_advisory_xact_lock", "state = 'building'"})
}

func TestTryEnsureContentSearchIndexesBuildLockBusyLeavesBuildToHolder(t *testing.T) {
	t.Parallel()

	exec := &tryLockScriptExecutor{locks: []bool{true, false}}
	outcome, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if err != nil {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want nil", err)
	}
	if outcome != ContentSearchIndexTryLockBusy {
		t.Fatalf("outcome = %q, want %q", outcome, ContentSearchIndexTryLockBusy)
	}
	exec.assertOrder(t, []string{"pg_try_advisory_xact_lock", "state = 'building'", "pg_try_advisory_xact_lock"})
}

func TestTryEnsureContentSearchIndexesBuildFailurePublishesFailed(t *testing.T) {
	t.Parallel()

	buildErr := errors.New("build failed")
	exec := &tryLockScriptExecutor{locks: []bool{true, true, true}, failOn: "content_entities_source_trgm_idx", failErr: buildErr}
	_, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if !errors.Is(err, buildErr) {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want wrapping %v", err, buildErr)
	}
	last := exec.statements[len(exec.statements)-1]
	if !strings.Contains(last, "state = 'failed'") {
		t.Fatalf("last statement = %q, want failed lifecycle publication", last)
	}
	for _, statement := range exec.statements {
		if strings.Contains(statement, "pg_advisory_xact_lock(") {
			t.Fatalf("statement %q waits on the finalizer lock; failure publication on the try path must never wait", statement)
		}
	}
}

func TestTryEnsureContentSearchIndexesBuildFailureLockBusySkipsWithoutBlocking(t *testing.T) {
	t.Parallel()

	buildErr := errors.New("build failed")
	exec := &tryLockScriptExecutor{locks: []bool{true, true, false}, failOn: "content_entities_source_trgm_idx", failErr: buildErr}
	_, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if !errors.Is(err, buildErr) {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want wrapping %v", err, buildErr)
	}
	for _, statement := range exec.statements {
		if strings.Contains(statement, "pg_advisory_xact_lock(") {
			t.Fatalf("statement %q waits on the finalizer lock; failure publication on the try path must never wait", statement)
		}
		if strings.Contains(statement, "state = 'failed'") {
			t.Fatalf("statement %q published failed while lock was busy", statement)
		}
	}
}

func TestTryEnsureContentSearchIndexesRequiresDatabase(t *testing.T) {
	t.Parallel()

	if outcome, err := TryEnsureContentSearchIndexes(context.Background(), nil); err == nil || outcome != "" {
		t.Fatalf("TryEnsureContentSearchIndexes(nil) = (%q, %v), want empty outcome and error", outcome, err)
	}
}

func TestTryEnsureContentSearchIndexesAlreadyReadyInSecondPhase(t *testing.T) {
	t.Parallel()

	exec := &tryLockScriptExecutor{locks: []bool{true, true}, rowsAffected: []int64{1, 0}}
	outcome, err := TryEnsureContentSearchIndexes(context.Background(), exec)
	if err != nil {
		t.Fatalf("TryEnsureContentSearchIndexes() error = %v, want nil", err)
	}
	if outcome != ContentSearchIndexTryAlreadyReady {
		t.Fatalf("outcome = %q, want %q", outcome, ContentSearchIndexTryAlreadyReady)
	}
}

func TestTryEnsureContentSearchIndexesPhase2ErrorPathsWrapAndPublishFailed(t *testing.T) {
	t.Parallel()

	beginErr, lockErr, commitErr := errors.New("phase2 begin failed"), errors.New("phase2 lock failed"), errors.New("phase2 commit failed")
	cases := []struct {
		name    string
		exec    *tryLockScriptExecutor
		wantErr error
	}{
		{"phase 2 begin fails", &tryLockScriptExecutor{locks: []bool{true, true}, beginErrs: map[int]error{2: beginErr}}, beginErr},
		{"phase 2 try lock fails", &tryLockScriptExecutor{locks: []bool{true, false, true}, queryErrs: map[int]error{2: lockErr}}, lockErr},
		{"phase 2 commit fails", &tryLockScriptExecutor{locks: []bool{true, true, true}, commitErrs: map[int]error{2: commitErr}}, commitErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outcome, err := TryEnsureContentSearchIndexes(context.Background(), tc.exec)
			if outcome != "" || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got (%q, %v), want empty outcome wrapping %v", outcome, err, tc.wantErr)
			}
			if last := tc.exec.statements[len(tc.exec.statements)-1]; !strings.Contains(last, "state = 'failed'") {
				t.Fatalf("last statement = %q, want failed lifecycle publication", last)
			}
		})
	}
}

func TestTryClaimContentSearchIndexBuildBranches(t *testing.T) {
	t.Parallel()

	beginErr, lockErr, execErr := errors.New("claim begin failed"), errors.New("claim lock failed"), errors.New("claim exec failed")
	rowsErr, commitErr := errors.New("claim rows affected failed"), errors.New("claim commit failed")
	cases := []struct {
		name                      string
		exec                      *tryLockScriptExecutor
		wantAcquired, wantClaimed bool
		wantErr                   error
	}{
		{"begin error", &tryLockScriptExecutor{beginErrs: map[int]error{1: beginErr}}, false, false, beginErr},
		{"lock query error", &tryLockScriptExecutor{queryErrs: map[int]error{1: lockErr}}, false, false, lockErr},
		{"lock busy", &tryLockScriptExecutor{locks: []bool{false}}, false, false, nil},
		{"claim exec error", &tryLockScriptExecutor{locks: []bool{true}, failOn: "state = 'building'", failErr: execErr}, false, false, execErr},
		{"rows affected error", &tryLockScriptExecutor{locks: []bool{true}, rowsAffectedErr: rowsErr}, false, false, rowsErr},
		{"commit error", &tryLockScriptExecutor{locks: []bool{true}, commitErrs: map[int]error{1: commitErr}}, false, false, commitErr},
		{"claimed", &tryLockScriptExecutor{locks: []bool{true}, rowsAffected: []int64{1}}, true, true, nil},
		{"already ready zero rows", &tryLockScriptExecutor{locks: []bool{true}, rowsAffected: []int64{0}}, true, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			acquired, claimed, err := tryClaimContentSearchIndexBuild(context.Background(), tc.exec)
			if acquired != tc.wantAcquired || claimed != tc.wantClaimed {
				t.Fatalf("got (acquired=%t, claimed=%t), want (%t, %t)", acquired, claimed, tc.wantAcquired, tc.wantClaimed)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want wrapping %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
		})
	}
}

func TestTryContentSearchIndexFinalizerLockBranches(t *testing.T) {
	t.Parallel()

	queryErr := errors.New("lock query error")
	rowsIterErr := errors.New("rows iter error")
	scanErr := errors.New("rows scan error")

	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		q := &scriptLockQueryer{err: queryErr}
		acquired, err := tryContentSearchIndexFinalizerLock(context.Background(), q)
		if acquired || !errors.Is(err, queryErr) {
			t.Fatalf("got (%t, %v), want (false, %v)", acquired, err, queryErr)
		}
	})
	t.Run("no row with rows.Err", func(t *testing.T) {
		t.Parallel()
		q := &scriptLockQueryer{rows: &boolRows{read: true, err: rowsIterErr}}
		acquired, err := tryContentSearchIndexFinalizerLock(context.Background(), q)
		if acquired || !errors.Is(err, rowsIterErr) {
			t.Fatalf("got (%t, %v), want (false, %v)", acquired, err, rowsIterErr)
		}
	})
	t.Run("no row without rows.Err", func(t *testing.T) {
		t.Parallel()
		q := &scriptLockQueryer{rows: &boolRows{read: true}}
		acquired, err := tryContentSearchIndexFinalizerLock(context.Background(), q)
		if acquired || err == nil || !strings.Contains(err.Error(), "no row") {
			t.Fatalf("got (%t, %v), want (false, no row error)", acquired, err)
		}
	})
	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		q := &scriptLockQueryer{rows: &boolRows{scanErr: scanErr}}
		acquired, err := tryContentSearchIndexFinalizerLock(context.Background(), q)
		if acquired || !errors.Is(err, scanErr) {
			t.Fatalf("got (%t, %v), want (false, %v)", acquired, err, scanErr)
		}
	})
}

func TestTryMarkContentSearchIndexBuildFailedBranches(t *testing.T) {
	t.Parallel()

	beginErr := errors.New("mark begin failed")
	lockErr := errors.New("mark lock failed")
	execErr := errors.New("mark exec failed")
	commitErr := errors.New("mark commit failed")

	t.Run("success uses bounded timeout and publishes failed", func(t *testing.T) {
		t.Parallel()
		exec := &tryLockScriptExecutor{locks: []bool{true}}
		if err := tryMarkContentSearchIndexBuildFailed(exec); err != nil {
			t.Fatalf("tryMarkContentSearchIndexBuildFailed() error = %v, want nil", err)
		}
		if len(exec.beginDeadlines) != 1 || time.Until(exec.beginDeadlines[0]) <= time.Second {
			t.Fatalf("beginDeadlines = %v, want a deadline >1s in the future (5s timeout)", exec.beginDeadlines)
		}
		exec.assertOrder(t, []string{"pg_try_advisory_xact_lock", "state = 'failed'"})
	})

	t.Run("lock busy skips cleanly", func(t *testing.T) {
		t.Parallel()
		exec := &tryLockScriptExecutor{locks: []bool{false}}
		if err := tryMarkContentSearchIndexBuildFailed(exec); err != nil {
			t.Fatalf("tryMarkContentSearchIndexBuildFailed() error = %v, want nil", err)
		}
		exec.assertOrder(t, []string{"pg_try_advisory_xact_lock"})
	})

	for _, tc := range []struct {
		name    string
		exec    *tryLockScriptExecutor
		wantErr error
	}{
		{"begin error", &tryLockScriptExecutor{beginErrs: map[int]error{1: beginErr}}, beginErr},
		{"lock error", &tryLockScriptExecutor{queryErrs: map[int]error{1: lockErr}}, lockErr},
		{"exec error", &tryLockScriptExecutor{locks: []bool{true}, failOn: "state = 'failed'", failErr: execErr}, execErr},
		{"commit error", &tryLockScriptExecutor{locks: []bool{true}, commitErrs: map[int]error{1: commitErr}}, commitErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tryMarkContentSearchIndexBuildFailed(tc.exec)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want wrapping %v", err, tc.wantErr)
			}
		})
	}
}

// tryLockScriptExecutor scripts the lifecycle: each pg_try_advisory_xact_lock
// query answers the next value of locks, and each UPDATE claim answers the next
// value of rowsAffected (default 1).
type tryLockScriptExecutor struct {
	statements      []string
	locks           []bool
	lockCalls       int
	rowsAffected    []int64
	rowsAffectedErr error
	claimCalls      int
	beginCalls      int
	beginErrs       map[int]error
	beginDeadlines  []time.Time
	queryErrs       map[int]error
	commitCalls     int
	commitErrs      map[int]error
	failOn          string
	failErr         error
}

func (e *tryLockScriptExecutor) Begin(ctx context.Context) (db.Transaction, error) {
	e.beginCalls++
	if deadline, ok := ctx.Deadline(); ok {
		e.beginDeadlines = append(e.beginDeadlines, deadline)
	}
	if err := e.beginErrs[e.beginCalls]; err != nil {
		return nil, err
	}
	return e, nil
}

func (e *tryLockScriptExecutor) Commit() error {
	e.commitCalls++
	return e.commitErrs[e.commitCalls]
}

func (e *tryLockScriptExecutor) Rollback() error { return nil }

func (e *tryLockScriptExecutor) QueryContext(_ context.Context, statement string, _ ...any) (db.Rows, error) {
	e.statements = append(e.statements, statement)
	if !strings.Contains(statement, "pg_try_advisory_xact_lock") {
		return nil, errors.New("unexpected query")
	}
	e.lockCalls++
	if err := e.queryErrs[e.lockCalls]; err != nil {
		return nil, err
	}
	acquired := false
	if e.lockCalls-1 < len(e.locks) {
		acquired = e.locks[e.lockCalls-1]
	}
	return &boolRows{value: acquired}, nil
}

func (e *tryLockScriptExecutor) ExecContext(_ context.Context, statement string, _ ...any) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	if e.failErr != nil && strings.Contains(statement, e.failOn) {
		return nil, e.failErr
	}
	if e.rowsAffectedErr != nil && strings.Contains(statement, "state = 'building'") {
		return errRowsAffectedResult{err: e.rowsAffectedErr}, nil
	}
	affected := int64(1)
	if strings.Contains(statement, "state = 'building'") {
		if e.claimCalls < len(e.rowsAffected) {
			affected = e.rowsAffected[e.claimCalls]
		}
		e.claimCalls++
	}
	return contentSearchIndexResult(affected), nil
}

type errRowsAffectedResult struct{ err error }

func (r errRowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r errRowsAffectedResult) RowsAffected() (int64, error) { return 0, r.err }

type scriptLockQueryer struct {
	rows db.Rows
	err  error
}

func (q *scriptLockQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func (e *tryLockScriptExecutor) assertOrder(t *testing.T, want []string) {
	t.Helper()
	if len(e.statements) != len(want) {
		t.Fatalf("statement count = %d, want %d: %v", len(e.statements), len(want), e.statements)
	}
	for i, substring := range want {
		if !strings.Contains(e.statements[i], substring) {
			t.Fatalf("statement[%d] = %q, want substring %q", i, e.statements[i], substring)
		}
	}
}

type boolRows struct {
	value   bool
	read    bool
	err     error
	scanErr error
}

func (r *boolRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *boolRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) != 1 {
		return errors.New("want one destination")
	}
	target, ok := dest[0].(*bool)
	if !ok {
		return errors.New("want *bool destination")
	}
	*target = r.value
	return nil
}

func (r *boolRows) Err() error   { return r.err }
func (r *boolRows) Close() error { return nil }
