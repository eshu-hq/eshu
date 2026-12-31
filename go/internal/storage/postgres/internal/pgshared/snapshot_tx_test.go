// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// stubRows is a db.Rows whose Scan always fails with scanErr, so a test can
// require an errors.Is chain through a production %w wrap.
type stubRows struct {
	scanErr error
	served  bool
}

func (r *stubRows) Next() bool {
	if r.served {
		return false
	}
	r.served = true
	return true
}

func (r *stubRows) Scan(...any) error { return r.scanErr }
func (r *stubRows) Err() error        { return nil }
func (r *stubRows) Close() error      { return nil }

// stubQueryer hands out one fixed cursor.
type stubQueryer struct{ rows db.Rows }

func (s stubQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return s.rows, nil
}

func TestSetBoundedReadTimeout(t *testing.T) {
	t.Run("binds text and numeric millisecond forms", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
		if err := pgshared.SetBoundedReadTimeout(context.Background(), database, 1500*time.Millisecond); err != nil {
			t.Fatalf("SetBoundedReadTimeout: %v", err)
		}
		if len(database.Queries) != 1 || database.Queries[0].Query != pgshared.SetBoundedReadTimeoutQuery {
			t.Fatalf("queries = %+v, want one SetBoundedReadTimeoutQuery", database.Queries)
		}
		args := database.Queries[0].Args
		if len(args) != 2 || args[0] != "1500ms" || args[1] != int64(1500) {
			t.Fatalf("args = %v, want [1500ms 1500]", args)
		}
	})

	t.Run("non-positive timeouts clamp to one millisecond", func(t *testing.T) {
		for _, timeout := range []time.Duration{0, -time.Second} {
			database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
			if err := pgshared.SetBoundedReadTimeout(context.Background(), database, timeout); err != nil {
				t.Fatalf("SetBoundedReadTimeout(%v): %v", timeout, err)
			}
			args := database.Queries[0].Args
			if len(args) != 2 || args[0] != "1ms" || args[1] != int64(1) {
				t.Fatalf("timeout %v: args = %v, want [1ms 1]", timeout, args)
			}
		}
	})

	t.Run("query error propagates unwrapped", func(t *testing.T) {
		boom := errors.New("boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		err := pgshared.SetBoundedReadTimeout(context.Background(), database, time.Second)
		if err != boom {
			t.Fatalf("err = %v, want the bare boom", err)
		}
	})

	t.Run("close error propagates", func(t *testing.T) {
		boom := errors.New("close boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{CloseErr: boom}}}
		err := pgshared.SetBoundedReadTimeout(context.Background(), database, time.Second)
		if err != boom {
			t.Fatalf("err = %v, want the close error", err)
		}
	})
}

func TestQueryScopeIDsRaw(t *testing.T) {
	t.Run("returns ids in row order", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"scope-b"}, {"scope-a"}}}}}
		got, err := pgshared.QueryScopeIDsRaw(context.Background(), database, "SELECT scope", "arg-1")
		if err != nil {
			t.Fatalf("QueryScopeIDsRaw: %v", err)
		}
		if fmt.Sprint(got) != "[scope-b scope-a]" {
			t.Fatalf("got = %v, want row order preserved", got)
		}
		if len(database.Queries[0].Args) != 1 || database.Queries[0].Args[0] != "arg-1" {
			t.Fatalf("args = %v, want [arg-1]", database.Queries[0].Args)
		}
	})

	t.Run("empty result is nil without error", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
		got, err := pgshared.QueryScopeIDsRaw(context.Background(), database, "SELECT scope")
		if err != nil || got != nil {
			t.Fatalf("got=%v err=%v, want nil and nil", got, err)
		}
	})

	t.Run("query error propagates unwrapped", func(t *testing.T) {
		boom := errors.New("boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		_, err := pgshared.QueryScopeIDsRaw(context.Background(), database, "SELECT scope")
		if err != boom {
			t.Fatalf("err = %v, want the bare boom", err)
		}
	})

	t.Run("scan error is wrapped with the fan-out context", func(t *testing.T) {
		sentinel := errors.New("scan sentinel")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{42}}}}}
		_, err := pgshared.QueryScopeIDsRaw(context.Background(), database, "SELECT scope")
		if err == nil || !strings.Contains(err.Error(), "scan supply chain impact fan-out scope") {
			t.Fatalf("err = %v, want wrapped scan error", err)
		}
		// The wrap must stay errors.Is-transparent (%w): drive a sentinel
		// scan failure through a stub cursor and require the chain.
		stub := stubQueryer{rows: &stubRows{scanErr: sentinel}}
		_, err = pgshared.QueryScopeIDsRaw(context.Background(), stub, "SELECT scope")
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want errors.Is chain to the scan sentinel", err)
		}
	})

	t.Run("iteration error after the rows surfaces", func(t *testing.T) {
		boom := errors.New("iter boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"scope-a"}}, IterErr: boom}}}
		_, err := pgshared.QueryScopeIDsRaw(context.Background(), database, "SELECT scope")
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want iter boom", err)
		}
	})
}

func TestWithReadOnlyRepeatableRead(t *testing.T) {
	loadOK := func(db.Queryer) error { return nil }

	t.Run("unsupported database is refused", func(t *testing.T) {
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), plainExecQueryer{}, loadOK)
		if err == nil || !strings.Contains(err.Error(), "does not support read-only repeatable-read") {
			t.Fatalf("err = %v, want unsupported-database refusal", err)
		}
	})

	t.Run("begin error is wrapped", func(t *testing.T) {
		boom := errors.New("begin boom")
		database := &fake.ExecQueryer{BeginReadOnlyRepeatableReadErr: boom}
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, loadOK)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "begin read-only repeatable-read transaction") {
			t.Fatalf("err = %v, want wrapped begin boom", err)
		}
	})

	t.Run("nil transaction is refused", func(t *testing.T) {
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), nilTxBeginner{}, loadOK)
		if err == nil || !strings.Contains(err.Error(), "nil transaction") {
			t.Fatalf("err = %v, want nil-transaction refusal", err)
		}
	})

	t.Run("success commits exactly once and never rolls back", func(t *testing.T) {
		database := &fake.ExecQueryer{}
		loaded := false
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, func(queryer db.Queryer) error {
			loaded = queryer != nil
			return nil
		})
		if err != nil {
			t.Fatalf("WithReadOnlyRepeatableRead: %v", err)
		}
		if !loaded {
			t.Fatal("load did not receive the transaction queryer")
		}
		if database.TransactionCommitCalls != 1 || database.TransactionRollbackCalls != 0 {
			t.Fatalf("commits=%d rollbacks=%d, want 1 and 0",
				database.TransactionCommitCalls, database.TransactionRollbackCalls)
		}
	})

	t.Run("load error returns bare and rolls back", func(t *testing.T) {
		boom := errors.New("load boom")
		database := &fake.ExecQueryer{}
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, func(db.Queryer) error { return boom })
		if err != boom {
			t.Fatalf("err = %v, want the bare load error", err)
		}
		if database.TransactionRollbackCalls != 1 || database.TransactionCommitCalls != 0 {
			t.Fatalf("rollbacks=%d commits=%d, want 1 and 0",
				database.TransactionRollbackCalls, database.TransactionCommitCalls)
		}
	})

	t.Run("rollback failure joins the load error", func(t *testing.T) {
		loadBoom := errors.New("load boom")
		rollbackBoom := errors.New("rollback boom")
		database := &fake.ExecQueryer{TransactionRollbackErr: rollbackBoom}
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, func(db.Queryer) error { return loadBoom })
		if !errors.Is(err, loadBoom) || !errors.Is(err, rollbackBoom) {
			t.Fatalf("err = %v, want load and rollback errors joined", err)
		}
	})

	t.Run("ErrTxDone rollback is swallowed", func(t *testing.T) {
		loadBoom := errors.New("load boom")
		database := &fake.ExecQueryer{TransactionRollbackErr: sql.ErrTxDone}
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, func(db.Queryer) error { return loadBoom })
		if !errors.Is(err, loadBoom) || errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("err = %v, want load error without ErrTxDone", err)
		}
	})

	t.Run("commit error is wrapped and rolls back", func(t *testing.T) {
		boom := errors.New("commit boom")
		database := &fake.ExecQueryer{TransactionCommitErr: boom}
		err := pgshared.WithReadOnlyRepeatableRead(context.Background(), database, loadOK)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "commit read-only repeatable-read transaction") {
			t.Fatalf("err = %v, want wrapped commit boom", err)
		}
		if database.TransactionRollbackCalls != 1 {
			t.Fatalf("rollbacks = %d, want 1 after a failed commit", database.TransactionRollbackCalls)
		}
	})
}

func TestWithLSNFencedOrRepeatableRead(t *testing.T) {
	t.Run("fenced reader receives the resolved LSN", func(t *testing.T) {
		reader := &stubLSNReader{}
		loaded := false
		err := pgshared.WithLSNFencedOrRepeatableRead(context.Background(), &fake.ExecQueryer{}, reader,
			func(context.Context) (string, error) { return "0/FENCE", nil },
			func(context.Context, db.Queryer) error { loaded = true; return nil })
		if err != nil {
			t.Fatalf("WithLSNFencedOrRepeatableRead: %v", err)
		}
		if reader.calls != 1 || reader.gotLSN != "0/FENCE" || !loaded {
			t.Fatalf("calls=%d lsn=%q loaded=%v, want one fenced load at 0/FENCE", reader.calls, reader.gotLSN, loaded)
		}
	})

	t.Run("resolve error propagates and the reader is not called", func(t *testing.T) {
		boom := errors.New("resolve boom")
		reader := &stubLSNReader{}
		err := pgshared.WithLSNFencedOrRepeatableRead(context.Background(), &fake.ExecQueryer{}, reader,
			func(context.Context) (string, error) { return "", boom },
			func(context.Context, db.Queryer) error { return nil })
		if err != boom {
			t.Fatalf("err = %v, want the bare resolve error", err)
		}
		if reader.calls != 0 {
			t.Fatalf("reader calls = %d, want 0", reader.calls)
		}
	})

	t.Run("reader error propagates", func(t *testing.T) {
		boom := errors.New("read boom")
		reader := &stubLSNReader{err: boom}
		err := pgshared.WithLSNFencedOrRepeatableRead(context.Background(), &fake.ExecQueryer{}, reader,
			func(context.Context) (string, error) { return "0/FENCE", nil },
			func(context.Context, db.Queryer) error { return nil })
		if err != boom {
			t.Fatalf("err = %v, want the bare reader error", err)
		}
	})

	t.Run("nil reader falls back to repeatable read on the primary", func(t *testing.T) {
		database := &fake.ExecQueryer{}
		resolved := false
		err := pgshared.WithLSNFencedOrRepeatableRead(context.Background(), database, nil,
			func(context.Context) (string, error) { resolved = true; return "0/UNUSED", nil },
			func(context.Context, db.Queryer) error { return nil })
		if err != nil {
			t.Fatalf("WithLSNFencedOrRepeatableRead: %v", err)
		}
		if resolved {
			t.Fatal("resolveLSN ran on the repeatable-read fallback path")
		}
		if database.BeginReadOnlyRepeatableReadCalls != 1 || database.TransactionCommitCalls != 1 {
			t.Fatalf("begins=%d commits=%d, want one committed repeatable-read transaction",
				database.BeginReadOnlyRepeatableReadCalls, database.TransactionCommitCalls)
		}
	})
}

func requireQueryFragments(t *testing.T, name, haystack string, needles []string) {
	t.Helper()
	for _, needle := range needles {
		if !strings.Contains(haystack, needle) {
			t.Fatalf("%s missing %q:\n%s", name, needle, haystack)
		}
	}
}

func TestSnapshotQueryConstants(t *testing.T) {
	if pgshared.PrimaryCurrentWALLSNQuery != `SELECT pg_current_wal_lsn()::text` {
		t.Fatalf("PrimaryCurrentWALLSNQuery = %q", pgshared.PrimaryCurrentWALLSNQuery)
	}
	requireQueryFragments(t, "ScopeGenerationCommittedLSNQuery", pgshared.ScopeGenerationCommittedLSNQuery,
		[]string{"COALESCE(committed_lsn, pg_current_wal_lsn())::text", "FROM scope_generations", "generation_id = $1", "scope_id = $2"})
	requireQueryFragments(t, "SetBoundedReadTimeoutQuery", pgshared.SetBoundedReadTimeoutQuery,
		[]string{"set_config(", "'statement_timeout'", "current_setting('statement_timeout') = '0'", "LEAST("})
}

type wrappingRepeatableReadDB struct {
	inner db.ExecQueryer
}

func (w *wrappingRepeatableReadDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return w.inner.ExecContext(ctx, query, args...)
}

func (w *wrappingRepeatableReadDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return w.inner.QueryContext(ctx, query, args...)
}

// BeginReadOnlyRepeatableRead intentionally exists on the wrapper (mirroring
// *InstrumentedDB) so tests prove unwrapping inspects the inner handle rather
// than trusting the wrapper's forwarding method.
func (w *wrappingRepeatableReadDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, errors.New("not used")
}

func (w *wrappingRepeatableReadDB) UnwrapExecQueryer() db.ExecQueryer {
	if w == nil {
		return nil
	}
	return w.inner
}

func TestDatabaseSupportsReadOnlyRepeatableRead(t *testing.T) {
	if pgshared.DatabaseSupportsReadOnlyRepeatableRead(nil) {
		t.Fatal("nil database reported repeatable-read support")
	}
	if pgshared.DatabaseSupportsReadOnlyRepeatableRead(plainExecQueryer{}) {
		t.Fatal("plain ExecQueryer reported repeatable-read support")
	}
	if !pgshared.DatabaseSupportsReadOnlyRepeatableRead(&fake.ExecQueryer{}) {
		t.Fatal("fake.ExecQueryer did not report repeatable-read support")
	}
	var typedNil *wrappingRepeatableReadDB
	if pgshared.DatabaseSupportsReadOnlyRepeatableRead(typedNil) {
		t.Fatal("typed-nil wrapper reported repeatable-read support")
	}
	if pgshared.DatabaseSupportsReadOnlyRepeatableRead(&wrappingRepeatableReadDB{inner: plainExecQueryer{}}) {
		t.Fatal("wrapper around plain ExecQueryer reported repeatable-read support")
	}
	if !pgshared.DatabaseSupportsReadOnlyRepeatableRead(&wrappingRepeatableReadDB{inner: &fake.ExecQueryer{}}) {
		t.Fatal("wrapper around fake.ExecQueryer did not report repeatable-read support")
	}
	nested := &wrappingRepeatableReadDB{inner: &wrappingRepeatableReadDB{inner: &fake.ExecQueryer{}}}
	if !pgshared.DatabaseSupportsReadOnlyRepeatableRead(nested) {
		t.Fatal("nested wrapper around fake.ExecQueryer did not report repeatable-read support")
	}
}
