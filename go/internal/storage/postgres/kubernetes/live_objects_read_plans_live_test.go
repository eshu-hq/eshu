// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// openLiveResourcesProofDB opens a disposable clone of a bootstrapped
// template. It skips unless ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN and
// ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE=1 are set (the
// kubernetes_objects postgres-scheduled group).
func openLiveResourcesProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		if dsn, err = postgresproof.WithDatabase(dsn, "postgres"); err != nil {
			t.Fatalf("retarget proof DSN: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecLive(ctx context.Context, t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

// seedLiveResources writes clusters*perCluster rows through the production
// writer so the read proof plans against real write shapes.
func seedLiveResources(ctx context.Context, t *testing.T, db *sql.DB, clusters, perCluster int, observed time.Time) {
	t.Helper()
	store := pgkubernetes.NewStore(postgres.SQLDB{DB: db})
	for c := range clusters {
		scope, cluster := fmt.Sprintf("scope-%d", c), fmt.Sprintf("cluster-%d", c)
		mustExecLive(ctx, t, db, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cluster', 'kubernetes', $1, 'kubernetes_live', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scope, observed, "gen-"+scope)
		mustExecLive(ctx, t, db, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)`, "gen-"+scope, scope, observed)
		objects := make([]pgkubernetes.Object, 0, perCluster)
		for i := range perCluster {
			o := pgkubernetes.Object{
				ClusterID: cluster, ObjectID: fmt.Sprintf("obj-%05d", i), ObservedAt: observed.Add(time.Duration(i) * time.Millisecond),
				Namespace: fmt.Sprintf("ns-%02d", i%40), Kind: []string{"Deployment", "Service", "Pod", "ConfigMap"}[i%4],
				APIVersion: "apps/v1", Name: liveFixtureName(i),
				Labels:    map[string]string{"app": fmt.Sprintf("app-%04d", i%1000)},
				ImageRefs: []string{fmt.Sprintf("registry.example/app-%04d:1", i%1000)},
			}
			if i%10 == 0 {
				o.Environment = fmt.Sprintf("env-%d", i%7)
			}
			if i%50 == 0 {
				o.NodeName = fmt.Sprintf("node-%03d", i%300)
				o.NodeInstanceType = []string{"m5.large", "c6g.xlarge"}[i%2]
				o.ServiceAccount = fmt.Sprintf("sa-%03d", i%200)
			}
			objects = append(objects, o)
		}
		if _, err := store.ReplaceClusterGeneration(ctx, pgkubernetes.GenerationWrite{
			ScopeID: scope, GenerationID: "gen-" + scope, ClusterID: cluster, Objects: objects,
		}); err != nil {
			t.Fatalf("seed %s: %v", cluster, err)
		}
	}
	// VACUUM, not just ANALYZE: bulk seeding leaves GIN fastupdate pending
	// lists on labels/image_refs/name_trgm that can price the GIN index out
	// of the plan before autovacuum flushes them.
	mustExecLive(ctx, t, db, `VACUUM ANALYZE kubernetes_live_objects_current`)
}

// liveFixtureName spreads object names over many distinct trigrams, like
// real workload names, so the trigram index statistics are realistic. Names
// still repeat across clusters by index.
func liveFixtureName(i int) string {
	return fmt.Sprintf("w%012x", (uint64(i)+1)*0x9E3779B97F4A7C15>>16)
}

// explainLive plans query under plan_cache_mode through PREPARE + EXPLAIN
// EXECUTE on one connection.
func explainLive(ctx context.Context, t *testing.T, db *sql.DB, mode, label, query string, args []any) map[string]any {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("%s conn: %v", label, err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("%s set mode: %v", label, err)
	}
	if _, err := conn.ExecContext(ctx, "PREPARE k8s_live_probe AS "+query); err != nil {
		t.Fatalf("%s prepare: %v\n%s", label, err, query)
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "DEALLOCATE k8s_live_probe") }()
	literals := make([]string, len(args))
	for i, a := range args {
		literals[i] = sqlLiteral(t, a)
	}
	var raw json.RawMessage
	stmt := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE k8s_live_probe(" + strings.Join(literals, ", ") + ")"
	if err := conn.QueryRowContext(ctx, stmt).Scan(&raw); err != nil {
		t.Fatalf("%s explain: %v", label, err)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode plan: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	execMs, _ := docs[0]["Execution Time"].(float64)
	t.Logf("PG EXPLAIN [%s/%s]: exec_ms=%.3f root=%v indexes=%v", label, mode, execMs, plan["Node Type"], planIndexes(plan))
	return plan
}

// sqlLiteral renders one bound argument as a SQL literal for EXPLAIN
// EXECUTE, which cannot take protocol parameters. Strings are quoted with
// standard_conforming_strings semantics.
func sqlLiteral(t *testing.T, a any) string {
	t.Helper()
	if v, ok := a.(driver.Valuer); ok {
		val, err := v.Value()
		if err != nil {
			t.Fatalf("render literal: %v", err)
		}
		a = val
	}
	switch v := a.(type) {
	case nil:
		return "NULL"
	case int:
		return fmt.Sprint(v)
	case string:
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	case []byte:
		return "'" + strings.ReplaceAll(string(v), "'", "''") + "'"
	default:
		t.Fatalf("render literal: unsupported %T", a)
		return ""
	}
}

func walkLivePlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	children, _ := node["Plans"].([]any)
	for _, c := range children {
		if m, ok := c.(map[string]any); ok {
			walkLivePlan(m, visit)
		}
	}
}

func planIndexes(plan map[string]any) []string {
	var out []string
	walkLivePlan(plan, func(n map[string]any) {
		if idx, _ := n["Index Name"].(string); idx != "" {
			out = append(out, idx)
		}
	})
	return out
}

func assertLivePlan(t *testing.T, label string, plan map[string]any, want ...string) {
	t.Helper()
	walkLivePlan(plan, func(n map[string]any) {
		if n["Node Type"] == "Seq Scan" && n["Relation Name"] == "kubernetes_live_objects_current" {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans kubernetes_live_objects_current: %s", label, raw)
		}
	})
	seen := planIndexes(plan)
	for _, idx := range seen {
		if slices.Contains(want, idx) {
			return
		}
	}
	t.Errorf("%s used none of %v; seen=%v", label, want, seen)
}

// TestKubernetesResourcesLiveIndexPlans proves every list, summary, and
// lookup filter shape #12232 ships plans on an index, never a sequential scan,
// under the bound-value (custom) plans the store forces, on 8x2500 seeded rows.
func TestKubernetesResourcesLiveIndexPlans(t *testing.T) {
	ctx, db := openLiveResourcesProofDB(t)
	seedLiveResources(ctx, t, db, 8, 2500, time.Now().UTC().Truncate(time.Microsecond))
	grant := k8squery.ResourceGrant{AllowedScopeIDs: []string{"scope-3"}}
	const browse = "kubernetes_live_objects_current_browse_idx"
	lists := []struct {
		label string
		match k8squery.ResourceMatch
		grant k8squery.ResourceGrant
		want  []string
	}{
		{"browse_cluster", k8squery.ResourceMatch{ClusterID: "cluster-3", Namespace: "ns-07"}, grant, []string{browse}},
		{"label_gin", k8squery.ResourceMatch{LabelKey: "app", LabelValue: "app-0042", HasLabel: true}, grant, []string{"kubernetes_live_objects_current_labels_gin_idx"}},
		{"image_ref_gin", k8squery.ResourceMatch{ImageRef: "registry.example/app-0042:1"}, grant, []string{"kubernetes_live_objects_current_image_refs_gin_idx"}},
		{"environment", k8squery.ResourceMatch{Environment: "env-3"}, k8squery.ResourceGrant{AllScopes: true}, []string{"kubernetes_live_objects_current_environment_browse_idx"}},
		{"node_name", k8squery.ResourceMatch{NodeName: "node-100"}, grant, []string{"kubernetes_live_objects_current_node_name_idx"}},
		{"service_account", k8squery.ResourceMatch{ServiceAccount: "sa-100"}, grant, []string{"kubernetes_live_objects_current_service_account_idx"}},
		{"q_trgm", k8squery.ResourceMatch{Query: liveFixtureName(1234)[3:11]}, k8squery.ResourceGrant{AllScopes: true}, []string{"kubernetes_live_objects_current_name_trgm_idx"}},
		// A scoped caller's grant is the more selective index here.
		{"q_scoped", k8squery.ResourceMatch{Query: liveFixtureName(1234)[3:11]}, grant, []string{"kubernetes_live_objects_current_name_trgm_idx", "kubernetes_live_objects_current_scope_idx"}},
		{"repo_binding", k8squery.ResourceMatch{RepoID: "repo-1", RepoObjectKeys: []k8squery.ObjectKey{
			{ClusterID: "cluster-3", ObjectID: "obj-00010"}, {ClusterID: "cluster-4", ObjectID: "obj-00020"},
		}}, grant, []string{"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx"}},
	}
	// The store plans every read with its bound values
	// (liveObjectQueryExecMode), so the custom plan is the production plan.
	for _, mode := range []string{"force_custom_plan"} {
		for _, tc := range lists {
			query, args, err := k8squery.BuildListResourcesQuery(k8squery.ResourceFilter{Match: tc.match, Grant: tc.grant, Limit: 51})
			if err != nil {
				t.Fatalf("%s: %v", tc.label, err)
			}
			assertLivePlan(t, tc.label+"/"+mode, explainLive(ctx, t, db, mode, tc.label, query, args), tc.want...)
		}
		after := &k8squery.ResourceKeyset{ClusterID: "cluster-3", Namespace: "ns-07", Kind: "Deployment", Name: liveFixtureName(100), ObjectID: "x"}
		query, args, _ := k8squery.BuildListResourcesQuery(k8squery.ResourceFilter{Match: k8squery.ResourceMatch{ClusterID: "cluster-3"}, Grant: grant, After: after, Limit: 51})
		assertLivePlan(t, "keyset_page/"+mode, explainLive(ctx, t, db, mode, "keyset_page", query, args), browse)

		query, args, _ = k8squery.BuildLookupLiveObjectsQuery(k8squery.LiveObjectLookup{ObjectID: "obj-00010", Grant: grant, Limit: 2})
		assertLivePlan(t, "topology_anchor/"+mode, explainLive(ctx, t, db, mode, "topology_anchor", query, args),
			"kubernetes_live_objects_current_object_idx", "kubernetes_live_objects_current_pkey")

		// The cross-domain enrichments (LiveEnricher) read bound pairs with
		// LiveEnrichmentMaxObjects+1 rows.
		query, args, _ = k8squery.BuildLookupLiveObjectsQuery(k8squery.LiveObjectLookup{Keys: []k8squery.ObjectKey{
			{ClusterID: "cluster-3", ObjectID: "obj-00010"}, {ClusterID: "cluster-4", ObjectID: "obj-00020"},
		}, Grant: grant, Limit: k8squery.LiveEnrichmentMaxObjects + 1})
		assertLivePlan(t, "enrichment_keys/"+mode, explainLive(ctx, t, db, mode, "enrichment_keys", query, args),
			"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx")
		// A binding may carry RepoBindingMaxObjects pairs; the array form must
		// stay on the key indexes at that bound.
		maxKeys := make([]k8squery.ObjectKey, 0, k8squery.RepoBindingMaxObjects)
		for i := range k8squery.RepoBindingMaxObjects {
			maxKeys = append(maxKeys, k8squery.ObjectKey{ClusterID: fmt.Sprintf("cluster-%d", i%8), ObjectID: fmt.Sprintf("obj-%05d", i*4)})
		}
		query, args, _ = k8squery.BuildLookupLiveObjectsQuery(k8squery.LiveObjectLookup{Keys: maxKeys, Grant: grant, Limit: k8squery.LiveEnrichmentMaxObjects + 1})
		assertLivePlan(t, "enrichment_keys_max/"+mode, explainLive(ctx, t, db, mode, "enrichment_keys_max", query, args),
			"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx")
		// The repo-scoped list at the same bound: a scoped grant may enter on its
		// scope (as q_scoped does); an all-scopes caller must stay on the key
		// and owning-repo indexes, never the browse walk.
		query, args, _ = k8squery.BuildListResourcesQuery(k8squery.ResourceFilter{
			Match: k8squery.ResourceMatch{RepoID: "repo-1", RepoObjectKeys: maxKeys}, Grant: grant, Limit: 51,
		})
		assertLivePlan(t, "repo_binding_max/"+mode, explainLive(ctx, t, db, mode, "repo_binding_max", query, args),
			"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx",
			"kubernetes_live_objects_current_scope_idx")
		query, args, _ = k8squery.BuildListResourcesQuery(k8squery.ResourceFilter{
			Match: k8squery.ResourceMatch{RepoID: "repo-1", RepoObjectKeys: maxKeys}, Grant: k8squery.ResourceGrant{AllScopes: true}, Limit: 51,
		})
		assertLivePlan(t, "repo_binding_max_all/"+mode, explainLive(ctx, t, db, mode, "repo_binding_max_all", query, args),
			"kubernetes_live_objects_current_pkey", "kubernetes_live_objects_current_object_idx")

		for _, g := range []struct {
			by    k8squery.ResourceGroupBy
			match k8squery.ResourceMatch
			want  []string
		}{
			{k8squery.GroupByCluster, k8squery.ResourceMatch{ClusterID: "cluster-3"}, []string{browse, "kubernetes_live_objects_current_cluster_observed_idx", "kubernetes_live_objects_current_scope_idx"}},
			{k8squery.GroupByNamespace, k8squery.ResourceMatch{ClusterID: "cluster-3"}, []string{browse, "kubernetes_live_objects_current_cluster_observed_idx", "kubernetes_live_objects_current_scope_idx"}},
			{k8squery.GroupByKind, k8squery.ResourceMatch{ClusterID: "cluster-3", Namespace: "ns-07"}, []string{browse}},
			{k8squery.GroupByEnvironment, k8squery.ResourceMatch{Environment: "env-3"}, []string{"kubernetes_live_objects_current_environment_browse_idx"}},
			{k8squery.GroupByNodeInstanceType, k8squery.ResourceMatch{NodeName: "node-100"}, []string{"kubernetes_live_objects_current_node_name_idx"}},
		} {
			query, args, err := k8squery.BuildResourceSummaryQuery(k8squery.ResourceSummaryFilter{Match: g.match, Grant: grant, GroupBy: g.by, Limit: 51})
			if err != nil {
				t.Fatalf("summary %s: %v", g.by, err)
			}
			label := "summary_" + string(g.by)
			assertLivePlan(t, label+"/"+mode, explainLive(ctx, t, db, mode, label, query, args), g.want...)
		}
	}
}

// TestKubernetesResourcesLiveReadSemantics proves the store against real
// rows: grant isolation, keyset paging without gaps or repeats, the kept
// unbound summary bucket with MAX(observed_at), and exact repo-binding pairs.
func TestKubernetesResourcesLiveReadSemantics(t *testing.T) {
	ctx, db := openLiveResourcesProofDB(t)
	observed := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	seedLiveResources(ctx, t, db, 2, 100, observed)
	store := k8squery.NewPostgresLiveObjectStoreWithReadStore(postgres.SQLDB{DB: db})

	grant := k8squery.ResourceGrant{AllowedScopeIDs: []string{"scope-1"}}
	seen := map[string]bool{}
	var after *k8squery.ResourceKeyset
	for page := 0; ; page++ {
		rows, err := store.ListLiveObjects(ctx, k8squery.ResourceFilter{Grant: grant, After: after, Limit: 30})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		for _, r := range rows {
			if r.ClusterID != "cluster-1" || seen[r.ObjectID] {
				t.Fatalf("page %d row %s/%s leaked or repeated", page, r.ClusterID, r.ObjectID)
			}
			seen[r.ObjectID] = true
		}
		if len(rows) < 30 {
			break
		}
		last := rows[len(rows)-1]
		after = &k8squery.ResourceKeyset{ClusterID: last.ClusterID, Namespace: last.Namespace, Kind: last.Kind, Name: last.Name, ObjectID: last.ObjectID}
	}
	if len(seen) != 100 {
		t.Fatalf("paged %d rows, want 100", len(seen))
	}

	summary, err := store.SummarizeLiveObjects(ctx, k8squery.ResourceSummaryFilter{Grant: k8squery.ResourceGrant{AllScopes: true}, GroupBy: k8squery.GroupByEnvironment, Limit: 50})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.TotalObjects != 200 || len(summary.Buckets) == 0 || summary.Buckets[0].Value != "" || summary.Buckets[0].Count != 180 {
		t.Fatalf("environment summary = %+v", summary)
	}
	if want := observed.Add(99 * time.Millisecond); !summary.MaxObservedAt.Equal(want) {
		t.Fatalf("max observed = %v, want %v", summary.MaxObservedAt, want)
	}

	rows, err := store.ListLiveObjects(ctx, k8squery.ResourceFilter{Grant: k8squery.ResourceGrant{AllScopes: true}, Limit: 10, Match: k8squery.ResourceMatch{
		RepoID: "repo-1", RepoObjectKeys: []k8squery.ObjectKey{
			// The ANY arms alone would also admit (cluster-0, obj-00002) and
			// (cluster-1, obj-00001); the pair recheck must reject them.
			{ClusterID: "cluster-0", ObjectID: "obj-00001"}, {ClusterID: "cluster-1", ObjectID: "obj-00002"},
		},
	}})
	if err != nil || len(rows) != 2 {
		t.Fatalf("repo binding rows = %d err=%v", len(rows), err)
	}
	anchors, err := store.LookupLiveObjects(ctx, k8squery.LiveObjectLookup{ObjectID: "obj-00005", Grant: k8squery.ResourceGrant{AllScopes: true}, Limit: 2})
	if err != nil || len(anchors) != 2 {
		t.Fatalf("cross-cluster anchor lookup = %d rows err=%v, want 2 (ambiguous)", len(anchors), err)
	}
}
