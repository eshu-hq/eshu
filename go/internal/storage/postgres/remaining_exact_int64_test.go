// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// exactScannerExecQueryer serves one canned scanner page; writes are unused.
type exactScannerExecQueryer struct {
	rows *fake.Rows
}

func (q exactScannerExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

func (q exactScannerExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("exactScannerExecQueryer: writes unused")
}

// TestListRunningScannerImageFactsPreservesExactInt64 proves a running
// scanner image fact payload integer above 2^53 stays exact in the
// returned envelope payload map.
func TestListRunningScannerImageFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{
		"fact-1", "scope-1", "gen-1", "aws_resource", []byte(`{"exact_metric":9007199254740993}`),
	}}}
	store := FactStore{database: exactScannerExecQueryer{rows: rows}}
	out, err := store.ListRunningScannerImageFactsPage(context.Background(), "", 10)
	if err != nil {
		t.Fatalf("ListRunningScannerImageFactsPage() error = %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("ListRunningScannerImageFactsPage() = %d facts, want 1", len(out))
	}
	if got, ok := out[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("Payload[exact_metric] = %T(%v), want int64(%d)",
			out[0].Payload["exact_metric"], out[0].Payload["exact_metric"], wantMetric)
	}
}
