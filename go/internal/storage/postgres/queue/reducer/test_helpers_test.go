// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// reducerRecordingDB records ExecContext calls for verification.
type reducerRecordingDB struct {
	execCount int
	execs     []reducerRecordedExec
}

type reducerRecordedExec struct {
	query string
	args  []any
}

func (r *reducerRecordingDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execCount++
	r.execs = append(r.execs, reducerRecordedExec{
		query: query,
		args:  append([]any(nil), args...),
	})
	// Simulate a real "no conflicts" batch INSERT: every bound row is a fresh
	// admission, so RowsAffected equals the row count the args slice encodes
	// (len(args)/ColumnsPerReducerEnqueue), not a fixed constant. Every caller
	// of this fake only issues the reducer batch-enqueue INSERT (never a
	// differently-shaped Fail/Ack/Heartbeat exec), so this division is exact.
	return rowsAffectedResult{rowsAffected: int64(len(args) / ColumnsPerReducerEnqueue)}, nil
}

func (r *reducerRecordingDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

type rowsAffectedResult struct {
	rowsAffected int64
}

func (r rowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

type bootstrapExecOnlyRecorder struct {
	queries []string
}

func (r *bootstrapExecOnlyRecorder) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	r.queries = append(r.queries, query)
	return rowsAffectedResult{rowsAffected: 1}, nil
}

type bootstrapSchemaQueryRecorder struct {
	bootstrapExecOnlyRecorder
	schema   string
	queryErr error
}

func (r *bootstrapSchemaQueryRecorder) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if r.queryErr != nil {
		return nil, r.queryErr
	}
	return &queueFakeRows{rows: [][]any{{r.schema}}}, nil
}

func TestApplyQueueTestBootstrapSkipsPublicOnlyOnIsolatedSchema(t *testing.T) {
	t.Parallel()
	defs := migrations.BootstrapDefinitions()
	var totalCount, nonPublicOnlyCount int
	var publicOnlySQL string
	for _, def := range defs {
		totalCount++
		if def.PublicOnly {
			publicOnlySQL = def.SQL
			continue
		}
		nonPublicOnlyCount++
	}
	if publicOnlySQL == "" {
		t.Fatal("expected at least one PublicOnly bootstrap definition")
	}

	t.Run("isolated_non_public_schema_skips_public_only", func(t *testing.T) {
		t.Parallel()
		rec := &bootstrapSchemaQueryRecorder{schema: "eshu_ack_cache_full_123"}
		if err := applyQueueTestBootstrap(context.Background(), rec); err != nil {
			t.Fatalf("applyQueueTestBootstrap error: %v", err)
		}
		if len(rec.queries) != nonPublicOnlyCount {
			t.Fatalf("applied %d definitions, want %d (skipping PublicOnly)", len(rec.queries), nonPublicOnlyCount)
		}
		for _, q := range rec.queries {
			if q == publicOnlySQL {
				t.Fatal("PublicOnly definition was applied on isolated schema")
			}
		}
	})

	t.Run("public_schema_applies_all_definitions", func(t *testing.T) {
		t.Parallel()
		rec := &bootstrapSchemaQueryRecorder{schema: "public"}
		if err := applyQueueTestBootstrap(context.Background(), rec); err != nil {
			t.Fatalf("applyQueueTestBootstrap error: %v", err)
		}
		if len(rec.queries) != totalCount {
			t.Fatalf("applied %d definitions, want %d", len(rec.queries), totalCount)
		}
	})

	t.Run("query_error_fails_closed_and_applies_all", func(t *testing.T) {
		t.Parallel()
		rec := &bootstrapSchemaQueryRecorder{queryErr: errors.New("probe failed")}
		if err := applyQueueTestBootstrap(context.Background(), rec); err != nil {
			t.Fatalf("applyQueueTestBootstrap error: %v", err)
		}
		if len(rec.queries) != totalCount {
			t.Fatalf("applied %d definitions, want %d", len(rec.queries), totalCount)
		}
	})

	t.Run("empty_schema_fails_closed_and_applies_all", func(t *testing.T) {
		t.Parallel()
		rec := &bootstrapSchemaQueryRecorder{schema: ""}
		if err := applyQueueTestBootstrap(context.Background(), rec); err != nil {
			t.Fatalf("applyQueueTestBootstrap error: %v", err)
		}
		if len(rec.queries) != totalCount {
			t.Fatalf("applied %d definitions, want %d", len(rec.queries), totalCount)
		}
	})

	t.Run("unqueryable_executor_fails_closed_and_applies_all", func(t *testing.T) {
		t.Parallel()
		rec := &bootstrapExecOnlyRecorder{}
		if err := applyQueueTestBootstrap(context.Background(), rec); err != nil {
			t.Fatalf("applyQueueTestBootstrap error: %v", err)
		}
		if len(rec.queries) != totalCount {
			t.Fatalf("applied %d definitions, want %d", len(rec.queries), totalCount)
		}
	})

	t.Run("nil_sqldb_schema_probe_returns_unknown", func(t *testing.T) {
		t.Parallel()
		if schema, ok := queueTestBootstrapCurrentSchema(context.Background(), pgshared.SQLDB{}); ok || schema != "" {
			t.Fatalf("queueTestBootstrapCurrentSchema(nil SQLDB) = (%q, %v), want (\"\", false)", schema, ok)
		}
	})
}
