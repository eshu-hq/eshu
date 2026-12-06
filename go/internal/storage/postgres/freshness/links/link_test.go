// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type cursorMissDB struct {
	scopeExists bool
	scopeErr    error
	committed   bool
	rolledBack  bool
}

func (d *cursorMissDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return okResult{}, nil
}

func (d *cursorMissDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case lockCursorQuery:
		return &scriptedRows{}, nil
	case scopeExistsQuery:
		if d.scopeErr != nil {
			return nil, d.scopeErr
		}
		return &scriptedRows{values: []any{d.scopeExists}}, nil
	default:
		return nil, fmt.Errorf("cursorMissDB: unexpected query %.60q", query)
	}
}

func (d *cursorMissDB) Begin(context.Context) (db.Transaction, error) {
	return &cursorMissTx{db: d}, nil
}

type cursorMissTx struct{ db *cursorMissDB }

func (t *cursorMissTx) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, q, a...)
}

func (t *cursorMissTx) QueryContext(ctx context.Context, q string, a ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, q, a...)
}

func (t *cursorMissTx) Commit() error {
	t.db.committed = true
	return nil
}

func (t *cursorMissTx) Rollback() error {
	t.db.rolledBack = true
	return nil
}

func TestLinkNextCursorMissDistinguishesDeletedScopeFromLockedCursor(t *testing.T) {
	t.Run("deleted scope returns idle without retry error", func(t *testing.T) {
		d := &cursorMissDB{scopeExists: false}
		res, err := NewLinkWriter(d).LinkNext(context.Background(), "cs-missing-scope")
		if err != nil {
			t.Fatalf("LinkNext(missing scope) err = %v, want nil", err)
		}
		if !res.Idle || res.ScopeID != "cs-missing-scope" || res.Deferred {
			t.Fatalf("LinkNext(missing scope) = %+v, want Idle=true ScopeID=cs-missing-scope Deferred=false", res)
		}
		if !d.committed || d.rolledBack {
			t.Fatalf("tx committed=%v rolledBack=%v, want committed=true rolledBack=false", d.committed, d.rolledBack)
		}
	})

	t.Run("existing scope with locked cursor still returns cursor_locked retry", func(t *testing.T) {
		d := &cursorMissDB{scopeExists: true}
		_, err := NewLinkWriter(d).LinkNext(context.Background(), "cs-held-scope")
		if reason, ok := RetryReasonOf(err); !ok || reason != RetryCursorLocked {
			t.Fatalf("LinkNext(held scope) err = %v, want RetryCursorLocked", err)
		}
		if d.committed || !d.rolledBack {
			t.Fatalf("tx committed=%v rolledBack=%v, want committed=false rolledBack=true", d.committed, d.rolledBack)
		}
	})

	t.Run("scope existence query error propagates uncounted", func(t *testing.T) {
		boom := errors.New("db unavailable")
		d := &cursorMissDB{scopeErr: boom}
		_, err := NewLinkWriter(d).LinkNext(context.Background(), "cs-err-scope")
		if !errors.Is(err, boom) {
			t.Fatalf("LinkNext(err) = %v, want wrapped %v", err, boom)
		}
		if _, ok := RetryReasonOf(err); ok {
			t.Fatalf("LinkNext(err) returned RetryError %v, want uncounted error", err)
		}
		var failure *FailureError
		if errors.As(err, &failure) {
			t.Fatalf("LinkNext(err) returned counting FailureError %v, want uncounted error", err)
		}
		if d.committed || !d.rolledBack {
			t.Fatalf("tx committed=%v rolledBack=%v, want committed=false rolledBack=true", d.committed, d.rolledBack)
		}
	})
}
