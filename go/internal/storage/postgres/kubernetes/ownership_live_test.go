// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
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

	// Live-object propagation round-trip: ownership propagates into
	// kubernetes_live_objects_current, survives ReplaceClusterGeneration
	// (including when ownership was written before the live object existed),
	// and clears on complete loss and non-complete observed retract.
	seedClusterScope(ctx, t, db, "scope-sync", "gen-s1", "gen-s1", now)
	_ = mustReplace(ctx, t, store, liveWrite("scope-sync", "gen-s1", true,
		liveObject("obj-1", 1, now), liveObject("obj-2", 1, now)))
	_ = mustOwnership(ctx, t, store, pgkubernetes.OwnershipGenerationWrite{
		ScopeID: "scope-sync", GenerationID: "gen-s1", ClusterID: liveCluster, Complete: true,
		Rows: []pgkubernetes.OwnershipRow{
			orow("obj-1", "repo-1", pgkubernetes.OwnershipSourceBindsLiveWorkload),
			orow("obj-2", "repo-2", pgkubernetes.OwnershipSourceGitOpsDeploysFrom),
			orow("obj-3", "repo-3", pgkubernetes.OwnershipSourceBindsLiveWorkload), // inserted later by ReplaceClusterGeneration
		},
	})
	// Re-running ReplaceClusterGeneration with empty OwningRepoID preserves
	// obj-1/obj-2 ownership and inherits obj-3 ownership from the side table.
	_ = mustReplace(ctx, t, store, liveWrite("scope-sync", "gen-s1", true,
		liveObject("obj-1", 2, now.Add(time.Second)),
		liveObject("obj-2", 2, now.Add(time.Second)),
		liveObject("obj-3", 2, now.Add(time.Second))))
	readLiveOwners := func() map[string]string {
		t.Helper()
		qrows, qerr := db.QueryContext(ctx,
			`SELECT object_id, owning_repo_id FROM kubernetes_live_objects_current WHERE scope_id = 'scope-sync' AND cluster_id = $1`, liveCluster)
		if qerr != nil {
			t.Fatalf("read live owners: %v", qerr)
		}
		defer func() { _ = qrows.Close() }()
		out := map[string]string{}
		for qrows.Next() {
			var id, repo string
			if serr := qrows.Scan(&id, &repo); serr != nil {
				t.Fatalf("scan live owner: %v", serr)
			}
			out[id] = repo
		}
		return out
	}
	if gotOwners := readLiveOwners(); gotOwners["obj-1"] != "repo-1" || gotOwners["obj-2"] != "repo-2" || gotOwners["obj-3"] != "repo-3" {
		t.Fatalf("propagated live owners = %v, want repo-1/repo-2/repo-3", gotOwners)
	}
	// Complete ownership write dropping obj-2 clears obj-2.owning_repo_id.
	_ = mustOwnership(ctx, t, store, pgkubernetes.OwnershipGenerationWrite{
		ScopeID: "scope-sync", GenerationID: "gen-s1", ClusterID: liveCluster, Complete: true,
		Rows: []pgkubernetes.OwnershipRow{
			orow("obj-1", "repo-1", pgkubernetes.OwnershipSourceBindsLiveWorkload),
			orow("obj-3", "repo-3", pgkubernetes.OwnershipSourceBindsLiveWorkload),
		},
	})
	if gotOwners := readLiveOwners(); gotOwners["obj-1"] != "repo-1" || gotOwners["obj-2"] != "" || gotOwners["obj-3"] != "repo-3" {
		t.Fatalf("after complete loss live owners = %v, want obj-2 cleared", gotOwners)
	}
	// Non-complete observed retract clears only obj-1, leaving obj-3 intact.
	_ = mustOwnership(ctx, t, store, pgkubernetes.OwnershipGenerationWrite{
		ScopeID: "scope-sync", GenerationID: "gen-s1", ClusterID: liveCluster, Complete: false,
		ObservedObjectIDs: []string{"obj-1"},
	})
	if gotOwners := readLiveOwners(); gotOwners["obj-1"] != "" || gotOwners["obj-3"] != "repo-3" {
		t.Fatalf("after observed retract live owners = %v, want obj-1 cleared and obj-3 preserved", gotOwners)
	}

	// Seed populated live-object rows and ANALYZE before EXPLAIN so the
	// planner selects indexes from realistic table statistics rather than
	// empty/unanalyzed stats.
	mustExecK8sSQL(ctx, t, db, "seed live objects filler", `
INSERT INTO kubernetes_live_objects_current (cluster_id, object_id, scope_id, generation_id, owning_repo_id, observed_at)
SELECT 'cluster-filler', 'obj-' || g, 'scope-filler', 'gen-f', 'repo-' || (g % 50), $1
FROM generate_series(1, 5000) AS g`, now)
	mustExecK8sSQL(ctx, t, db, "seed live-cluster objects", `
INSERT INTO kubernetes_live_objects_current (cluster_id, object_id, scope_id, generation_id, owning_repo_id, observed_at)
SELECT $1, 'live-obj-' || g, 'scope-sync', 'gen-s1', 'repo-1', $2
FROM generate_series(1, 100) AS g`, liveCluster, now)
	mustExecK8sSQL(ctx, t, db, "analyze live objects", `ANALYZE kubernetes_live_objects_current`)

	func() {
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
		for label, tc := range map[string]struct {
			query   string
			args    []any
			indexes []string
		}{
			"sync live objects": {
				query:   pgkubernetes.SyncLiveObjectsOwnershipSQL,
				args:    []any{liveCluster, array.StringArray{"live-obj-1"}, array.StringArray{"repo-2"}},
				indexes: []string{"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx"},
			},
			"clear live objects complete": {
				query:   pgkubernetes.ClearLiveObjectsOwnershipCompleteSQL,
				args:    []any{"scope-sync", liveCluster, array.StringArray{"live-obj-1"}},
				indexes: []string{"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_scope_idx"},
			},
			"clear live objects observed": {
				query:   pgkubernetes.ClearLiveObjectsOwnershipObservedSQL,
				args:    []any{"scope-sync", liveCluster, array.StringArray{"live-obj-1", "live-obj-2"}, array.StringArray{"live-obj-1"}},
				indexes: []string{"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_scope_idx", "kubernetes_live_objects_current_object_idx"},
			},
		} {
			plan := explainK8sJSON(ctx, t, tx, label, tc.query, tc.args...)
			assertUsesIndex(t, label, plan, tc.indexes...)
			assertNoSeqScan(t, label, plan)
		}
	}()

	t.Run("concurrent_ownership_and_generation_writers", func(t *testing.T) {
		const (
			concurrentCluster = "cluster-live-concurrent"
			concurrentScope   = "scope-concurrent"
			concurrentGen     = "gen-c1"
			rounds            = 25
		)
		seedClusterScope(ctx, t, db, concurrentScope, concurrentGen, concurrentGen, now)

		makeObj := func(id string, token int64, observed time.Time) pgkubernetes.Object {
			o := liveObject(id, token, observed)
			o.ClusterID = concurrentCluster
			return o
		}
		makeOwn := func(id, repo, source string) pgkubernetes.OwnershipRow {
			return pgkubernetes.OwnershipRow{
				ClusterID:            concurrentCluster,
				ObjectID:             id,
				OwningRepoID:         repo,
				OwnershipSource:      source,
				GitOpsApplicationUID: "app-concurrent",
			}
		}

		var wg sync.WaitGroup
		errs := make(chan error, 4*rounds)

		// Two concurrent ReplaceClusterGeneration writers on concurrentCluster
		// with empty OwningRepoID (inheriting/preserving ownership under lockClusterSQL).
		for w := range 2 {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := range rounds {
					token := int64(i*2 + w + 1)
					obs := now.Add(time.Duration(i) * time.Millisecond)
					objects := make([]pgkubernetes.Object, 0, 15)
					for k := range 10 {
						objects = append(objects, makeObj(fmt.Sprintf("shared-%d", k), token, obs))
					}
					if i >= 5 {
						for k := range 5 {
							objects = append(objects, makeObj(fmt.Sprintf("late-%d", k), token, obs))
						}
					}
					write := pgkubernetes.GenerationWrite{
						ScopeID:         concurrentScope,
						GenerationID:    concurrentGen,
						ClusterID:       concurrentCluster,
						Objects:         objects,
						Complete:        false,
						FencingToken:    token,
						HasFencingToken: true,
					}
					if _, err := store.ReplaceClusterGeneration(ctx, write); err != nil {
						errs <- fmt.Errorf("gen writer %d round %d: %w", w, i, err)
						return
					}
				}
			}(w)
		}

		// Two concurrent ReplaceClusterOwnership writers on concurrentCluster
		// alternating complete writes (retracting dropped objects) and observed writes.
		for w := range 2 {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := range rounds {
					repo := fmt.Sprintf("repo-%d-%d", w, i%3)
					var write pgkubernetes.OwnershipGenerationWrite
					if (i+w)%2 == 0 {
						rows := make([]pgkubernetes.OwnershipRow, 0, 13)
						for k := range 8 {
							rows = append(rows, makeOwn(fmt.Sprintf("shared-%d", k), repo, pgkubernetes.OwnershipSourceBindsLiveWorkload))
						}
						for k := range 5 {
							rows = append(rows, makeOwn(fmt.Sprintf("late-%d", k), repo, pgkubernetes.OwnershipSourceGitOpsDeploysFrom))
						}
						write = pgkubernetes.OwnershipGenerationWrite{
							ScopeID:      concurrentScope,
							GenerationID: concurrentGen,
							ClusterID:    concurrentCluster,
							Complete:     true,
							Rows:         rows,
						}
					} else {
						write = pgkubernetes.OwnershipGenerationWrite{
							ScopeID:           concurrentScope,
							GenerationID:      concurrentGen,
							ClusterID:         concurrentCluster,
							Complete:          false,
							ObservedObjectIDs: []string{"shared-0", "shared-1", "shared-8"},
							Rows: []pgkubernetes.OwnershipRow{
								makeOwn("shared-0", repo, pgkubernetes.OwnershipSourceBindsLiveWorkload),
							},
						}
					}
					if _, err := store.ReplaceClusterOwnership(ctx, write); err != nil {
						errs <- fmt.Errorf("ownership writer %d round %d: %w", w, i, err)
						return
					}
				}
			}(w)
		}

		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent contention error: %v", err)
		}

		// Read final owning_repo_id from both tables and assert exact convergence.
		ownRows, err := db.QueryContext(ctx,
			`SELECT object_id, owning_repo_id FROM kubernetes_live_object_ownership_current WHERE cluster_id = $1`, concurrentCluster)
		if err != nil {
			t.Fatalf("read concurrent ownership: %v", err)
		}
		defer func() { _ = ownRows.Close() }()
		wantOwners := map[string]string{}
		for ownRows.Next() {
			var id, repo string
			if err := ownRows.Scan(&id, &repo); err != nil {
				t.Fatalf("scan concurrent ownership: %v", err)
			}
			wantOwners[id] = repo
		}
		if err := ownRows.Err(); err != nil {
			t.Fatalf("iterate concurrent ownership: %v", err)
		}

		liveRows, err := db.QueryContext(ctx,
			`SELECT object_id, owning_repo_id FROM kubernetes_live_objects_current WHERE cluster_id = $1`, concurrentCluster)
		if err != nil {
			t.Fatalf("read concurrent live objects: %v", err)
		}
		defer func() { _ = liveRows.Close() }()
		gotOwners := map[string]string{}
		for liveRows.Next() {
			var id, repo string
			if err := liveRows.Scan(&id, &repo); err != nil {
				t.Fatalf("scan concurrent live object: %v", err)
			}
			gotOwners[id] = repo
		}
		if err := liveRows.Err(); err != nil {
			t.Fatalf("iterate concurrent live objects: %v", err)
		}

		if len(gotOwners) != 15 {
			t.Fatalf("live object count = %d, want 15", len(gotOwners))
		}
		nonEmpty := 0
		for objID, gotRepo := range gotOwners {
			wantRepo := wantOwners[objID]
			if gotRepo != wantRepo {
				t.Errorf("object %q diverged: live owning_repo_id=%q, ownership table=%q", objID, gotRepo, wantRepo)
			}
			if gotRepo != "" {
				nonEmpty++
			}
		}
		if nonEmpty == 0 {
			t.Fatal("expected at least one converged non-empty owning_repo_id")
		}
	})
}
