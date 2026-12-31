// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func ownershipWrite() OwnershipGenerationWrite {
	return OwnershipGenerationWrite{
		ScopeID: "scope-1", GenerationID: "gen-2", ClusterID: "cluster-a", Complete: true,
		Rows: []OwnershipRow{
			{ClusterID: "cluster-a", ObjectID: "obj-b", OwningRepoID: "repo-b", OwnershipSource: OwnershipSourceGitOpsDeploysFrom, GitOpsApplicationUID: "app-1"},
			{ClusterID: "cluster-a", ObjectID: "obj-a", OwningRepoID: "repo-a", OwnershipSource: OwnershipSourceDeploysFrom, GitOpsApplicationUID: "obj-a"},
		},
	}
}

type failingBeginDB struct {
	err error
}

func (f failingBeginDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, f.err
}

func (f failingBeginDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, f.err
}

func (f failingBeginDB) QueryRowContext(context.Context, string, ...any) db.Row {
	return nil
}

func (f failingBeginDB) Begin(context.Context) (db.Transaction, error) {
	return nil, f.err
}

func TestReplaceClusterOwnershipRequiresTransaction(t *testing.T) {
	t.Parallel()
	var nilStore *Store
	if _, err := nilStore.ReplaceClusterOwnership(context.Background(), ownershipWrite()); err == nil {
		t.Fatal("want error for nil Store")
	}
	if _, err := (&Store{}).ReplaceClusterOwnership(context.Background(), ownershipWrite()); err == nil {
		t.Fatal("want error for nil DB")
	}
	if _, err := NewStore(&execOnlyDB{}).ReplaceClusterOwnership(context.Background(), ownershipWrite()); err == nil {
		t.Fatal("want error for a non-transactional database")
	}
	beginErr := errors.New("begin boom")
	if _, err := NewStore(failingBeginDB{err: beginErr}).ReplaceClusterOwnership(context.Background(), ownershipWrite()); !errors.Is(err, beginErr) {
		t.Fatalf("begin error = %v, want wrapped %v", err, beginErr)
	}
}

func TestReplaceClusterOwnershipValidates(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*OwnershipGenerationWrite){
		"blank scope":      func(w *OwnershipGenerationWrite) { w.ScopeID = " " },
		"blank generation": func(w *OwnershipGenerationWrite) { w.GenerationID = "" },
		"blank cluster":    func(w *OwnershipGenerationWrite) { w.ClusterID = "" },
		"blank object":     func(w *OwnershipGenerationWrite) { w.Rows[0].ObjectID = "" },
		"cluster mismatch": func(w *OwnershipGenerationWrite) { w.Rows[0].ClusterID = "other" },
		"blank repo":       func(w *OwnershipGenerationWrite) { w.Rows[0].OwningRepoID = " " },
		"bad source":       func(w *OwnershipGenerationWrite) { w.Rows[0].OwnershipSource = "nope" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := ownershipWrite()
			mutate(&w)
			fake := &fakeTxDB{}
			if _, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), w); err == nil {
				t.Fatal("want validation error")
			}
			if len(fake.execs) != 0 {
				t.Fatalf("executed %d statements on validation failure", len(fake.execs))
			}
		})
	}
}

func TestReplaceClusterOwnershipCompleteUpsertsSortedAndPrunesByDesiredSet(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{
		"INSERT INTO kubernetes_live_object_ownership_current": 2,
		"DELETE FROM kubernetes_live_object_ownership_current": 3,
	}}
	result, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), ownershipWrite())
	if err != nil {
		t.Fatalf("ReplaceClusterOwnership: %v", err)
	}
	if !fake.committed || result.Written != 2 || result.Pruned != 3 || result.Superseded {
		t.Fatalf("result=%+v committed=%v", result, fake.committed)
	}
	if len(fake.execs) != 6 {
		t.Fatalf("execs=%d want ownership-lock+upsert+delete+objects-lock+sync+clear:\n%s", len(fake.execs), strings.Join(fake.execs, "\n---\n"))
	}
	if !strings.Contains(fake.execs[0], "kubernetes_live_object_ownership_current|") || fake.execArgs[0][0] != "cluster-a" {
		t.Fatalf("lock = %q %v", fake.execs[0], fake.execArgs[0])
	}
	// Complete prune must be desired-set based so same-generation reopen loss retracts.
	del := fake.execs[2]
	if !strings.Contains(del, "NOT (object_id = ANY") || strings.Contains(del, "generation_id <>") {
		t.Fatalf("complete delete = %q, want NOT ANY desired without generation filter", del)
	}
	desired, ok := fake.execArgs[2][2].(array.StringArray)
	if !ok || len(desired) != 2 || desired[0] != "obj-a" || desired[1] != "obj-b" {
		t.Fatalf("desired ids = %#v, want sorted [obj-a obj-b]", fake.execArgs[2][2])
	}
	// Live objects lock must follow ownership lock (acyclic lock DAG).
	if !strings.Contains(fake.execs[3], "kubernetes_live_objects_current|") || fake.execArgs[3][0] != "cluster-a" {
		t.Fatalf("objects lock = %q %v", fake.execs[3], fake.execArgs[3])
	}
	if !strings.Contains(fake.execs[4], "UPDATE kubernetes_live_objects_current") || !strings.Contains(fake.execs[4], "IS DISTINCT FROM") {
		t.Fatalf("objects sync = %q, want UPDATE kubernetes_live_objects_current guarded by IS DISTINCT FROM", fake.execs[4])
	}
	if !strings.Contains(fake.execs[5], "UPDATE kubernetes_live_objects_current") || !strings.Contains(fake.execs[5], "owning_repo_id = ''") {
		t.Fatalf("objects clear = %q, want UPDATE clearing stale owning_repo_id", fake.execs[5])
	}
}

func TestReplaceClusterOwnershipNonCompletePrunesOnlyObserved(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{
		"INSERT INTO kubernetes_live_object_ownership_current": 1,
		"DELETE FROM kubernetes_live_object_ownership_current": 1,
	}}
	w := ownershipWrite()
	w.Complete = false
	w.Rows = w.Rows[:1]
	w.ObservedObjectIDs = []string{"obj-b", "obj-stale", "obj-b"}
	result, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), w)
	if err != nil {
		t.Fatalf("ReplaceClusterOwnership: %v", err)
	}
	if result.Written != 1 || result.Pruned != 1 {
		t.Fatalf("result=%+v", result)
	}
	del := fake.execs[2]
	if !strings.Contains(del, "object_id = ANY") || !strings.Contains(del, "NOT (object_id = ANY") {
		t.Fatalf("non-complete delete = %q", del)
	}
	args := fake.execArgs[2]
	observed, _ := args[2].(array.StringArray)
	desired, _ := args[3].(array.StringArray)
	if len(observed) != 2 || observed[0] != "obj-b" || observed[1] != "obj-stale" {
		t.Fatalf("observed=%v want deduped sorted", observed)
	}
	if len(desired) != 1 || desired[0] != "obj-b" {
		t.Fatalf("desired=%v", desired)
	}
	clearStmt := fake.execs[len(fake.execs)-1]
	if !strings.Contains(clearStmt, "UPDATE kubernetes_live_objects_current") ||
		!strings.Contains(clearStmt, "object_id = ANY") ||
		!strings.Contains(clearStmt, "NOT (object_id = ANY") {
		t.Fatalf("non-complete objects clear = %q", clearStmt)
	}
}

func TestReplaceClusterOwnershipSupersededWritesNothing(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{active: []sql.NullString{{String: "gen-3", Valid: true}}}
	result, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), ownershipWrite())
	if err != nil {
		t.Fatalf("ReplaceClusterOwnership: %v", err)
	}
	if !result.Superseded || result.Written != 0 || result.Pruned != 0 {
		t.Fatalf("result=%+v want superseded no-op", result)
	}
	// Only the lock exec; no upsert/delete, no commit.
	if len(fake.execs) != 1 || fake.committed {
		t.Fatalf("execs=%v committed=%v", fake.execs, fake.committed)
	}
}

func TestReplaceClusterOwnershipDedupesDeterministicallyAndEmptyCompletePrunesAll(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{"DELETE FROM kubernetes_live_object_ownership_current": 5}}
	w := OwnershipGenerationWrite{ScopeID: "s", GenerationID: "g", ClusterID: "c", Complete: true}
	result, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), w)
	if err != nil {
		t.Fatalf("empty complete: %v", err)
	}
	if result.Pruned != 5 || result.Written != 0 {
		t.Fatalf("result=%+v", result)
	}
	if len(fake.execs) != 4 {
		t.Fatalf("execs=%v want ownership-lock+delete+objects-lock+clear only", fake.execs)
	}
	// Dedup: same object twice -> one upsert row.
	fake2 := &fakeTxDB{affected: map[string]int64{"INSERT INTO kubernetes_live_object_ownership_current": 1}}
	w2 := ownershipWrite()
	w2.Rows = append(w2.Rows, w2.Rows[0])
	if _, err := NewStore(fake2).ReplaceClusterOwnership(context.Background(), w2); err != nil {
		t.Fatalf("dedup write: %v", err)
	}
	// Find upsert args: first array arg holds object ids.
	found := false
	for i, q := range fake2.execs {
		if strings.Contains(q, "INSERT INTO kubernetes_live_object_ownership_current") {
			for _, a := range fake2.execArgs[i] {
				if ids, ok := a.(array.StringArray); ok && len(ids) == 2 {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("deduped upsert should carry 2 unique object ids, execs=%v args=%v", fake2.execs, fake2.execArgs)
	}
}

func TestOwnershipSQLShape(t *testing.T) {
	t.Parallel()
	if !strings.Contains(upsertOwnershipSQL, "ON CONFLICT (cluster_id, object_id) DO UPDATE") {
		t.Fatal("upsert must conflict on (cluster_id, object_id)")
	}
	if !strings.Contains(lockOwnershipClusterSQL, "pg_advisory_xact_lock") {
		t.Fatal("ownership lock missing")
	}
}

func TestReplaceClusterOwnershipLockErrorRollsBackAndWraps(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{execErrOnSQL: "pg_advisory_xact_lock"}
	_, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), ownershipWrite())
	if err == nil {
		t.Fatal("want lock error")
	}
	if !fake.rolledBack || fake.committed {
		t.Fatalf("rolledBack=%v committed=%v, want rollback on lock error", fake.rolledBack, fake.committed)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("lock error %q does not wrap underlying cause", err)
	}
}

func TestReplaceClusterOwnershipSyncErrorRollsBackAndWraps(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{execErrOnSQL: "UPDATE kubernetes_live_objects_current"}
	_, err := NewStore(fake).ReplaceClusterOwnership(context.Background(), ownershipWrite())
	if err == nil {
		t.Fatal("want live objects ownership sync error")
	}
	if !fake.rolledBack || fake.committed {
		t.Fatalf("rolledBack=%v committed=%v, want rollback on sync error", fake.rolledBack, fake.committed)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("sync error %q does not wrap underlying cause", err)
	}
}
