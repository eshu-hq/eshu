// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

const liveCluster = "cluster-live-a"

func liveObject(id string, token int64, observed time.Time) pgkubernetes.Object {
	replicas := int32(3)
	return pgkubernetes.Object{
		ClusterID:            liveCluster,
		ObjectID:             id,
		FencingToken:         token,
		ObservedAt:           observed,
		Namespace:            "payments",
		Kind:                 "Deployment",
		APIVersion:           "apps/v1",
		GroupVersionResource: "apps/v1/deployments",
		Name:                 "name-" + id,
		DesiredReplicas:      &replicas,
		Labels:               map[string]string{"app": "api"},
		ImageRefs:            []string{"registry.example/api:1"},
		MetadataSummary:      map[string]any{"ports": []int{8080}},
	}
}

func liveWrite(scope, gen string, complete bool, objects ...pgkubernetes.Object) pgkubernetes.GenerationWrite {
	// A generation that loaded facts carries their fence (the max envelope
	// token), as the projector sets it; an empty one leaves the store to
	// resolve it.
	var token int64
	for _, o := range objects {
		token = max(token, o.FencingToken)
	}
	return pgkubernetes.GenerationWrite{
		ScopeID: scope, GenerationID: gen, ClusterID: liveCluster,
		Objects: objects, Complete: complete,
		FencingToken: token, HasFencingToken: len(objects) > 0,
	}
}

func mustReplace(ctx context.Context, t *testing.T, store *pgkubernetes.Store, write pgkubernetes.GenerationWrite) pgkubernetes.WriteResult {
	t.Helper()
	result, err := store.ReplaceClusterGeneration(ctx, write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration(%s): %v", write.GenerationID, err)
	}
	return result
}

func TestKubernetesObjectsStoreLiveRoundTripAndFencing(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)

	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("a", 0, t1), liveObject("b", 0, t1)))
	if got.Upserted != 2 || got.StaleSkipped != 0 || got.PruneStatus != pgkubernetes.PruneStatusNotComplete {
		t.Fatalf("first write = %+v, want 2 upserted, not_complete", got)
	}
	rows := readRows(ctx, t, db, liveCluster)
	a := rows["a"]
	if a.Kind != "Deployment" || a.Name != "name-a" || !a.DesiredReplicas.Valid || a.DesiredReplicas.Int64 != 3 ||
		a.Labels != `{"app": "api"}` || a.ImageRefs != "registry.example/api:1" || a.Summary != `{"ports": [8080]}` {
		t.Fatalf("stored row a = %+v", a)
	}

	// An older observation with the same token never regresses the row.
	stale := liveObject("a", 0, t1.Add(-time.Minute))
	stale.Name = "stale"
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, stale))
	if got.Upserted != 0 || got.StaleSkipped != 1 {
		t.Fatalf("stale write = %+v, want 1 stale skipped", got)
	}
	if name := readRows(ctx, t, db, liveCluster)["a"].Name; name != "name-a" {
		t.Fatalf("stale write regressed row a name to %q", name)
	}

	// A lower fencing token with a newer timestamp is still stale.
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("b", 5, t1)))
	lower := liveObject("b", 4, t1.Add(time.Hour))
	lower.Name = "lower-token"
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, lower))
	if got.StaleSkipped != 1 || readRows(ctx, t, db, liveCluster)["b"].FencingToken != 5 {
		t.Fatalf("lower-token write = %+v, want stale skip keeping token 5", got)
	}

	// An identical replay converges to the same rows.
	before := readRows(ctx, t, db, liveCluster)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("a", 0, t1)))
	after := readRows(ctx, t, db, liveCluster)
	if fmt.Sprint(before["a"]) != fmt.Sprint(after["a"]) {
		t.Fatalf("replay changed row a: before=%+v after=%+v", before["a"], after["a"])
	}

	t.Run("generation_aware_fencing", func(t *testing.T) { runKubernetesGenerationFenceLive(ctx, t, db) })
}

func TestKubernetesObjectsStoreLivePartialNeverPrunesCompletePrunes(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2, t3 := t1.Add(10*time.Minute), t1.Add(20*time.Minute)

	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 0, t1), liveObject("b", 0, t1), liveObject("c", 0, t1)))

	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "gen-2", t2)
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", false, liveObject("a", 0, t2)))
	if got.Pruned != 0 || got.PruneStatus != pgkubernetes.PruneStatusNotComplete {
		t.Fatalf("partial write = %+v, want no prune", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"a", "b", "c"}) {
		t.Fatalf("partial generation pruned rows: %v", keys)
	}

	seedClusterScope(ctx, t, db, "scope-a", "gen-3", "gen-3", t3)
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-3", true, liveObject("a", 0, t3), liveObject("b", 0, t3)))
	if got.Pruned != 1 || got.PruneStatus != pgkubernetes.PruneStatusApplied {
		t.Fatalf("complete write = %+v, want 1 pruned", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"a", "b"}) {
		t.Fatalf("complete generation rows = %v, want [a b]", keys)
	}

	// A complete-but-empty generation prunes everything under the
	// scope_generations watermark.
	t4 := t3.Add(10 * time.Minute)
	seedClusterScope(ctx, t, db, "scope-a", "gen-4", "gen-4", t4)
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-4", true))
	if got.Pruned != 2 || len(readRows(ctx, t, db, liveCluster)) != 0 {
		t.Fatalf("empty complete write = %+v, want 2 pruned and no rows", got)
	}
}

func TestKubernetesObjectsStoreLiveLateRetryCannotUndoNewerGeneration(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	t2 := t1.Add(10 * time.Minute)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "", t1)
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "", t2)

	// gen-2 ran first and observed a and c.
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-2", true, liveObject("a", 0, t2), liveObject("c", 0, t2)))

	// With an active generation set, the late gen-1 retry is skipped whole.
	setActiveGeneration(ctx, t, db, "scope-a", "gen-2")
	got := mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 0, t1), liveObject("b", 0, t1)))
	if !got.Superseded || got.PruneStatus != pgkubernetes.PruneStatusSuperseded || got.Upserted != 0 {
		t.Fatalf("superseded retry = %+v, want superseded no-op", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"a", "c"}) {
		t.Fatalf("superseded retry changed rows: %v", keys)
	}

	// With no active generation recorded, the watermark still protects
	// gen-2's rows: c survives the prune and a is not regressed.
	setActiveGeneration(ctx, t, db, "scope-a", "")
	got = mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", true, liveObject("a", 0, t1)))
	if got.Pruned != 0 || got.StaleSkipped != 1 {
		t.Fatalf("late retry without active generation = %+v, want no prune and a stale-skipped", got)
	}
	rows := readRows(ctx, t, db, liveCluster)
	if _, ok := rows["c"]; !ok || !rows["a"].ObservedAt.Equal(t2) {
		t.Fatalf("late retry undid gen-2: rows=%+v", rows)
	}
}

func TestKubernetesObjectsStoreLiveTombstonesHonorFencing(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("a", 0, t1), liveObject("b", 0, t1)))

	write := liveWrite("scope-a", "gen-1", false)
	write.Deletions = []pgkubernetes.Deletion{
		{ObjectID: "a", ObservedAt: t1.Add(time.Minute)},
		{ObjectID: "b", ObservedAt: t1.Add(-time.Minute)}, // older than the stored row
	}
	got := mustReplace(ctx, t, store, write)
	if got.Deleted != 1 {
		t.Fatalf("tombstone write = %+v, want 1 deleted", got)
	}
	if keys := slices.Sorted(maps.Keys(readRows(ctx, t, db, liveCluster))); !slices.Equal(keys, []string{"b"}) {
		t.Fatalf("rows after tombstones = %v, want [b]", keys)
	}

	t.Run("generation_aware_fencing", func(t *testing.T) { runKubernetesTombstoneGenerationFenceLive(ctx, t, db) })
}

func TestKubernetesObjectsStoreLiveScopeDeleteCascades(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", t1)
	mustReplace(ctx, t, store, liveWrite("scope-a", "gen-1", false, liveObject("a", 0, t1)))
	mustExecK8sSQL(ctx, t, db, "delete generation", `DELETE FROM scope_generations WHERE scope_id = 'scope-a'`)
	mustExecK8sSQL(ctx, t, db, "delete scope", `DELETE FROM ingestion_scopes WHERE scope_id = 'scope-a'`)
	if n := len(readRows(ctx, t, db, liveCluster)); n != 0 {
		t.Fatalf("scope delete left %d rows", n)
	}
}

// TestKubernetesObjectsStoreLiveConcurrentSameClusterWriters runs two scopes'
// writers against one cluster at once. The cluster advisory lock serializes
// them: no deadlock or unique violation, and the shared object ends on the
// highest fencing token.
func TestKubernetesObjectsStoreLiveConcurrentSameClusterWriters(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond)
	seedClusterScope(ctx, t, db, "scope-a", "gen-a", "gen-a", t1)
	seedClusterScope(ctx, t, db, "scope-b", "gen-b", "gen-b", t1)

	const rounds = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*rounds)
	for w, scope := range []string{"scope-a", "scope-b"} {
		wg.Add(1)
		go func(w int, scope, gen string) {
			defer wg.Done()
			for i := range rounds {
				token := int64(i*2 + w)
				objects := []pgkubernetes.Object{liveObject("shared", token, t1), liveObject(fmt.Sprintf("own-%s-%d", scope, i), 0, t1)}
				if _, err := store.ReplaceClusterGeneration(ctx, liveWrite(scope, gen, false, objects...)); err != nil {
					errs <- err
					return
				}
			}
		}(w, scope, "gen-"+scope[len(scope)-1:])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent writer: %v", err)
	}
	rows := readRows(ctx, t, db, liveCluster)
	if len(rows) != 2*rounds+1 {
		t.Fatalf("rows = %d, want %d", len(rows), 2*rounds+1)
	}
	if token := rows["shared"].FencingToken; token != int64((rounds-1)*2+1) {
		t.Fatalf("shared fencing token = %d, want %d", token, (rounds-1)*2+1)
	}
}

// TestKubernetesObjectsStoreLiveIndexPlans seeds a scaled fixture and proves
// the browse, label, image, and prune shapes use their indexes.
func TestKubernetesObjectsStoreLiveIndexPlans(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	t1 := time.Now().UTC().Truncate(time.Microsecond)
	const clusters, perCluster = 4, 5000
	for c := range clusters {
		scope := fmt.Sprintf("scope-%d", c)
		cluster := fmt.Sprintf("cluster-%d", c)
		seedClusterScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, t1)
		objects := make([]pgkubernetes.Object, 0, perCluster)
		for i := range perCluster {
			o := liveObject(fmt.Sprintf("obj-%05d", i), 0, t1)
			o.ClusterID = cluster
			o.Namespace = fmt.Sprintf("ns-%02d", i%40)
			o.Labels = map[string]string{"app": fmt.Sprintf("app-%04d", i%1000)}
			o.ImageRefs = []string{fmt.Sprintf("registry.example/app-%04d:1", i%1000)}
			objects = append(objects, o)
		}
		write := pgkubernetes.GenerationWrite{ScopeID: scope, GenerationID: "gen-" + scope, ClusterID: cluster, Objects: objects}
		if _, err := store.ReplaceClusterGeneration(ctx, write); err != nil {
			t.Fatalf("seed %s: %v", cluster, err)
		}
	}
	mustExecK8sSQL(ctx, t, db, "analyze", `ANALYZE kubernetes_live_objects_current`)

	plan := explainK8sJSON(ctx, t, db, "browse", `
SELECT object_id FROM kubernetes_live_objects_current
WHERE cluster_id = $1 AND namespace = $2
ORDER BY kind, name, object_id LIMIT 50`, "cluster-1", "ns-07")
	assertNoSeqScan(t, "browse", plan)
	assertUsesIndex(t, "browse", plan, "kubernetes_live_objects_current_browse_idx")

	plan = explainK8sJSON(ctx, t, db, "labels", `
SELECT object_id FROM kubernetes_live_objects_current WHERE labels @> $1::jsonb`, `{"app":"app-0042"}`)
	assertNoSeqScan(t, "labels", plan)
	assertUsesIndex(t, "labels", plan, "kubernetes_live_objects_current_labels_gin_idx")

	plan = explainK8sJSON(ctx, t, db, "images", `
SELECT object_id FROM kubernetes_live_objects_current WHERE image_refs @> ARRAY[$1]::text[]`, "registry.example/app-0042:1")
	assertNoSeqScan(t, "images", plan)
	assertUsesIndex(t, "images", plan, "kubernetes_live_objects_current_image_refs_gin_idx")

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin prune explain: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	plan = explainK8sJSON(ctx, t, tx, "prune", pgkubernetes.PruneAbsentObjectsSQL,
		"scope-1", "cluster-1", "{obj-00001,obj-00002}", "gen-1", int64(0), t1.Add(time.Second))
	assertNoSeqScan(t, "prune", plan)
	assertUsesIndex(t, "prune", plan, "kubernetes_live_objects_current_scope_idx", "kubernetes_live_objects_current_pkey")
	plan = explainK8sJSON(ctx, t, tx, "prune_watermark_only", pgkubernetes.PruneAbsentObjectsByWatermarkSQL,
		"scope-1", "cluster-1", "{obj-00001,obj-00002}", t1.Add(time.Second))
	assertNoSeqScan(t, "prune_watermark_only", plan)
	assertUsesIndex(t, "prune_watermark_only", plan, "kubernetes_live_objects_current_scope_idx", "kubernetes_live_objects_current_pkey")
	plan = explainK8sJSON(ctx, t, tx, "prune_by_kinds", pgkubernetes.PruneAbsentObjectsByKindsSQL,
		"scope-1", "cluster-1", "{obj-00001,obj-00002}", "gen-1", int64(0), t1.Add(time.Second), "{Deployment,Pod}")
	assertNoSeqScan(t, "prune_by_kinds", plan)
	assertUsesIndex(t, "prune_by_kinds", plan, "kubernetes_live_objects_current_scope_idx", "kubernetes_live_objects_current_pkey")
	plan = explainK8sJSON(ctx, t, tx, "prune_by_kinds_watermark_only", pgkubernetes.PruneAbsentObjectsByKindsByWatermarkSQL,
		"scope-1", "cluster-1", "{obj-00001,obj-00002}", t1.Add(time.Second), "{Deployment,Pod}")
	assertNoSeqScan(t, "prune_by_kinds_watermark_only", plan)
	assertUsesIndex(t, "prune_by_kinds_watermark_only", plan, "kubernetes_live_objects_current_scope_idx", "kubernetes_live_objects_current_pkey")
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
