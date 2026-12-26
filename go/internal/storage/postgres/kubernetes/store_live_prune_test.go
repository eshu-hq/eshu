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
// by that fence: lower-token rows go, a higher-token row survives.
func TestKubernetesObjectsStoreLiveEmptyCompleteUsesCommitFence(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("low", 5, t1), liveObject("high", 8, t1)))

	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "gen-2", t2)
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

// A newer generation with a higher fencing token prunes lower-token rows even
// when its observed_at is earlier than theirs, and a late retry of the older
// generation (with no active generation to supersede it) never prunes the
// higher-token rows.
func TestKubernetesObjectsStoreLivePruneFollowsFencingOrder(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	earlier := t1.Add(-time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "", t1)
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "", earlier)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 5, t1), liveObject("b", 5, t1), liveObject("c", 5, t1)))

	// gen-2: token 6, observed earlier than gen-1's rows, saw only a.
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 6, earlier)))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusApplied || got.Pruned != 2 {
		t.Fatalf("higher-token complete write = %+v, want 2 pruned", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"a"}) {
		t.Fatalf("rows after gen-2 = %v, want [a]", keys)
	}

	// Equal observed_at, higher token also prunes.
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", false, liveObject("e", 6, earlier)))
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 7, earlier)))
	if got.Pruned != 1 {
		t.Fatalf("equal-observed higher-token write = %+v, want e pruned", got)
	}

	// Late gen-1 retry: token 5, its watermark is after a's observed_at, so
	// only the token bound protects a.
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("d", 5, t1)))
	if got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusApplied {
		t.Fatalf("late retry = %+v, want an applied (not superseded) prune", got)
	}
	if got.Pruned != 0 {
		t.Fatalf("late lower-token retry pruned %d rows", got.Pruned)
	}
	rows := readRows(ctx, t, db, liveCluster)
	if keys := slices.Sorted(maps.Keys(rows)); !slices.Equal(keys, []string{"a", "d"}) || rows["a"].FencingToken != 7 {
		t.Fatalf("rows after late retry = %+v, want a@7 and d", rows)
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
