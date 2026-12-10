// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type fakeRows struct {
	values [][]any
	idx    int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.values[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			*d = row[i].(sql.NullString)
		case *sql.NullInt64:
			*d = row[i].(sql.NullInt64)
		case *time.Time:
			*d = row[i].(time.Time)
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type fakeTx struct {
	execCalls    []string
	activeGen    sql.NullString
	upsertRows   int64
	incidentRows int64
	pruneRows    int64
	committed    bool
	rolledBack   bool
}

func (t *fakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	t.execCalls = append(t.execCalls, query)
	switch {
	case strings.Contains(query, "INSERT INTO pagerduty_entities_current"):
		return fakeResult(t.upsertRows), nil
	case strings.Contains(query, "INSERT INTO incidents_current"):
		return fakeResult(t.incidentRows), nil
	case strings.Contains(query, "DELETE FROM"):
		return fakeResult(t.pruneRows), nil
	default:
		return fakeResult(0), nil
	}
}

func (t *fakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "FROM ingestion_scopes") {
		return &fakeRows{values: [][]any{{t.activeGen}}}, nil
	}
	return &fakeRows{}, nil
}

func (t *fakeTx) Commit() error   { t.committed = true; return nil }
func (t *fakeTx) Rollback() error { t.rolledBack = true; return nil }

type fakeBeginnerDB struct{ tx *fakeTx }

func (d *fakeBeginnerDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (d *fakeBeginnerDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

func (d *fakeBeginnerDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }

type nonTransactionalDB struct{}

func (nonTransactionalDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (nonTransactionalDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

func TestStoreValidationAndCompleteWrite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if _, err := NewStore(nonTransactionalDB{}).ReplaceScopeGeneration(ctx, GenerationWrite{
		ScopeID:      "pagerduty:prod",
		GenerationID: "gen-1",
	}); !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("error = %v, want ErrTransactionRequired", err)
	}

	tx := &fakeTx{
		activeGen:    sql.NullString{String: "gen-1", Valid: true},
		upsertRows:   2,
		incidentRows: 1,
		pruneRows:    1,
	}
	store := NewStore(&fakeBeginnerDB{tx: tx})
	res, err := store.ReplaceScopeGeneration(ctx, GenerationWrite{
		ScopeID: "pagerduty:prod", GenerationID: "gen-1", Complete: true,
		FencingToken: 5, HasFencingToken: true, PruneWatermark: now,
		Entities: []Entity{
			{EntityKind: "service", EntityID: "PSVC1", Name: "Checkout", FencingToken: 5, ObservedAt: now},
			{EntityKind: "service", EntityID: "PSVC1", Name: "Checkout Older", FencingToken: 4, ObservedAt: now},
			{EntityKind: "integration", EntityID: "PINT1", ServiceID: "PSVC1", FencingToken: 5, ObservedAt: now},
		},
		Incidents: []Incident{
			{Provider: "pagerduty", IncidentID: "PINC1", Title: "Checkout 5xx", Status: "triggered", Severity: "high", FencingToken: 5, ObservedAt: now},
		},
	})
	if err != nil {
		t.Fatalf("ReplaceScopeGeneration() error = %v", err)
	}
	if !tx.committed {
		t.Fatal("transaction not committed")
	}
	if res.EntitiesUpserted != 2 || res.IncidentsUpserted != 1 || res.EntitiesPruned != 1 || res.IncidentsPruned != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(tx.execCalls[0], "hashtextextended") {
		t.Fatalf("first exec was not hashtextextended advisory lock: %s", tx.execCalls[0])
	}
}
