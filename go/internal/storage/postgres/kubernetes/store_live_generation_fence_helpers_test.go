// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// Cross-generation fencing live proofs (#13556 Finding F1). Both helpers run
// only from already-enrolled Test*Live* functions so the scheduled
// postgres-scheduled-live CI executes them. Active generation stays unset
// throughout, so the SQL generation-aware fence — not the superseded-write
// skip — is what every assertion exercises.

func gfObject(cluster, id string, token int64, observed time.Time, name string) pgkubernetes.Object {
	o := liveObject(id, token, observed)
	o.ClusterID = cluster
	o.Name = name
	return o
}

func gfWrite(scope, gen, cluster string, complete bool, objects ...pgkubernetes.Object) pgkubernetes.GenerationWrite {
	var token int64
	for _, o := range objects {
		token = max(token, o.FencingToken)
	}
	return pgkubernetes.GenerationWrite{
		ScopeID: scope, GenerationID: gen, ClusterID: cluster,
		Objects: objects, Complete: complete,
		FencingToken: token, HasFencingToken: len(objects) > 0,
	}
}

// runKubernetesGenerationFenceLive proves, for kubernetes_live_objects_current:
// gen-2/token1/t2 overwrites and prunes gen-1/token2/t1, a late gen-1/token3/t1
// retry cannot overwrite or prune it, and gen-2/token2 at t2-1s wins same-gen.
func runKubernetesGenerationFenceLive(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	const scope, cluster = "scope-gf-a", "cluster-gf-a"
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)
	seedClusterScope(ctx, t, db, scope, "gf-gen-1", "", t1)
	seedClusterScope(ctx, t, db, scope, "gf-gen-2", "", t2)

	got := mustReplace(ctx, t, store, gfWrite(scope, "gf-gen-1", cluster, false,
		gfObject(cluster, "keep", 2, t1, "keep-gen1"), gfObject(cluster, "drop", 2, t1, "drop-gen1")))
	if got.Upserted != 2 {
		t.Fatalf("gf gen-1 seed = %+v, want 2 upserted", got)
	}

	// Newer generation on its first lease overwrites and prunes the older
	// retried generation's absent row despite the lower token. The guard row
	// is gen-2-only and absent from the late retry below, so a wrong prune
	// there would visibly delete it.
	got = mustReplace(ctx, t, store, gfWrite(scope, "gf-gen-2", cluster, true,
		gfObject(cluster, "keep", 1, t2, "keep-gen2"), gfObject(cluster, "guard", 1, t2, "guard-gen2")))
	if got.Superseded || got.Upserted != 2 || got.Pruned != 1 || got.PruneStatus != pgkubernetes.PruneStatusApplied {
		t.Fatalf("gf gen-2 complete = %+v, want upserted=2 pruned=1 applied", got)
	}
	rows := readRows(ctx, t, db, cluster)
	if keys := slices.Sorted(maps.Keys(rows)); !slices.Equal(keys, []string{"guard", "keep"}) ||
		rows["keep"].GenerationID != "gf-gen-2" || rows["keep"].FencingToken != 1 || rows["keep"].Name != "keep-gen2" {
		t.Fatalf("gf rows after gen-2 = %+v, want guard + keep@gf-gen-2/token1/keep-gen2", rows)
	}

	// Late retry of the older generation with a higher token, and no active
	// generation to supersede it, can neither overwrite nor prune gen-2.
	got = mustReplace(ctx, t, store, gfWrite(scope, "gf-gen-1", cluster, true,
		gfObject(cluster, "keep", 3, t1, "keep-stale")))
	if got.Superseded || got.Upserted != 0 || got.StaleSkipped != 1 || got.Pruned != 0 {
		t.Fatalf("gf late gen-1 retry = %+v, want stale-skipped=1 pruned=0 not superseded", got)
	}
	rows = readRows(ctx, t, db, cluster)
	if rows["keep"].GenerationID != "gf-gen-2" || rows["keep"].FencingToken != 1 || rows["keep"].Name != "keep-gen2" {
		t.Fatalf("gf late retry regressed keep: %+v", rows["keep"])
	}
	if _, ok := rows["guard"]; !ok {
		t.Fatalf("gf late retry pruned guard: %+v", rows)
	}

	// Same-generation skew: higher token wins even observed 1s earlier.
	got = mustReplace(ctx, t, store, gfWrite(scope, "gf-gen-2", cluster, false,
		gfObject(cluster, "keep", 2, t2.Add(-time.Second), "keep-skew")))
	if got.Upserted != 1 {
		t.Fatalf("gf same-gen skew = %+v, want 1 upserted", got)
	}
	if row := readRows(ctx, t, db, cluster)["keep"]; row.FencingToken != 2 || row.Name != "keep-skew" {
		t.Fatalf("gf skew row = %+v, want token2/keep-skew", row)
	}
}

// runKubernetesTombstoneGenerationFenceLive proves deleteTombstonesSQL live:
// a gen-2/token1/t2 tombstone deletes a gen-1/token2/t1 row, while a stale
// gen-1/token3/t1 tombstone cannot delete a gen-2/token1/t2 row.
func runKubernetesTombstoneGenerationFenceLive(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	const scope, cluster = "scope-gf-b", "cluster-gf-b"
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)
	seedClusterScope(ctx, t, db, scope, "gf-tomb-1", "", t1)
	seedClusterScope(ctx, t, db, scope, "gf-tomb-2", "", t2)
	mustReplace(ctx, t, store, gfWrite(scope, "gf-tomb-1", cluster, false,
		gfObject(cluster, "victim-old", 2, t1, "victim-old")))
	mustReplace(ctx, t, store, gfWrite(scope, "gf-tomb-2", cluster, false,
		gfObject(cluster, "victim-new", 1, t2, "victim-new")))

	write := gfWrite(scope, "gf-tomb-2", cluster, false)
	write.Deletions = []pgkubernetes.Deletion{{ObjectID: "victim-old", FencingToken: 1, ObservedAt: t2}}
	if got := mustReplace(ctx, t, store, write); got.Deleted != 1 {
		t.Fatalf("gf gen-2 tombstone = %+v, want 1 deleted", got)
	}
	write = gfWrite(scope, "gf-tomb-1", cluster, false)
	write.Deletions = []pgkubernetes.Deletion{{ObjectID: "victim-new", FencingToken: 3, ObservedAt: t1}}
	if got := mustReplace(ctx, t, store, write); got.Superseded || got.Deleted != 0 {
		t.Fatalf("gf stale gen-1 tombstone = %+v, want 0 deleted not superseded", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, cluster))); !slices.Equal(keys, []string{"victim-new"}) {
		t.Fatalf("gf rows after tombstones = %v, want [victim-new]", keys)
	}
}
