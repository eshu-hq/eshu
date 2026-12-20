// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestRecordPendingRepoReopenUpsertsGenerationFencedRow proves the #12248
// Wave 2A record path: one UPSERT keyed by scope_id that replaces the row
// for a newer generation (resetting the backoff clock) while a same-generation
// re-record keeps the in-flight backoff and only refreshes last_error.
func TestRecordPendingRepoReopenUpsertsGenerationFencedRow(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	if err := RecordPendingRepoReopen(context.Background(), db, "repo:github.com/example/a", "gen-5", "boom"); err != nil {
		t.Fatalf("RecordPendingRepoReopen() error = %v, want nil", err)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(db.execs))
	}
	call := db.execs[0]
	if len(call.args) != 3 || call.args[0] != "repo:github.com/example/a" || call.args[1] != "gen-5" || call.args[2] != "boom" {
		t.Fatalf("exec args = %#v, want [scope generation cause]", call.args)
	}
	for _, want := range []string{
		"INSERT INTO config_state_drift_repo_reopen_pending",
		"WHERE EXISTS (",
		"FROM ingestion_scopes AS scope",
		"scope.active_generation_id = $2",
		"ON CONFLICT (scope_id) DO UPDATE",
		"generation_id IS DISTINCT FROM EXCLUDED.generation_id",
		"attempt_count = CASE",
		"next_retry_at = CASE",
		"last_error = EXCLUDED.last_error",
		"scope.active_generation_id = EXCLUDED.generation_id",
	} {
		if !strings.Contains(call.query, want) {
			t.Fatalf("record query = %q, want substring %q", call.query, want)
		}
	}
}

// TestRecordPendingRepoReopenFailsClosed proves empty scope/generation IDs
// and a nil queryer are rejected before any SQL runs, so a caller bug can
// never plant a poison marker row no generation fence can clear.
func TestRecordPendingRepoReopenFailsClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		scope string
		gen   string
	}{
		{name: "empty scope", scope: "", gen: "gen-1"},
		{name: "blank scope", scope: "  ", gen: "gen-1"},
		{name: "empty generation", scope: "repo:x", gen: ""},
		{name: "blank generation", scope: "repo:x", gen: "  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{}
			if err := RecordPendingRepoReopen(ctx, db, tc.scope, tc.gen, "boom"); err == nil {
				t.Fatal("RecordPendingRepoReopen() error = nil, want non-nil")
			}
			if len(db.execs) != 0 {
				t.Fatalf("exec count = %d, want 0 (fail closed before SQL)", len(db.execs))
			}
		})
	}
	if err := RecordPendingRepoReopen(ctx, nil, "repo:x", "gen-1", "boom"); err == nil {
		t.Fatal("nil queryer: RecordPendingRepoReopen() error = nil, want non-nil")
	}
}

// TestRecordPendingRepoReopenWrapsExecError proves a record failure surfaces
// with context so the hook's ERROR log names the failing operation.
func TestRecordPendingRepoReopenWrapsExecError(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execErr: errors.New("conn reset")}
	err := RecordPendingRepoReopen(context.Background(), db, "repo:x", "gen-1", "boom")
	if err == nil {
		t.Fatal("RecordPendingRepoReopen() error = nil, want non-nil")
	}
	if !errors.Is(err, db.execErr) {
		t.Fatalf("RecordPendingRepoReopen() error = %v, want wrapped %v", err, db.execErr)
	}
}

// TestClaimDuePendingRepoReopensScansClaimedRows proves the claim path is one
// short UPDATE...RETURNING statement (no lock is held across the trigger
// call, which runs after this returns) selecting due rows oldest-first with
// FOR UPDATE SKIP LOCKED so concurrent sweepers claim disjoint sets.
func TestClaimDuePendingRepoReopensScansClaimedRows(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
		{"repo:a", "gen-1", 1},
		{"repo:b", "gen-2", 3},
	}}}}
	got, err := ClaimDuePendingRepoReopens(context.Background(), db, 50)
	if err != nil {
		t.Fatalf("ClaimDuePendingRepoReopens() error = %v, want nil", err)
	}
	want := []PendingRepoReopen{
		{ScopeID: "repo:a", GenerationID: "gen-1", AttemptCount: 1},
		{ScopeID: "repo:b", GenerationID: "gen-2", AttemptCount: 3},
	}
	if len(got) != len(want) {
		t.Fatalf("ClaimDuePendingRepoReopens() = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("claimed[%d] = %#v, want %#v", i, got[i], want[i])
		}
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want exactly 1 (single-statement claim)", len(db.queries))
	}
	call := db.queries[0]
	if len(call.args) != 1 || call.args[0] != 50 {
		t.Fatalf("query args = %#v, want [50]", call.args)
	}
	for _, wantClause := range []string{
		"UPDATE config_state_drift_repo_reopen_pending",
		"next_retry_at <= NOW()",
		"ORDER BY next_retry_at, scope_id",
		"LIMIT $1",
		"FOR UPDATE SKIP LOCKED",
		"RETURNING",
		"LEAST(POWER(2, LEAST(",
		"INTERVAL '30 minutes'",
		"attempt_count = ",
		"attempt_count + 1",
	} {
		if !strings.Contains(call.query, wantClause) {
			t.Fatalf("claim query = %q, want substring %q", call.query, wantClause)
		}
	}
}

// TestClaimDuePendingRepoReopensDefaultsNonPositiveLimit proves a
// zero/negative limit falls back to the bounded default instead of sending
// an invalid or unbounded LIMIT.
func TestClaimDuePendingRepoReopensDefaultsNonPositiveLimit(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	if _, err := ClaimDuePendingRepoReopens(context.Background(), db, 0); err != nil {
		t.Fatalf("ClaimDuePendingRepoReopens() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 1 || got[0] != DefaultPendingRepoReopenClaimLimit {
		t.Fatalf("query args = %#v, want [%d] (default limit)", got, DefaultPendingRepoReopenClaimLimit)
	}
}

// TestClaimDuePendingRepoReopensSurfacesErrors proves query, scan, and
// iteration failures are wrapped with context instead of swallowed.
func TestClaimDuePendingRepoReopensSurfacesErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	queryErr := errors.New("db unavailable")
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: queryErr}}}
	if _, err := ClaimDuePendingRepoReopens(ctx, db, 10); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryErr)
	}

	scanErr := errors.New("scan column mismatch")
	scanDB := &pendingScanErrQueryer{scanErr: scanErr}
	if _, err := ClaimDuePendingRepoReopens(ctx, scanDB, 10); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}

	iterErr := errors.New("conn lost mid-iteration")
	iterDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{iterErr: iterErr}}}
	if _, err := ClaimDuePendingRepoReopens(ctx, iterDB, 10); !errors.Is(err, iterErr) {
		t.Fatalf("iteration error = %v, want wrapped %v", err, iterErr)
	}

	if _, err := ClaimDuePendingRepoReopens(ctx, nil, 10); err == nil {
		t.Fatal("nil queryer: error = nil, want non-nil")
	}
}

// TestClearPendingRepoReopenDeletesGenerationGuardedRow proves the clear is a
// (scope_id, generation_id) fenced DELETE, so an older generation's retry
// success can never clear a newer generation's pending row.
func TestClearPendingRepoReopenDeletesGenerationGuardedRow(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	if err := ClearPendingRepoReopen(context.Background(), db, "repo:a", "gen-1"); err != nil {
		t.Fatalf("ClearPendingRepoReopen() error = %v, want nil", err)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(db.execs))
	}
	call := db.execs[0]
	if len(call.args) != 2 || call.args[0] != "repo:a" || call.args[1] != "gen-1" {
		t.Fatalf("exec args = %#v, want [scope generation]", call.args)
	}
	for _, want := range []string{
		"DELETE FROM config_state_drift_repo_reopen_pending",
		"scope_id = $1",
		"generation_id = $2",
	} {
		if !strings.Contains(call.query, want) {
			t.Fatalf("clear query = %q, want substring %q", call.query, want)
		}
	}
	if err := ClearPendingRepoReopen(context.Background(), nil, "repo:a", "gen-1"); err == nil {
		t.Fatal("nil queryer: ClearPendingRepoReopen() error = nil, want non-nil")
	}
	clearErr := errors.New("clear conn reset")
	errDB := &fakeExecQueryer{execErr: clearErr}
	if err := ClearPendingRepoReopen(context.Background(), errDB, "repo:a", "gen-1"); !errors.Is(err, clearErr) {
		t.Fatalf("ClearPendingRepoReopen() error = %v, want wrapped %v", err, clearErr)
	}
}

// TestUpdatePendingRepoReopenErrorSetsLastErrorGuarded proves a failed retry
// refreshes last_error on the exact (scope_id, generation_id) row without
// touching the claim step's backed-off next_retry_at.
func TestUpdatePendingRepoReopenErrorSetsLastErrorGuarded(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	if err := UpdatePendingRepoReopenError(context.Background(), db, "repo:a", "gen-1", "retry boom"); err != nil {
		t.Fatalf("UpdatePendingRepoReopenError() error = %v, want nil", err)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(db.execs))
	}
	call := db.execs[0]
	if len(call.args) != 3 || call.args[0] != "repo:a" || call.args[1] != "gen-1" || call.args[2] != "retry boom" {
		t.Fatalf("exec args = %#v, want [scope generation error]", call.args)
	}
	for _, want := range []string{
		"UPDATE config_state_drift_repo_reopen_pending",
		"last_error = $3",
		"scope_id = $1",
		"generation_id = $2",
	} {
		if !strings.Contains(call.query, want) {
			t.Fatalf("update query = %q, want substring %q", call.query, want)
		}
	}
	if strings.Contains(call.query, "next_retry_at") {
		t.Fatalf("update query = %q, must not touch the claim step's backed-off next_retry_at", call.query)
	}
	if strings.Contains(call.query, "attempt_count") {
		t.Fatalf("update query = %q, must not touch attempt_count (the claim step owns it)", call.query)
	}
	if err := UpdatePendingRepoReopenError(context.Background(), nil, "repo:a", "gen-1", "x"); err == nil {
		t.Fatal("nil queryer: UpdatePendingRepoReopenError() error = nil, want non-nil")
	}
	updateErr := errors.New("update conn reset")
	errDB := &fakeExecQueryer{execErr: updateErr}
	if err := UpdatePendingRepoReopenError(context.Background(), errDB, "repo:a", "gen-1", "x"); !errors.Is(err, updateErr) {
		t.Fatalf("UpdatePendingRepoReopenError() error = %v, want wrapped %v", err, updateErr)
	}
}

type pendingScanErrQueryer struct {
	scanErr error
}

func (q *pendingScanErrQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected ExecContext")
}

func (q *pendingScanErrQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &pendingScanErrRows{scanErr: q.scanErr}, nil
}

type pendingScanErrRows struct {
	scanErr error
	called  bool
}

func (r *pendingScanErrRows) Next() bool {
	if r.called {
		return false
	}
	r.called = true
	return true
}

func (r *pendingScanErrRows) Scan(...any) error { return r.scanErr }
func (r *pendingScanErrRows) Err() error        { return nil }
func (r *pendingScanErrRows) Close() error      { return nil }
