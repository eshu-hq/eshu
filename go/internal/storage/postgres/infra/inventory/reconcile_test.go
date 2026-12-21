// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// queryErrDB fails every query with err.
type queryErrDB struct{ err error }

func (q queryErrDB) QueryContext(context.Context, string, ...any) (db.Rows, error) { return nil, q.err }

func (q queryErrDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, q.err
}

// singleRowQueryDB records the last query/args and returns one fixed row.
type singleRowQueryDB struct {
	query string
	args  []any
	row   []any
}

func (s *singleRowQueryDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.query = query
	s.args = args
	return &singleRow{row: s.row}, nil
}

type singleRow struct {
	row  []any
	done bool
}

func (r *singleRow) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *singleRow) Scan(dest ...any) error {
	for i := range dest {
		switch target := dest[i].(type) {
		case *bool:
			*target = r.row[i].(bool)
		case *int64:
			*target = r.row[i].(int64)
		case *float64:
			*target = r.row[i].(float64)
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	return nil
}

func (r *singleRow) Err() error   { return nil }
func (r *singleRow) Close() error { return nil }

// TestReconcileDigestHashesExactlyTheDerivedValues pins the digest to the
// derive: the content side must hash each dimension with the same
// normalization the insert applies, and the table side must hash the columns
// that insert writes. A dimension added to one and not the other would make
// every repository look drifted, or hide real drift in that column.
func TestReconcileDigestHashesExactlyTheDerivedValues(t *testing.T) {
	for _, dim := range reconcileDimensions {
		expr := "COALESCE(btrim(ce.metadata->>'" + dim + "'), '')"
		if !strings.Contains(insertSelectColumns, expr) {
			t.Fatalf("derive insert does not normalize %q as %s", dim, expr)
		}
		if !strings.Contains(reconcileDigestSQL, expr) {
			t.Fatalf("content digest does not hash %q as %s", dim, expr)
		}
		if !strings.Contains(insertColumns, dim) {
			t.Fatalf("table has no %q column", dim)
		}
	}
	if got, want := strings.Count(insertSelectColumns, "COALESCE(btrim(ce.metadata->>"), len(reconcileDimensions); got != want {
		t.Fatalf("derive normalizes %d dimensions, digest covers %d", got, want)
	}
	for _, column := range []string{"ce.entity_id", "ce.relative_path", "ce.entity_type", "ce.entity_name"} {
		if !strings.Contains(reconcileDigestSQL, column) {
			t.Fatalf("content digest does not hash %s", column)
		}
	}
}

// TestReconcileCycleIsNotReadyWithoutTheReadModel covers a reducer that runs
// before migration 109: nothing reads the table yet, so the cycle reports not
// ready and touches nothing, instead of failing every cycle on undefined_table.
func TestReconcileCycleIsNotReadyWithoutTheReadModel(t *testing.T) {
	t.Parallel()

	missing := fmt.Errorf("query: %w", &pgconn.PgError{Code: "42P01", Message: "relation does not exist"})
	batch, err := ReconcileCycle(context.Background(), queryErrDB{err: missing}, ReconcileRequest{Budget: 10})
	if err != nil {
		t.Fatalf("ReconcileCycle(not installed) error = %v, want nil", err)
	}
	if batch.Ready || len(batch.Repos) != 0 {
		t.Fatalf("ReconcileCycle(not installed) = %+v, want not ready and empty", batch)
	}
}

// TestReadModelReadyTreatsMissingTableAsNotReadyAndOmitsMarker covers the
// deploy window before migration 109 (42P01 -> false, nil; other errors
// surfaced) and pins that readiness checks only infra_resource_entity_dirty_repos.
func TestReadModelReadyTreatsMissingTableAsNotReadyAndOmitsMarker(t *testing.T) {
	t.Parallel()

	if strings.Contains(readModelReadySQL, "infra_resource_entity_backfill_markers") {
		t.Fatalf("readModelReadySQL still references retired marker table: %s", readModelReadySQL)
	}
	missing := fmt.Errorf("query: %w", &pgconn.PgError{Code: "42P01", Message: `relation "infra_resource_entity_dirty_repos" does not exist`})
	ready, err := ReadModelReady(context.Background(), queryErrDB{err: missing})
	if err != nil || ready {
		t.Fatalf("ReadModelReady(missing table) = %v, %v; want false, nil", ready, err)
	}
	broken := &pgconn.PgError{Code: "08006", Message: "connection failure"}
	if _, err := ReadModelReady(context.Background(), queryErrDB{err: broken}); err == nil {
		t.Fatal("ReadModelReady(connection failure) error = nil, want it surfaced")
	}

	stub := &singleRowQueryDB{row: []any{true}}
	ready, err = ReadModelReady(context.Background(), stub)
	if err != nil || !ready {
		t.Fatalf("ReadModelReady(clean) = %v, %v; want true, nil", ready, err)
	}
	if len(stub.args) != 0 {
		t.Fatalf("ReadModelReady() passed %d args, want 0", len(stub.args))
	}
}

// TestReadFenceStateOmitsMarkerSubquery pins that ReadFenceState queries only
// infra_resource_entity_dirty_repos and reports ready immediately on a clean
// installed schema without needing a backfill marker row.
func TestReadFenceStateOmitsMarkerSubquery(t *testing.T) {
	t.Parallel()

	if strings.Contains(fenceStateSQL, "infra_resource_entity_backfill_markers") {
		t.Fatalf("fenceStateSQL still references retired marker table: %s", fenceStateSQL)
	}
	missing := fmt.Errorf("query: %w", &pgconn.PgError{Code: "42P01", Message: `relation "infra_resource_entity_dirty_repos" does not exist`})
	state, err := ReadFenceState(context.Background(), queryErrDB{err: missing}, time.Unix(100, 0).UTC())
	if err != nil || state.Installed || state.ReadModelState() != StateNotInstalled {
		t.Fatalf("ReadFenceState(missing) = %+v, %v; want not installed", state, err)
	}

	asOf := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	stub := &singleRowQueryDB{row: []any{int64(0), float64(0)}}
	state, err = ReadFenceState(context.Background(), stub, asOf)
	if err != nil {
		t.Fatalf("ReadFenceState(clean) error = %v", err)
	}
	if !state.Installed || !state.MarkerPresent || state.DirtyRepos != 0 || state.ReadModelState() != StateReady {
		t.Fatalf("ReadFenceState(clean) = %+v (%s), want installed ready", state, state.ReadModelState())
	}
	if len(stub.args) != 1 {
		t.Fatalf("ReadFenceState() passed %d args, want 1 (asOf)", len(stub.args))
	}
}
