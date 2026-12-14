// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fake

import (
	"context"
	"database/sql"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// Statement is one recorded ExecContext call.
type Statement struct {
	Query string
	Args  []any
}

// DB is a transactional db.ExecQueryer double for fenced read-model stores.
// It answers the scope active-generation read with ActiveGeneration (no row
// when empty), records every statement executed inside a transaction, and
// reports RowsAffected for each statement from Affected (keyed by a
// substring of the query; unmatched statements report the length of their
// first text[] argument, or 0). ExecErr, when set, fails every statement
// except the advisory lock.
type DB struct {
	ActiveGeneration string
	Affected         map[string]int64
	ExecErr          error

	mu         sync.Mutex
	Statements []Statement
	Commits    int
	Rollbacks  int
}

var _ db.Beginner = (*DB)(nil)

// QueryContext answers reads outside a transaction like transactional ones.
func (d *DB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return d.query(query)
}

// ExecContext executes outside a transaction are recorded like transactional
// ones.
func (d *DB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return d.exec(query, args)
}

// Begin opens a recording transaction.
func (d *DB) Begin(context.Context) (db.Transaction, error) {
	return &tx{d: d}, nil
}

func (d *DB) query(query string) (db.Rows, error) {
	if strings.Contains(query, "active_generation_id") && d.ActiveGeneration != "" {
		return &fake.Rows{Data: [][]any{{sql.NullString{String: d.ActiveGeneration, Valid: true}}}}, nil
	}
	return &fake.Rows{}, nil
}

func (d *DB) exec(query string, args []any) (sql.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Statements = append(d.Statements, Statement{Query: query, Args: args})
	if d.ExecErr != nil && !strings.Contains(query, "pg_advisory_xact_lock") {
		return nil, d.ExecErr
	}
	for fragment, n := range d.Affected {
		if strings.Contains(query, fragment) {
			return result(n), nil
		}
	}
	for _, arg := range args {
		if values, ok := arg.(array.StringArray); ok {
			return result(len(values)), nil
		}
	}
	return result(0), nil
}

// Executed returns the recorded statements whose query contains fragment.
func (d *DB) Executed(fragment string) []Statement {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Statement
	for _, s := range d.Statements {
		if strings.Contains(s.Query, fragment) {
			out = append(out, s)
		}
	}
	return out
}

type tx struct{ d *DB }

func (t *tx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return t.d.query(query)
}

func (t *tx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return t.d.exec(query, args)
}

func (t *tx) Commit() error {
	t.d.mu.Lock()
	defer t.d.mu.Unlock()
	t.d.Commits++
	return nil
}

func (t *tx) Rollback() error {
	t.d.mu.Lock()
	defer t.d.mu.Unlock()
	t.d.Rollbacks++
	return nil
}

type result int64

func (r result) LastInsertId() (int64, error) { return 0, nil }
func (r result) RowsAffected() (int64, error) { return int64(r), nil }
