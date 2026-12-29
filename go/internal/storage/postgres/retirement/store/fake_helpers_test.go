// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// fakeTx is a scripted db.Transaction: execs are recorded, query
// responses are served FIFO, and Commit/Rollback record their outcome.
type fakeTx struct {
	Execs          []pgfake.ExecCall
	Queries        []pgfake.QueryCall
	ExecErrors     map[int]error
	QueryResponses []pgfake.Rows
	CommitErr      error
	RollbackErr    error
	zeroRowExec    string
	Committed      bool
	RolledBack     bool
}

type fakeTxResult struct{ rows int64 }

func (r fakeTxResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeTxResult) RowsAffected() (int64, error) { return r.rows, nil }

func (f *fakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.Execs = append(f.Execs, pgfake.ExecCall{Query: query, Args: args})
	if err := f.ExecErrors[len(f.Execs)-1]; err != nil {
		return nil, err
	}
	if f.zeroRowExec != "" && query == f.zeroRowExec {
		return fakeTxResult{rows: 0}, nil
	}
	return pgfake.Result{}, nil
}

func (f *fakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.Queries = append(f.Queries, pgfake.QueryCall{Query: query, Args: args})
	if len(f.QueryResponses) == 0 {
		return nil, fmt.Errorf("unexpected QueryContext in tx: %.80q", query)
	}
	rows := f.QueryResponses[0]
	f.QueryResponses = f.QueryResponses[1:]
	if rows.FailWith != nil {
		return nil, rows.FailWith
	}
	return &rows, nil
}

func (f *fakeTx) Commit() error {
	f.Committed = true
	return f.CommitErr
}

func (f *fakeTx) Rollback() error {
	f.RolledBack = true
	return f.RollbackErr
}

// fakeTransactionalDB is a scripted outer handle: Begin hands out the
// staged transactions FIFO, and outer queries are served FIFO.
type fakeTransactionalDB struct {
	tx             *fakeTx
	txs            []*fakeTx
	beginCalls     int
	beginErr       error
	Queries        []pgfake.QueryCall
	QueryResponses []pgfake.Rows
}

func (f *fakeTransactionalDB) Begin(context.Context) (db.Transaction, error) {
	f.beginCalls++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	if len(f.txs) > 0 {
		tx := f.txs[0]
		f.txs = f.txs[1:]
		return tx, nil
	}
	if f.tx == nil {
		return nil, errors.New("fakeTransactionalDB: no tx staged")
	}
	return f.tx, nil
}

func (f *fakeTransactionalDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return pgfake.Result{}, nil
}

func (f *fakeTransactionalDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.Queries = append(f.Queries, pgfake.QueryCall{Query: query, Args: args})
	if len(f.QueryResponses) == 0 {
		return nil, fmt.Errorf("unexpected QueryContext on outer db: %.80q", query)
	}
	rows := f.QueryResponses[0]
	f.QueryResponses = f.QueryResponses[1:]
	if rows.FailWith != nil {
		return nil, rows.FailWith
	}
	return &rows, nil
}
