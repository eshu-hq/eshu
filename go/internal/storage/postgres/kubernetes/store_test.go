// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult struct{ affected int64 }

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.affected, nil }

type fakeRows struct {
	values []any
	idx    int
	err    error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	switch ptr := dest[0].(type) {
	case *time.Time:
		*ptr = r.values[r.idx-1].(time.Time)
	case *sql.NullString:
		*ptr = r.values[r.idx-1].(sql.NullString)
	case *sql.NullInt64:
		*ptr = r.values[r.idx-1].(sql.NullInt64)
	default:
		return errors.New("unsupported scan destination")
	}
	return nil
}
func (r *fakeRows) Err() error   { return r.err }
func (r *fakeRows) Close() error { return nil }

// fakeTxDB records every statement executed inside the transaction it hands
// out, so tests assert lock order, prune gating, and argument shape.
type fakeTxDB struct {
	execs        []string
	execArgs     [][]any
	queries      []string
	affected     map[string]int64
	watermark    []time.Time
	active       []sql.NullString
	fence        []sql.NullInt64
	rowsErr      error
	committed    bool
	rolledBack   bool
	execErrOnSQL string
}

func (f *fakeTxDB) Begin(context.Context) (db.Transaction, error) { return f, nil }
func (f *fakeTxDB) Commit() error                                 { f.committed = true; return nil }
func (f *fakeTxDB) Rollback() error                               { f.rolledBack = true; return nil }

func (f *fakeTxDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	f.execArgs = append(f.execArgs, args)
	if f.execErrOnSQL != "" && strings.Contains(query, f.execErrOnSQL) {
		return nil, errors.New("boom")
	}
	for marker, n := range f.affected {
		if strings.Contains(query, marker) {
			return fakeResult{affected: n}, nil
		}
	}
	return fakeResult{}, nil
}

func (f *fakeTxDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	if strings.Contains(query, "active_generation_id") {
		values := make([]any, 0, len(f.active))
		for _, v := range f.active {
			values = append(values, v)
		}
		return &fakeRows{values: values, err: f.rowsErr}, nil
	}
	if strings.Contains(query, "generation_commit_fences") {
		// MAX() always returns one row; NULL when no fence exists.
		fence := sql.NullInt64{}
		if len(f.fence) > 0 {
			fence = f.fence[0]
		}
		return &fakeRows{values: []any{fence}}, nil
	}
	values := make([]any, 0, len(f.watermark))
	for _, v := range f.watermark {
		values = append(values, v)
	}
	return &fakeRows{values: values}, nil
}

// execOnlyDB satisfies db.ExecQueryer but not db.Beginner.
type execOnlyDB struct{ inner fakeTxDB }

func (e *execOnlyDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return e.inner.ExecContext(ctx, query, args...)
}

func (e *execOnlyDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return e.inner.QueryContext(ctx, query, args...)
}

func baseWrite() GenerationWrite {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	return GenerationWrite{
		ScopeID: "scope-1", GenerationID: "gen-2", ClusterID: "cluster-a",
		Objects: []Object{
			{ClusterID: "cluster-a", ObjectID: "obj-b", Kind: "Service", ObservedAt: now},
			{ClusterID: "cluster-a", ObjectID: "obj-a", Kind: "Deployment", ObservedAt: now},
		},
		FencingToken:    0,
		HasFencingToken: true,
		PruneWatermark:  now,
	}
}

func TestReplaceClusterGenerationRequiresTransaction(t *testing.T) {
	t.Parallel()
	store := NewStore(&execOnlyDB{})
	if _, err := store.ReplaceClusterGeneration(context.Background(), baseWrite()); err == nil {
		t.Fatal("want error for a non-transactional database")
	}
}

func TestReplaceClusterGenerationValidatesIdentity(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*GenerationWrite){
		"blank scope":      func(w *GenerationWrite) { w.ScopeID = " " },
		"blank generation": func(w *GenerationWrite) { w.GenerationID = "" },
		"blank cluster":    func(w *GenerationWrite) { w.ClusterID = "" },
		"blank object":     func(w *GenerationWrite) { w.Objects[0].ObjectID = "" },
		"cluster mismatch": func(w *GenerationWrite) { w.Objects[0].ClusterID = "cluster-b" },
		"zero observed_at": func(w *GenerationWrite) { w.Objects[0].ObservedAt = time.Time{} },
		"blank deletion":   func(w *GenerationWrite) { w.Deletions = []Deletion{{ObservedAt: time.Now()}} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			write := baseWrite()
			mutate(&write)
			fake := &fakeTxDB{}
			if _, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write); err == nil {
				t.Fatalf("want validation error")
			}
			if len(fake.execs) != 0 {
				t.Fatalf("validation failure executed %d statements, want 0", len(fake.execs))
			}
		})
	}
}

func TestReplaceClusterGenerationLocksClusterThenUpsertsWithoutPruneWhenPartial(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{"INSERT INTO kubernetes_live_objects_current": 1}}
	write := baseWrite()
	write.Complete = false
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if !fake.committed {
		t.Fatal("transaction was not committed")
	}
	if len(fake.execs) != 2 {
		t.Fatalf("executed %d statements, want lock + upsert:\n%s", len(fake.execs), strings.Join(fake.execs, "\n---\n"))
	}
	if !strings.Contains(fake.execs[0], "pg_advisory_xact_lock") || fake.execArgs[0][0] != "cluster-a" {
		t.Fatalf("first statement = %q args %v, want advisory lock on cluster_id", fake.execs[0], fake.execArgs[0])
	}
	if strings.Contains(strings.Join(fake.execs, "\n"), "DELETE") {
		t.Fatal("partial generation executed a DELETE; it must never prune")
	}
	if result.Upserted != 1 || result.StaleSkipped != 1 || result.PruneStatus != PruneStatusNotComplete {
		t.Fatalf("result = %+v, want upserted=1 stale_skipped=1 prune=not_complete", result)
	}
	ids, ok := fake.execArgs[1][0].(array.StringArray)
	if !ok || len(ids) != 2 || ids[0] != "obj-a" || ids[1] != "obj-b" {
		t.Fatalf("upsert object ids = %#v, want sorted [obj-a obj-b]", fake.execArgs[1][0])
	}
}

func TestReplaceClusterGenerationPrunesOnlyWhenComplete(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{pruneMarker: 3}}
	write := baseWrite()
	write.Complete = true
	write.FencingToken = 7
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	prune := fake.execs[len(fake.execs)-1]
	if !strings.Contains(prune, "DELETE FROM kubernetes_live_objects_current") {
		t.Fatalf("last statement = %q, want prune", prune)
	}
	args := fake.execArgs[len(fake.execArgs)-1]
	if args[0] != "scope-1" || args[1] != "cluster-a" || args[3] != "gen-2" || args[4] != int64(7) {
		t.Fatalf("prune args = %v, want scope-1 cluster-a ... gen-2 token 7", args)
	}
	if result.Pruned != 3 || result.PruneStatus != PruneStatusApplied {
		t.Fatalf("result = %+v, want pruned=3 applied", result)
	}
}

func TestReplaceClusterGenerationEmptyCompleteUsesGenerationWatermark(t *testing.T) {
	t.Parallel()
	write := baseWrite()
	write.Objects = nil
	write.Complete = true
	write.PruneWatermark = time.Time{}

	missing := &fakeTxDB{}
	result, err := NewStore(missing).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if result.PruneStatus != PruneStatusNoWatermark || strings.Contains(strings.Join(missing.execs, "\n"), "DELETE") {
		t.Fatalf("missing scope_generations row: result=%+v execs=%v, want no prune", result, missing.execs)
	}

	found := &fakeTxDB{watermark: []time.Time{time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)}}
	result, err = NewStore(found).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if result.PruneStatus != PruneStatusApplied {
		t.Fatalf("result = %+v, want prune applied from generation watermark", result)
	}
	args := found.execArgs[len(found.execArgs)-1]
	if got, _ := args[5].(time.Time); !got.Equal(found.watermark[0]) {
		t.Fatalf("prune watermark = %v, want %v", args[5], found.watermark[0])
	}
}

func TestReplaceClusterGenerationDeletesTombstonesUnderFence(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{"USING UNNEST": 1}}
	write := baseWrite()
	write.Objects = nil
	write.Deletions = []Deletion{{ObjectID: "obj-gone", FencingToken: 2, ObservedAt: write.PruneWatermark}}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if result.Deleted != 1 {
		t.Fatalf("result = %+v, want deleted=1", result)
	}
}

func TestReplaceClusterGenerationDeduplicatesKeepingNewest(t *testing.T) {
	t.Parallel()
	older := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	newer := older.Add(time.Minute)
	ordered, err := normalizeObjects("cluster-a", "gen-1", []Object{
		{ClusterID: "cluster-a", ObjectID: "obj", Name: "old", ObservedAt: older},
		{ClusterID: "cluster-a", ObjectID: "obj", Name: "new", ObservedAt: newer},
		{ClusterID: "cluster-a", ObjectID: "obj", Name: "low-token", FencingToken: -1, ObservedAt: newer.Add(time.Hour)},
	})
	if err != nil {
		t.Fatalf("normalizeObjects: %v", err)
	}
	if len(ordered) != 1 || ordered[0].Name != "new" {
		t.Fatalf("normalized = %+v, want single newest row", ordered)
	}
}

func TestReplaceClusterGenerationRollsBackOnUpsertError(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{execErrOnSQL: "INSERT INTO"}
	_, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), baseWrite())
	if err == nil {
		t.Fatal("want upsert error")
	}
	if fake.committed || !fake.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want rollback", fake.committed, fake.rolledBack)
	}
}

func TestReplaceClusterGenerationSkipsSupersededGenerationUnderLock(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{active: []sql.NullString{{String: "gen-3", Valid: true}}}
	write := baseWrite()
	write.Complete = true
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if !result.Superseded || result.PruneStatus != PruneStatusSuperseded {
		t.Fatalf("result = %+v, want superseded", result)
	}
	if len(fake.execs) != 1 || !strings.Contains(fake.execs[0], "pg_advisory_xact_lock") {
		t.Fatalf("superseded write executed %v, want only the cluster lock", fake.execs)
	}
	if fake.committed {
		t.Fatal("superseded write committed; want rollback with no row change")
	}

	current := &fakeTxDB{active: []sql.NullString{{String: "gen-2", Valid: true}}}
	result, err = NewStore(current).ReplaceClusterGeneration(context.Background(), write)
	if err != nil || result.Superseded {
		t.Fatalf("active generation write: result=%+v err=%v, want applied", result, err)
	}
}

func TestUpsertObjectsSQLPreservesReducerOwnership(t *testing.T) {
	t.Parallel()
	if !strings.Contains(upsertObjectsSQL, "LEFT JOIN kubernetes_live_object_ownership_current") {
		t.Fatalf("upsertObjectsSQL must left-join kubernetes_live_object_ownership_current so new rows inherit reducer ownership")
	}
	if !strings.Contains(upsertObjectsSQL, "COALESCE(NULLIF(EXCLUDED.owning_repo_id, ''), kubernetes_live_objects_current.owning_repo_id)") {
		t.Fatalf("upsertObjectsSQL ON CONFLICT must preserve existing owning_repo_id when incoming owning_repo_id is empty")
	}
}
