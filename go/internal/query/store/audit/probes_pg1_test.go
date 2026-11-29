// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// pgProbes1 lists the first batch of probes for capabilities whose declared
// answering stores are Postgres only (#11212): the reducer-owned fact read
// models. Each family file owns its own list; this is the one registration
// point probes() calls.
func pgProbes1() []probe {
	var out []probe
	out = append(out, cicdProbes()...)
	out = append(out, cloudProbes()...)
	out = append(out, iacProbes()...)
	out = append(out, kubernetesObservabilityProbes()...)
	out = append(out, secretsProbes()...)
	out = append(out, sbomProbes()...)
	out = append(out, reachabilityProbes()...)
	out = append(out, collectorProbes()...)
	out = append(out, readTableProbes()...)
	out = append(out, pgProbes3()...)
	return out
}

// cannedRow answers one QueryRowContext scan from fixed values, so a store that
// reads a total first and then issues its bucket statements reaches them.
type cannedRow struct{ rows db.Rows }

func (r cannedRow) Scan(dest ...any) error {
	if !r.rows.Next() {
		return sql.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

// rowReadStore wraps a Recorder so QueryRowContext returns a canned row after
// recording the statement. The Recorder's own QueryRowContext returns no row,
// which stops a store at its first QueryRow; the statements behind it are never
// issued and so never audited. Query and snapshot reads still record through
// the embedded Recorder.
type rowReadStore struct {
	*audit.Recorder
	row func(sql string) []any
}

// QueryRowContext records the statement through the Recorder and answers it.
func (s rowReadStore) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	row := s.Recorder.QueryRowContext(ctx, query, args...)
	if s.row != nil {
		if values := s.row(query); values != nil {
			return cannedRow{rows: audit.StaticRows(values)}
		}
	}
	return row
}

var _ db.ReadStore = rowReadStore{}

// snapshotRowReadStore is a rowReadStore whose read-only snapshots answer
// QueryRowContext from the same canned row. A store that rechecks readiness
// inside a snapshot (the hardcoded-secret read) otherwise gets no row from the
// snapshot and falls back to its legacy path, so the ready branch is never
// audited.
type snapshotRowReadStore struct{ rowReadStore }

// BeginReadOnlySnapshot returns a snapshot whose single-row reads are answered
// by the store's canned row and recorded through its Recorder.
func (s snapshotRowReadStore) BeginReadOnlySnapshot(ctx context.Context) (db.ReadTransaction, error) {
	tx, err := s.Recorder.BeginReadOnlySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return rowSnapshot{ReadTransaction: tx, store: s.rowReadStore}, nil
}

type rowSnapshot struct {
	db.ReadTransaction
	store rowReadStore
}

func (t rowSnapshot) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return t.store.QueryRowContext(ctx, query, args...)
}

var _ db.ReadStore = snapshotRowReadStore{}
