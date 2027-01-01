// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// An empty complete generation prunes rows a prior fenced generation wrote.
// Without a commit fence it prunes by its watermark alone; a token bound of
// 0 would keep every row written under token 5.
func TestKubernetesObjectsStoreLiveEmptyCompletePrunesFencedRows(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 5, t1), liveObject("b", 5, t1)))

	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "gen-2", t2)
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusApplied {
		t.Fatalf("empty complete write = %+v, want applied prune", got)
	}
	if got.Pruned != 2 || got.PruneFenceSource != pgkubernetes.PruneFenceSourceWatermarkOnly {
		t.Fatalf("empty complete write = %+v, want 2 pruned by watermark only", got)
	}
	if n := len(readRows(ctx, t, db, liveCluster)); n != 0 {
		t.Fatalf("empty complete generation left %d rows", n)
	}
}

// With a commit fence recorded for the empty generation, the prune is bounded
// by that fence under the generation-aware rule: an older generation's row
// observed before the watermark goes whatever its token, while a row of the
// pruning generation itself with a token above the fence survives.
func TestKubernetesObjectsStoreLiveEmptyCompleteUsesCommitFence(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("low", 5, t1)))

	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "gen-2", t2)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", false, liveObject("high", 8, t1)))
	mustExecK8sSQL(ctx, t, db, "seed commit fence", `
INSERT INTO generation_commit_fences (generation_id, work_item_id, scope_id, claim_id, fencing_token, commit_id, committed_at)
VALUES ('gen-2', 'work-1', 'scope-a', 'claim-1', 7, 'commit-1', $1)`, t2)

	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true))
	if got.PruneStatus != pgkubernetes.PruneStatusApplied || got.PruneFenceSource != pgkubernetes.PruneFenceSourceCommitFence || got.Pruned != 1 {
		t.Fatalf("fenced empty complete write = %+v, want 1 pruned via commit fence", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"high"}) {
		t.Fatalf("rows = %v, want [high]", keys)
	}
}

// A newer generation on its first lease prunes absent rows an older retried
// generation left behind even though its token is lower, because across
// generations the later observed_at wins; and a late retry of the older
// generation (with no active generation to supersede it) never prunes the
// newer generation's rows whatever token its retry carries.
func TestKubernetesObjectsStoreLivePruneFollowsFencingOrder(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	later := t1.Add(10 * time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "", t1)
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "", later)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 2, t1), liveObject("b", 2, t1), liveObject("c", 2, t1)))

	// gen-2: token 1 (first lease), observed later than gen-1's rows, saw
	// only a. Its upsert replaces a and its prune removes b and c.
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 1, later)))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusApplied || got.Pruned != 2 {
		t.Fatalf("newer-generation complete write = %+v, want 2 pruned", got)
	}
	rows := readRows(ctx, t, db, liveCluster)
	if keys := slices.Sorted(maps.Keys(rows)); !slices.Equal(keys, []string{"a"}) || rows["a"].FencingToken != 1 {
		t.Fatalf("rows after gen-2 = %+v, want [a] at token 1", rows)
	}

	// Within one generation, equal observed_at with a higher token prunes.
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", false, liveObject("e", 1, later)))
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 2, later)))
	if got.Pruned != 1 {
		t.Fatalf("equal-observed higher-token write = %+v, want e pruned", got)
	}

	// Late gen-1 retry: token 3, but observed at t1, before gen-2's rows,
	// so cross-generation observed_at order protects a.
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("d", 3, t1)))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusApplied {
		t.Fatalf("late retry = %+v, want an applied (not superseded) prune", got)
	}
	if got.Pruned != 0 {
		t.Fatalf("late older-generation retry pruned %d rows", got.Pruned)
	}
	rows = readRows(ctx, t, db, liveCluster)
	if keys := slices.Sorted(maps.Keys(rows)); !slices.Equal(keys, []string{"a", "d"}) || rows["a"].FencingToken != 2 {
		t.Fatalf("rows after late retry = %+v, want a@2 and d", rows)
	}
}

// A late empty retry with no fence and no recorded active generation has no
// token bound, so it must not prune: the newer higher-token generation's rows
// observed before the retry's watermark survive.
func TestKubernetesObjectsStoreLiveUnfencedEmptyRetryNeedsActiveGeneration(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	earlier := t1.Add(-time.Minute)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "", t1)
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "", earlier)

	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 6, earlier)))
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusNotActive || got.Pruned != 0 {
		t.Fatalf("unfenced empty retry = %+v, want not_active and no prune", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"a"}) {
		t.Fatalf("unfenced empty retry pruned the newer generation: %v", keys)
	}
}

func TestKubernetesObjectsStoreLivePartialPruneKindsRemovesOnlyNamedAbsentKinds(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)

	objWithKind := func(id, kind string, token int64, observed time.Time) pgkubernetes.Object {
		o := liveObject(id, token, observed)
		o.Kind = kind
		return o
	}

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "", t1)
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "", t2)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true,
		objWithKind("pod-live", "Pod", 1, t1),
		objWithKind("pod-stale", "Pod", 1, t1),
		objWithKind("dep-live", "Deployment", 1, t1),
		objWithKind("dep-stale", "Deployment", 1, t1),
		objWithKind("node-stale", "Node", 1, t1),
		objWithKind("es-stale", "ExternalSecret", 1, t1),
	))

	// Partial generation observes pod-live and dep-live, and requests pruning
	// only for Pod and Deployment. Node and ExternalSecret must survive untouched.
	partial := liveWrite("scope-a", "gen-2", false,
		objWithKind("pod-live", "Pod", 1, t2),
		objWithKind("dep-live", "Deployment", 1, t2),
	)
	partial.PruneKinds = []string{"Pod", "Deployment"}
	got := mustReplace(ctx, t, store, partial)
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusPartialApplied || got.Pruned != 2 {
		t.Fatalf("partial prune write = %+v, want status=%q pruned=2", got, pgkubernetes.PruneStatusPartialApplied)
	}
	wantKeys := []string{"dep-live", "es-stale", "node-stale", "pod-live"}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, wantKeys) {
		t.Fatalf("rows after partial prune = %v, want %v", keys, wantKeys)
	}

	// Late older-generation partial retry must not prune gen-2's live Pod.
	lateRetry := liveWrite("scope-a", "gen-1", false, objWithKind("dep-live-old", "Deployment", 5, t1))
	lateRetry.PruneKinds = []string{"Pod"}
	got = mustReplace(ctx, t, store, lateRetry)
	if got.Pruned != 0 {
		t.Fatalf("late older-generation partial retry pruned %d newer rows", got.Pruned)
	}
	if _, ok := readRows(ctx, t, db, liveCluster)["pod-live"]; !ok {
		t.Fatal("late older-generation partial retry deleted newer generation's pod-live")
	}
}
