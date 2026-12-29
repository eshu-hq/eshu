// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func mustOwnership(ctx context.Context, t *testing.T, store *pgkubernetes.Store, w pgkubernetes.OwnershipGenerationWrite) pgkubernetes.OwnershipWriteResult {
	t.Helper()
	result, err := store.ReplaceClusterOwnership(ctx, w)
	if err != nil {
		t.Fatalf("ReplaceClusterOwnership(%s): %v", w.GenerationID, err)
	}
	return result
}

func readOwnership(ctx context.Context, t *testing.T, db *sql.DB, cluster string) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT object_id, owning_repo_id || '/' || ownership_source FROM kubernetes_live_object_ownership_current WHERE cluster_id = $1`, cluster)
	if err != nil {
		t.Fatalf("read ownership: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatalf("scan ownership: %v", err)
		}
		out[id] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate ownership: %v", err)
	}
	return out
}

func ownershipWriteLive(gen string, complete bool, rows ...pgkubernetes.OwnershipRow) pgkubernetes.OwnershipGenerationWrite {
	return pgkubernetes.OwnershipGenerationWrite{
		ScopeID: "scope-a", GenerationID: gen, ClusterID: liveCluster, Complete: complete, Rows: rows,
	}
}

func orow(obj, repo, source string) pgkubernetes.OwnershipRow {
	return pgkubernetes.OwnershipRow{ClusterID: liveCluster, ObjectID: obj, OwningRepoID: repo, OwnershipSource: source, GitOpsApplicationUID: "app-1"}
}

// TestKubernetesOwnershipStoreLive proves migration 558 plus
// ReplaceClusterOwnership on live PostgreSQL: round-trip, idempotent
// replay, superseded no-op, same-generation complete loss, non-complete
// observed retract, and index-backed prune plans with no sequential scan.
func TestKubernetesOwnershipStoreLive(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	now := time.Now().UTC().Truncate(time.Microsecond)
	seedClusterScope(ctx, t, db, "scope-a", "gen-1", "gen-1", now)

	got := mustOwnership(ctx, t, store, ownershipWriteLive("gen-1", true,
		orow("a", "repo-a", pgkubernetes.OwnershipSourceDeploysFrom),
		orow("b", "repo-b", pgkubernetes.OwnershipSourceGitOpsDeploysFrom)))
	if got.Written != 2 || got.Pruned != 0 {
		t.Fatalf("first write = %+v, want written=2 pruned=0", got)
	}
	if rows := readOwnership(ctx, t, db, liveCluster); len(rows) != 2 || rows["a"] != "repo-a/deploys_from" {
		t.Fatalf("rows = %v", rows)
	}
	// Idempotent replay converges to the same rows.
	_ = mustOwnership(ctx, t, store, ownershipWriteLive("gen-1", true,
		orow("a", "repo-a", pgkubernetes.OwnershipSourceDeploysFrom),
		orow("b", "repo-b", pgkubernetes.OwnershipSourceGitOpsDeploysFrom)))
	if rows := readOwnership(ctx, t, db, liveCluster); len(rows) != 2 {
		t.Fatalf("after replay rows = %v, want 2", rows)
	}
	// Superseded generation changes nothing.
	seedClusterScope(ctx, t, db, "scope-a", "gen-2", "gen-2", now.Add(time.Minute))
	got = mustOwnership(ctx, t, store, ownershipWriteLive("gen-1", true,
		orow("z", "repo-z", pgkubernetes.OwnershipSourceDeploysFrom)))
	if !got.Superseded {
		t.Fatalf("stale write = %+v, want superseded", got)
	}
	if rows := readOwnership(ctx, t, db, liveCluster); len(rows) != 2 {
		t.Fatalf("after superseded rows = %v, want unchanged 2", rows)
	}
	// Same-generation complete write losing b retracts it (desired-set delete).
	got = mustOwnership(ctx, t, store, ownershipWriteLive("gen-2", true,
		orow("a", "repo-a", pgkubernetes.OwnershipSourceBindsLiveWorkload)))
	if got.Pruned != 1 {
		t.Fatalf("complete loss write = %+v, want pruned=1", got)
	}
	if rows := readOwnership(ctx, t, db, liveCluster); len(rows) != 1 || rows["a"] != "repo-a/binds_live_workload" {
		t.Fatalf("rows = %v, want only a as binds_live_workload", rows)
	}
	// Non-complete retract touches only observed objects.
	w := ownershipWriteLive("gen-2", false)
	w.ObservedObjectIDs = []string{"a"}
	got = mustOwnership(ctx, t, store, w)
	if got.Pruned != 1 {
		t.Fatalf("non-complete retract = %+v, want pruned=1", got)
	}
	if rows := readOwnership(ctx, t, db, liveCluster); len(rows) != 0 {
		t.Fatalf("rows = %v, want empty", rows)
	}

	// Index proof: seed filler so the planner has a reason to choose indexes,
	// then EXPLAIN both prune statements inside a rolled-back transaction.
	seedClusterScope(ctx, t, db, "scope-filler", "gen-f", "gen-f", now)
	mustExecK8sSQL(ctx, t, db, "seed ownership filler", `
INSERT INTO kubernetes_live_object_ownership_current (cluster_id, object_id, scope_id, generation_id, owning_repo_id, ownership_source)
SELECT 'cluster-filler', 'obj-' || g, 'scope-filler', 'gen-f', 'repo-' || (g % 50), 'deploys_from'
FROM generate_series(1, 5000) AS g`)
	mustExecK8sSQL(ctx, t, db, "seed live-cluster ownership", `
INSERT INTO kubernetes_live_object_ownership_current (cluster_id, object_id, scope_id, generation_id, owning_repo_id, ownership_source)
SELECT $1, 'live-' || g, 'scope-a', 'gen-2', 'repo-a', 'deploys_from'
FROM generate_series(1, 100) AS g`, liveCluster)
	mustExecK8sSQL(ctx, t, db, "analyze ownership", `ANALYZE kubernetes_live_object_ownership_current`)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for label, tc := range map[string]struct {
		query string
		args  []any
	}{
		"prune complete": {pgkubernetes.PruneOwnershipCompleteSQL, []any{"scope-a", liveCluster, array.StringArray{"live-1"}}},
		"prune observed": {pgkubernetes.PruneOwnershipObservedSQL, []any{"scope-a", liveCluster, array.StringArray{"live-1", "live-2"}, array.StringArray{"live-1"}}},
	} {
		plan := explainK8sJSON(ctx, t, tx, label, tc.query, tc.args...)
		assertUsesIndex(t, label, plan,
			"kubernetes_live_object_ownership_current_scope_idx",
			"kubernetes_live_object_ownership_current_pkey")
		walkPlan(plan, func(node map[string]any) {
			if node["Node Type"] == "Seq Scan" && node["Relation Name"] == "kubernetes_live_object_ownership_current" {
				raw, _ := json.Marshal(plan)
				t.Errorf("%s Seq Scans kubernetes_live_object_ownership_current: %s", label, raw)
			}
		})
	}
}
