// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return nil }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

type fakeReducerResult struct{}

func (fakeReducerResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeReducerResult) RowsAffected() (int64, error) { return 1, nil }

type fakeReducerDB struct{}

func (*fakeReducerDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return fakeReducerResult{}, nil
}

func (*fakeReducerDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return emptyRows{}, nil
}

type activationWiringDB struct {
	t *testing.T
}

func (d activationWiringDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	d.t.Fatal("wiring must not query")
	return nil, nil
}

func (d activationWiringDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	d.t.Fatal("wiring must not exec")
	return nil, nil
}

type activationWiringTxDB struct{ activationWiringDB }

func (d activationWiringTxDB) Begin(context.Context) (db.Transaction, error) {
	d.t.Fatal("wiring must not begin a transaction")
	return nil, nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func extractFuncBody(source, signature string) (string, bool) {
	start := strings.Index(source, signature)
	if start == -1 {
		return "", false
	}
	rest := source[start+len(signature):]
	end := strings.Index(rest, "\nfunc ")
	if end == -1 {
		return rest, true
	}
	return rest[:end], true
}
