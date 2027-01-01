// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(
	_ context.Context,
) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeReadOnlyRepeatableReadTransaction{parent: f}, nil
}

type fakeReadOnlyRepeatableReadTransaction struct {
	parent *fakeExecQueryer
}

func (tx *fakeReadOnlyRepeatableReadTransaction) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionQueryCalls++
	tx.parent.mu.Unlock()
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionExecCalls++
	tx.parent.mu.Unlock()
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Commit() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionCommitCalls++
	return tx.parent.transactionCommitErr
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Rollback() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionRollbackCalls++
	return tx.parent.transactionRollbackErr
}
