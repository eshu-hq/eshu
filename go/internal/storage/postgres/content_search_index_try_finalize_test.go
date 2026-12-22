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

	if _, err := TryEnsureContentSearchIndexes(context.Background(), nil); err == nil {
		t.Fatal("TryEnsureContentSearchIndexes(nil) error = nil, want error")
	}
}

// tryLockScriptExecutor scripts the lifecycle: each pg_try_advisory_xact_lock
// query answers the next value of locks, and each UPDATE claim answers the next
// value of rowsAffected (default 1).
type tryLockScriptExecutor struct {
	statements   []string
	locks        []bool
	lockCalls    int
	rowsAffected []int64
	claimCalls   int
	failOn       string
	failErr      error
}

func (e *tryLockScriptExecutor) Begin(context.Context) (db.Transaction, error) { return e, nil }
func (e *tryLockScriptExecutor) Commit() error                                 { return nil }
func (e *tryLockScriptExecutor) Rollback() error                               { return nil }

func (e *tryLockScriptExecutor) QueryContext(_ context.Context, statement string, _ ...any) (db.Rows, error) {
	e.statements = append(e.statements, statement)
	if !strings.Contains(statement, "pg_try_advisory_xact_lock") {
		return nil, errors.New("unexpected query")
	}
	acquired := false
	if e.lockCalls < len(e.locks) {
		acquired = e.locks[e.lockCalls]
	}
	e.lockCalls++
	return &boolRows{value: acquired}, nil
}

func (e *tryLockScriptExecutor) ExecContext(_ context.Context, statement string, _ ...any) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	if e.failErr != nil && strings.Contains(statement, e.failOn) {
		return nil, e.failErr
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
	value bool
	read  bool
}

func (r *boolRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *boolRows) Scan(dest ...any) error {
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

func (r *boolRows) Err() error   { return nil }
func (r *boolRows) Close() error { return nil }
