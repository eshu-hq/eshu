// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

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
	execCalls   []string
	activeGen   sql.NullString
	commitFence sql.NullInt64
	watermark   time.Time
	upsertRows  int64
	deleteRows  int64
	pruneRows   int64
	committed   bool
	rolledBack  bool
	execErr     error
}

func (t *fakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	t.execCalls = append(t.execCalls, query)
	if t.execErr != nil {
		return nil, t.execErr
	}
	switch {
	case strings.Contains(query, "INSERT INTO observability_assets_current"):
		return fakeResult(t.upsertRows), nil
	case strings.Contains(query, "USING UNNEST"):
		return fakeResult(t.deleteRows), nil
	case strings.Contains(query, "DELETE FROM observability_assets_current"):
		return fakeResult(t.pruneRows), nil
	default:
		return fakeResult(0), nil
	}
}

func (t *fakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "FROM ingestion_scopes"):
		return &fakeRows{values: [][]any{{t.activeGen}}}, nil
	case strings.Contains(query, "FROM generation_commit_fences"):
		return &fakeRows{values: [][]any{{t.commitFence}}}, nil
	case strings.Contains(query, "FROM scope_generations"):
		if t.watermark.IsZero() {
			return &fakeRows{}, nil
		}
		return &fakeRows{values: [][]any{{t.watermark}}}, nil
	default:
		return &fakeRows{}, nil
	}
}

func (t *fakeTx) Commit() error   { t.committed = true; return nil }
func (t *fakeTx) Rollback() error { t.rolledBack = true; return nil }

type fakeBeginnerDB struct {
	tx *fakeTx
}

func (d *fakeBeginnerDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (d *fakeBeginnerDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

func (d *fakeBeginnerDB) Begin(context.Context) (db.Transaction, error) {
	return d.tx, nil
}

type nonTransactionalDB struct{}

func (nonTransactionalDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (nonTransactionalDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

func TestStoreValidationAndTransactionRequirement(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if _, err := NewStore(nonTransactionalDB{}).ReplaceScopeGeneration(ctx, GenerationWrite{
		ScopeID:      "obs:grafana:prod",
		GenerationID: "gen-1",
		Assets:       []Asset{{AssetID: "dash-1", AssetKind: "dashboard", ObservedAt: now}},
	}); !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("error = %v, want ErrTransactionRequired", err)
	}

	tx := &fakeTx{activeGen: sql.NullString{String: "gen-1", Valid: true}}
	store := NewStore(&fakeBeginnerDB{tx: tx})
	if _, err := store.ReplaceScopeGeneration(ctx, GenerationWrite{ScopeID: "", GenerationID: "gen-1"}); err == nil {
		t.Fatal("blank scope_id should fail")
	}
	if _, err := store.ReplaceScopeGeneration(ctx, GenerationWrite{
		ScopeID:      "obs:grafana:prod",
		GenerationID: "gen-1",
		Assets:       []Asset{{AssetID: "dash-1", AssetKind: "", ObservedAt: now}},
	}); err == nil {
		t.Fatal("blank asset_kind should fail")
	}
}

func TestStoreDeduplicatesBatchesPrunesAndSkipsSuperseded(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	t.Run("complete generation upserts deduplicated assets and prunes absent", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{
			activeGen:  sql.NullString{String: "gen-2", Valid: true},
			upsertRows: 2,
			deleteRows: 1,
			pruneRows:  3,
		}
		store := NewStore(&fakeBeginnerDB{tx: tx})
		res, err := store.ReplaceScopeGeneration(ctx, GenerationWrite{
			ScopeID:         "obs:grafana:prod",
			GenerationID:    "gen-2",
			Complete:        true,
			FencingToken:    10,
			HasFencingToken: true,
			PruneWatermark:  t2,
			Assets: []Asset{
				{AssetID: "dash-b", AssetKind: "dashboard", FencingToken: 9, ObservedAt: t1},
				{AssetID: "dash-b", AssetKind: "dashboard", FencingToken: 10, ObservedAt: t2},
				{AssetID: "dash-a", AssetKind: "dashboard", FencingToken: 10, ObservedAt: t2},
			},
			Deletions: []Deletion{{AssetID: "dash-old", FencingToken: 10, ObservedAt: t2}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if !tx.committed {
			t.Fatal("transaction was not committed")
		}
		if res.Upserted != 2 || res.Deleted != 1 || res.Pruned != 3 || res.PruneStatus != PruneStatusApplied || res.PruneFenceSource != PruneFenceSourceWrite {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.Contains(tx.execCalls[0], "hashtextextended") {
			t.Fatalf("first exec was not hashtextextended advisory lock: %s", tx.execCalls[0])
		}
	})

	t.Run("superseded generation skips writes and rolls back", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{activeGen: sql.NullString{String: "gen-newer", Valid: true}}
		store := NewStore(&fakeBeginnerDB{tx: tx})
		res, err := store.ReplaceScopeGeneration(ctx, GenerationWrite{
			ScopeID:      "obs:grafana:prod",
			GenerationID: "gen-old",
			Complete:     true,
			Assets:       []Asset{{AssetID: "dash-a", AssetKind: "dashboard", ObservedAt: t1}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if !res.Superseded || res.PruneStatus != PruneStatusSuperseded || res.StaleSkipped != 1 {
			t.Fatalf("unexpected superseded result: %+v", res)
		}
		if tx.committed || !tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want false/true", tx.committed, tx.rolledBack)
		}
	})
}
