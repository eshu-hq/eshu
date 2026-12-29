// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// plainExecQueryer implements db.ExecQueryer without the repeatable-read
// beginner surface, for the unsupported-database branch.
type plainExecQueryer struct{}

func (plainExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("plainExecQueryer: unexpected query")
}

func (plainExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("plainExecQueryer: unexpected exec")
}

// nilTxBeginner returns a nil transaction with no error.
type nilTxBeginner struct{ plainExecQueryer }

func (nilTxBeginner) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, nil
}

// stubLSNReader records the fence it was asked for and optionally runs load.
type stubLSNReader struct {
	err    error
	gotLSN string
	calls  int
}

func (s *stubLSNReader) ReadAtOrAfterLSN(ctx context.Context, minLSN string, fn func(context.Context, db.Queryer) error) error {
	s.calls++
	s.gotLSN = minLSN
	if s.err != nil {
		return s.err
	}
	return fn(ctx, &fake.ExecQueryer{})
}

func lsnRows(lsn string) fake.Rows {
	return fake.Rows{Data: [][]any{{sql.NullString{String: lsn, Valid: true}}}}
}

func TestResolveCurrentPrimaryWALMinLSN(t *testing.T) {
	t.Run("returns trimmed primary LSN", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("  0/ABC  ")}}
		lsn, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if err != nil {
			t.Fatalf("ResolveCurrentPrimaryWALMinLSN: %v", err)
		}
		if lsn != "0/ABC" {
			t.Fatalf("lsn = %q, want trimmed %q", lsn, "0/ABC")
		}
		if len(database.Queries) != 1 || database.Queries[0].Query != pgshared.PrimaryCurrentWALLSNQuery {
			t.Fatalf("queries = %+v, want one PrimaryCurrentWALLSNQuery", database.Queries)
		}
	})

	t.Run("query error is wrapped", func(t *testing.T) {
		boom := errors.New("boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		_, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped boom", err)
		}
		if !strings.Contains(err.Error(), "resolve current primary WAL minimum LSN") {
			t.Fatalf("err = %q, want resolve context", err)
		}
	})

	t.Run("iteration error after empty result surfaces", func(t *testing.T) {
		boom := errors.New("iter boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{IterErr: boom}}}
		_, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped iter boom", err)
		}
	})

	t.Run("iteration error after a scanned row surfaces", func(t *testing.T) {
		boom := errors.New("iter boom")
		rows := lsnRows("0/ABC")
		rows.IterErr = boom
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{rows}}
		_, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped iter boom", err)
		}
	})

	t.Run("scan error surfaces", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{42}}}}}
		_, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if err == nil {
			t.Fatal("err = nil, want scan error for non-NullString row")
		}
	})

	t.Run("ErrNoRows reads as empty LSN without error", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sql.ErrNoRows}}}
		lsn, err := pgshared.ResolveCurrentPrimaryWALMinLSN(context.Background(), database)
		if err != nil || lsn != "" {
			t.Fatalf("lsn=%q err=%v, want empty and nil", lsn, err)
		}
	})
}

func TestResolveScopeGenerationCommittedLSN(t *testing.T) {
	t.Run("found generation LSN wins with trimmed arguments", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("0/GEN")}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, " scope-a ", " gen-a1 ")
		if err != nil {
			t.Fatalf("ResolveScopeGenerationCommittedLSN: %v", err)
		}
		if lsn != "0/GEN" {
			t.Fatalf("lsn = %q, want 0/GEN", lsn)
		}
		if len(database.Queries) != 1 {
			t.Fatalf("queries = %d, want 1 (no primary fallback)", len(database.Queries))
		}
		got := database.Queries[0]
		if got.Query != pgshared.ScopeGenerationCommittedLSNQuery {
			t.Fatalf("query = %q, want ScopeGenerationCommittedLSNQuery", got.Query)
		}
		if len(got.Args) != 2 || got.Args[0] != "gen-a1" || got.Args[1] != "scope-a" {
			t.Fatalf("args = %v, want trimmed [gen-a1 scope-a]", got.Args)
		}
	})

	t.Run("empty generation skips the lookup", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("0/TIP")}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, "scope-a", "  ")
		if err != nil || lsn != "0/TIP" {
			t.Fatalf("lsn=%q err=%v, want 0/TIP", lsn, err)
		}
		if len(database.Queries) != 1 || database.Queries[0].Query != pgshared.PrimaryCurrentWALLSNQuery {
			t.Fatalf("queries = %+v, want only the primary tip query", database.Queries)
		}
	})

	t.Run("missing generation falls back to primary tip", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}, lsnRows("0/TIP")}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, "scope-a", "gen-missing")
		if err != nil || lsn != "0/TIP" {
			t.Fatalf("lsn=%q err=%v, want 0/TIP fallback", lsn, err)
		}
		if len(database.Queries) != 2 || database.Queries[1].Query != pgshared.PrimaryCurrentWALLSNQuery {
			t.Fatalf("queries = %+v, want generation lookup then primary tip", database.Queries)
		}
	})

	t.Run("blank generation LSN falls back to primary tip", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("   "), lsnRows("0/TIP")}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, "scope-a", "gen-a1")
		if err != nil || lsn != "0/TIP" {
			t.Fatalf("lsn=%q err=%v, want 0/TIP fallback", lsn, err)
		}
	})

	t.Run("generation lookup error is wrapped and stops", func(t *testing.T) {
		boom := errors.New("lookup boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}, lsnRows("0/TIP")}}
		_, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, "scope-a", "gen-a1")
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "resolve scope generation minimum LSN") {
			t.Fatalf("err = %v, want wrapped lookup boom", err)
		}
		if len(database.Queries) != 1 {
			t.Fatalf("queries = %d, want 1 (no fallback after a hard error)", len(database.Queries))
		}
	})

	t.Run("primary fallback error is wrapped", func(t *testing.T) {
		boom := errors.New("tip boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		_, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), database, "", "")
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "resolve scope generation minimum LSN") {
			t.Fatalf("err = %v, want wrapped tip boom", err)
		}
	})
}

func TestCapturePrimaryWALLSN(t *testing.T) {
	t.Run("direct query handle wins over beginner", func(t *testing.T) {
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("0/DIRECT")}}
		beginner := &fake.Beginner{}
		lsn, err := pgshared.CapturePrimaryWALLSN(context.Background(), database, beginner)
		if err != nil || lsn != "0/DIRECT" {
			t.Fatalf("lsn=%q err=%v, want 0/DIRECT", lsn, err)
		}
		if beginner.BeginCalls != 0 {
			t.Fatalf("BeginCalls = %d, want 0", beginner.BeginCalls)
		}
	})

	t.Run("direct query error is wrapped", func(t *testing.T) {
		boom := errors.New("boom")
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}
		_, err := pgshared.CapturePrimaryWALLSN(context.Background(), database, nil)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "capture primary WAL LSN") {
			t.Fatalf("err = %v, want wrapped boom", err)
		}
	})

	t.Run("both handles missing is an error", func(t *testing.T) {
		_, err := pgshared.CapturePrimaryWALLSN(context.Background(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "primary database or beginner is required") {
			t.Fatalf("err = %v, want missing-handle error", err)
		}
	})

	t.Run("beginner path reads inside a transaction and rolls back", func(t *testing.T) {
		tx := &fake.Tx{ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{lsnRows("0/TX")}}}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		lsn, err := pgshared.CapturePrimaryWALLSN(context.Background(), nil, beginner)
		if err != nil || lsn != "0/TX" {
			t.Fatalf("lsn=%q err=%v, want 0/TX", lsn, err)
		}
		if !tx.RolledBack || tx.Committed {
			t.Fatalf("RolledBack=%v Committed=%v, want rollback only", tx.RolledBack, tx.Committed)
		}
	})

	t.Run("begin error is wrapped", func(t *testing.T) {
		boom := errors.New("begin boom")
		beginner := &fake.Beginner{BeginErr: boom}
		_, err := pgshared.CapturePrimaryWALLSN(context.Background(), nil, beginner)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "begin primary WAL LSN capture") {
			t.Fatalf("err = %v, want wrapped begin boom", err)
		}
	})

	t.Run("transaction query error is wrapped", func(t *testing.T) {
		boom := errors.New("tx boom")
		tx := &fake.Tx{ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: boom}}}}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		_, err := pgshared.CapturePrimaryWALLSN(context.Background(), nil, beginner)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "capture primary WAL LSN") {
			t.Fatalf("err = %v, want wrapped tx boom", err)
		}
		if !tx.RolledBack {
			t.Fatal("transaction was not rolled back after the failed capture")
		}
	})
}
