// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubResult struct {
	rowsAffected int64
	err          error
}

func (r stubResult) LastInsertId() (int64, error) { return 0, nil }
func (r stubResult) RowsAffected() (int64, error) { return r.rowsAffected, r.err }

type stubRows struct {
	values  [][]any
	idx     int
	scanErr error
	err     error
	closed  bool
}

func (r *stubRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.values[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("stubRows.Scan: got %d dests, have %d values", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		case *bool:
			*d = row[i].(bool)
		case *[]byte:
			if row[i] != nil {
				*d = row[i].([]byte)
			}
		case *time.Time:
			*d = row[i].(time.Time)
		case *sql.NullString:
			*d = row[i].(sql.NullString)
		case *sql.NullInt64:
			*d = row[i].(sql.NullInt64)
		case *sql.NullTime:
			*d = row[i].(sql.NullTime)
		case *sql.NullBool:
			*d = row[i].(sql.NullBool)
		case *sql.NullFloat64:
			*d = row[i].(sql.NullFloat64)
		default:
			return fmt.Errorf("stubRows.Scan: unsupported dest type %T at col %d", dest[i], i)
		}
	}
	return nil
}

func (r *stubRows) Err() error { return r.err }

func (r *stubRows) Close() error {
	r.closed = true
	return nil
}

type stubTx struct {
	execCalls             []string
	execArgs              [][]any
	queryCalls            []string
	queryArgs             [][]any
	activeGen             sql.NullString
	activeGenRows         db.Rows
	activeGenErr          error
	commitFence           sql.NullInt64
	commitFenceRows       db.Rows
	commitFenceErr        error
	watermark             sql.NullTime
	watermarkRows         db.Rows
	watermarkErr          error
	lockErr               error
	upsertErr             error
	upsertRows            int64
	upsertRowsAffectedErr error
	pruneErr              error
	pruneRows             int64
	pruneRowsAffectedErr  error
	commitErr             error
	committed             bool
	rolledBack            bool
	upsertCalls           int
}

func (t *stubTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	t.execCalls = append(t.execCalls, query)
	t.execArgs = append(t.execArgs, args)
	switch {
	case strings.Contains(query, "pg_advisory_xact_lock"):
		if t.lockErr != nil {
			return nil, t.lockErr
		}
		return stubResult{}, nil
	case strings.Contains(query, "INSERT INTO"):
		t.upsertCalls++
		if t.upsertErr != nil {
			return nil, t.upsertErr
		}
		return stubResult{rowsAffected: t.upsertRows, err: t.upsertRowsAffectedErr}, nil
	case strings.Contains(query, "DELETE FROM"):
		if t.pruneErr != nil {
			return nil, t.pruneErr
		}
		return stubResult{rowsAffected: t.pruneRows, err: t.pruneRowsAffectedErr}, nil
	default:
		return stubResult{}, nil
	}
}

func (t *stubTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	t.queryCalls = append(t.queryCalls, query)
	t.queryArgs = append(t.queryArgs, args)
	switch {
	case strings.Contains(query, "FROM ingestion_scopes"):
		if t.activeGenErr != nil {
			return nil, t.activeGenErr
		}
		if t.activeGenRows != nil {
			return t.activeGenRows, nil
		}
		if !t.activeGen.Valid {
			return &stubRows{}, nil
		}
		return &stubRows{values: [][]any{{t.activeGen}}}, nil
	case strings.Contains(query, "FROM generation_commit_fences"):
		if t.commitFenceErr != nil {
			return nil, t.commitFenceErr
		}
		if t.commitFenceRows != nil {
			return t.commitFenceRows, nil
		}
		return &stubRows{values: [][]any{{t.commitFence}}}, nil
	case strings.Contains(query, "FROM scope_generations"):
		if t.watermarkErr != nil {
			return nil, t.watermarkErr
		}
		if t.watermarkRows != nil {
			return t.watermarkRows, nil
		}
		if !t.watermark.Valid {
			return &stubRows{}, nil
		}
		return &stubRows{values: [][]any{{t.watermark}}}, nil
	default:
		return &stubRows{}, nil
	}
}

func (t *stubTx) Commit() error {
	if t.commitErr != nil {
		return t.commitErr
	}
	t.committed = true
	return nil
}

func (t *stubTx) Rollback() error {
	t.rolledBack = true
	return nil
}

type stubDB struct {
	tx             *stubTx
	beginErr       error
	queryRows      db.Rows
	queryErr       error
	queryRowsSeq   []db.Rows
	queryErrSeq    []error
	querySeqIdx    int
	queryCalls     []string
	queryArgs      [][]any
	querySummaries []string
}

func (d *stubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return stubResult{}, nil
}

func (d *stubDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	idx := d.querySeqIdx
	d.querySeqIdx++
	d.queryCalls = append(d.queryCalls, query)
	d.queryArgs = append(d.queryArgs, args)
	d.querySummaries = append(d.querySummaries, db.QuerySummaryFromContext(ctx))
	if idx < len(d.queryErrSeq) && d.queryErrSeq[idx] != nil {
		return nil, d.queryErrSeq[idx]
	}
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	if idx < len(d.queryRowsSeq) && d.queryRowsSeq[idx] != nil {
		return d.queryRowsSeq[idx], nil
	}
	if d.queryRows != nil {
		return d.queryRows, nil
	}
	return &stubRows{}, nil
}

func (d *stubDB) Begin(context.Context) (db.Transaction, error) {
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return d.tx, nil
}
