// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920 PR1 disposable PostgreSQL 18 differential proof that the kubernetes_live_objects_current namespace leg returns byte-identical rows to the legacy fact_records kubernetes_live.namespace leg (grouped leg and runtime-filter CTE included) across #5434 label precedence, a newer unlabeled snapshot superseding a labeled one, tombstone deletion, multi-cluster same-namespace isolation, and partial scope grants, seeding read-model rows only through the real kubernetes/objects projector; reads ESHU_POSTGRES_DSN with its disposable opt-in
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// legacyK8sNamespaceLatestActiveSQL is the pre-#12920 production text of
// supplyChainKubernetesNamespaceLatestActiveSQL, kept verbatim as the
// differential oracle. It shares only the unchanged #5434 decoder helper.
func legacyK8sNamespaceLatestActiveSQL(extraWhere string) string {
	return `
    SELECT ns_ranked.cluster_id,
           ns_ranked.namespace,
           ns_ranked.ns_scope_id,
           ns_ranked.canonical_env
    FROM (
      SELECT BTRIM(ns_fact.payload->>'cluster_id') AS cluster_id,
             BTRIM(ns_fact.payload->>'namespace') AS namespace,
             ns_fact.scope_id AS ns_scope_id,
             ` + supplyChainKubernetesNamespaceCanonicalEnvSQL("ns_fact") + ` AS canonical_env,
             ROW_NUMBER() OVER (
               PARTITION BY BTRIM(ns_fact.payload->>'cluster_id'),
                            BTRIM(ns_fact.payload->>'namespace')
               ORDER BY ns_fact.observed_at DESC,
                        ns_fact.fact_id DESC
             ) AS ns_rank
      FROM ingestion_scopes AS ns_scope
      JOIN scope_generations AS ns_generation
        ON ns_generation.scope_id = ns_scope.scope_id
       AND ns_generation.generation_id = ns_scope.active_generation_id
      JOIN fact_records AS ns_fact
        ON ns_fact.scope_id = ns_scope.scope_id
       AND ns_fact.generation_id = ns_scope.active_generation_id
      WHERE ns_scope.scope_kind = 'cluster'
        AND ns_scope.active_generation_id IS NOT NULL
        AND ns_generation.status = 'active'
        AND ns_fact.fact_kind = '` + kubernetesNamespaceFactKindQuery + `'
        AND ns_fact.is_tombstone = FALSE
        AND jsonb_typeof(ns_fact.payload->'cluster_id') = 'string'
        AND BTRIM(ns_fact.payload->>'cluster_id') <> ''
        AND jsonb_typeof(ns_fact.payload->'namespace') = 'string'
        AND BTRIM(ns_fact.payload->>'namespace') <> ''` + extraWhere + `
    ) AS ns_ranked
    WHERE ns_ranked.ns_rank = 1`
}

type k8sNSDiffSeed struct {
	scopeID, clusterID, namespace string
	labels                        map[string]string
	tombstone                     bool
}

func k8sNSDiffObjectID(clusterID, namespace string) string {
	return "kubernetes_live:" + clusterID + ":/v1/namespaces:" + namespace
}

// seedK8sNSDiffGeneration inserts the generation's facts into fact_records
// (the legacy source) and projects the same envelopes through the real
// kubernetes/objects projector into kubernetes_live_objects_current (the
// new source), then seeds exact digest correlations for every namespace.
func seedK8sNSDiffGeneration(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	projector *objects.Projector,
	scopeID, generationID, clusterID string,
	observedAt time.Time,
	fencingToken int64,
	seeds []k8sNSDiffSeed,
) {
	t.Helper()
	version, ok := cloud.KubernetesLiveSchemaVersion(cloud.KubernetesNamespaceFactKind)
	if !ok {
		t.Fatal("no schema version for kubernetes_live.namespace")
	}
	envelopes := make([]facts.Envelope, 0, len(seeds))
	for i, seed := range seeds {
		objectID := k8sNSDiffObjectID(seed.clusterID, seed.namespace)
		labels := make(map[string]any, len(seed.labels))
		for k, v := range seed.labels {
			labels[k] = v
		}
		payload := map[string]any{
			"object_id": objectID, "cluster_id": seed.clusterID,
			"namespace": seed.namespace, "labels": labels,
		}
		factID := fmt.Sprintf("nsdiff:%s:%d:%s", generationID, i, seed.namespace)
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", factID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, '1.0.0', 'kubernetes_live', $5, 'observed', 'kubernetes_live', $1, $6, $6, $7, $8::jsonb, fact_domain_family($4))`,
			factID, scopeID, generationID, cloud.KubernetesNamespaceFactKind, fencingToken, observedAt, seed.tombstone, string(body)); err != nil {
			t.Fatalf("insert namespace fact %s: %v", factID, err)
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID: factID, FactKind: cloud.KubernetesNamespaceFactKind, SchemaVersion: version,
			ObservedAt: observedAt, FencingToken: fencingToken, IsTombstone: seed.tombstone, Payload: payload,
		})
		corrFactID := fmt.Sprintf("nsdiff-corr:%s:%d:%s", generationID, i, seed.namespace)
		corrBody, err := json.Marshal(map[string]any{
			"cluster_id": seed.clusterID, "namespace": seed.namespace,
			"source_digest": "sha256:nsdiff:" + seed.clusterID + ":" + seed.namespace,
			"outcome":       "exact", "join_mode": "digest", "identity_edge_key": "", "provenance_only": false,
		})
		if err != nil {
			t.Fatalf("marshal %s: %v", corrFactID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, '1.0.0', 'kubernetes_live', $5, 'inferred', 'kubernetes_live', $1, $6, $6, FALSE, $7::jsonb, fact_domain_family($4))`,
			corrFactID, scopeID, generationID, kubernetesCorrelationFactKindQuery, fencingToken, observedAt, string(corrBody)); err != nil {
			t.Fatalf("insert correlation fact %s: %v", corrFactID, err)
		}
	}
	result, err := projector.Project(ctx, objects.Request{
		ScopeID: scopeID, GenerationID: generationID, ClusterID: clusterID, Envelopes: envelopes,
	})
	if err != nil {
		t.Fatalf("project generation %s: %v", generationID, err)
	}
	if len(result.Quarantined) != 0 {
		t.Fatalf("project generation %s quarantined %+v", generationID, result.Quarantined)
	}
	if result.Superseded {
		t.Fatalf("project generation %s superseded, want applied", generationID)
	}
}

// activateK8sNSDiffGeneration makes generationID the scope's active
// generation, superseding any prior one, exactly as a collector commit
// would before the reducer domain runs for that generation.
func activateK8sNSDiffGeneration(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cluster', 'kubernetes_live', $1, 'kubernetes_live', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = $2, status = 'active'`, scopeID, generationID); err != nil {
		t.Fatalf("activate scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = NOW()
WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`, scopeID, generationID); err != nil {
		t.Fatalf("supersede prior generations %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)
ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`, generationID, scopeID); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
}

func k8sNSDiffRows(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			switch x := v.(type) {
			case nil:
				parts[i] = "<nil>"
			case []byte:
				parts[i] = string(x)
			default:
				parts[i] = fmt.Sprintf("%v", x)
			}
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	sort.Strings(out)
	return out
}

func assertK8sNSDiffEqual(t *testing.T, stage, label string, legacy, current []string) {
	t.Helper()
	if strings.Join(legacy, "\n") != strings.Join(current, "\n") {
		t.Errorf("%s %s differs\nlegacy (%d): %q\ncurrent (%d): %q", stage, label, len(legacy), legacy, len(current), current)
	}
}

// TestK8sNamespaceReadModelDifferentialLive seeds namespace facts into
// fact_records and projects the same envelopes through the real
// kubernetes/objects projector, then proves the legacy fact leg and the
// new read-model leg return identical rows at the fragment, grouped-leg,
// and runtime-filter CTE levels in two generations.
func TestK8sNamespaceReadModelDifferentialLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	projector := objects.NewProjector(pgkubernetes.NewStore(storagepostgres.SQLDB{DB: database}), nil)
	const (
		scopeA = "kubernetes_live:nsdiff-a"
		scopeB = "kubernetes_live:nsdiff-b"
	)
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)

	activateK8sNSDiffGeneration(t, ctx, database, scopeA, "gen:nsdiff:a1")
	seedK8sNSDiffGeneration(t, ctx, database, projector, scopeA, "gen:nsdiff:a1", "cluster-a", t1, 1, []k8sNSDiffSeed{
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "payments", labels: map[string]string{"environment": "qa", "app.kubernetes.io/environment": "production"}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "shared", labels: map[string]string{"app.kubernetes.io/environment": "production"}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "cleared", labels: map[string]string{"environment": "prod"}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "gone", labels: map[string]string{"environment": "prod"}},
	})
	activateK8sNSDiffGeneration(t, ctx, database, scopeB, "gen:nsdiff:b1")
	seedK8sNSDiffGeneration(t, ctx, database, projector, scopeB, "gen:nsdiff:b1", "cluster-b", t1, 1, []k8sNSDiffSeed{
		{scopeID: scopeB, clusterID: "cluster-b", namespace: "shared", labels: map[string]string{}},
		{scopeID: scopeB, clusterID: "cluster-b", namespace: "payments", labels: map[string]string{"environment": "unknown-token", "app.kubernetes.io/environment": "staging"}},
	})

	compare := func(stage string) {
		t.Helper()
		direct := "SELECT cluster_id, namespace, ns_scope_id, canonical_env FROM (%s) AS latest"
		directLegacy := k8sNSDiffRows(t, ctx, database, fmt.Sprintf(direct, legacyK8sNamespaceLatestActiveSQL("")))
		directCurrent := k8sNSDiffRows(t, ctx, database, fmt.Sprintf(direct, supplyChainKubernetesNamespaceLatestActiveSQL("")))
		if len(directLegacy) < 5 || len(directCurrent) < 5 {
			t.Fatalf("%s latest-active rows legacy=%d current=%d, want at least 5 seeded namespaces", stage, len(directLegacy), len(directCurrent))
		}
		assertK8sNSDiffEqual(t, stage, "latest-active rows", directLegacy, directCurrent)
		grant := "SELECT cluster_id, namespace, ns_scope_id, canonical_env FROM (%s) AS latest"
		assertK8sNSDiffEqual(t, stage, "latest-active rows scope-a grant",
			k8sNSDiffRows(t, ctx, database, fmt.Sprintf(grant, legacyK8sNamespaceLatestActiveSQL("\n        AND ns_scope.scope_id = ANY($1::text[])")), array.Of([]string{scopeA})),
			k8sNSDiffRows(t, ctx, database, fmt.Sprintf(grant, supplyChainKubernetesNamespaceLatestActiveSQL("\n        AND ns_obj.scope_id = ANY($1::text[])")), array.Of([]string{scopeA})))

		newFrag := supplyChainKubernetesNamespaceLatestActiveSQL("")
		if strings.Count(groupedInventoryKubernetesNamespaceEnvLeg, newFrag) != 1 {
			t.Fatalf("grouped leg does not contain exactly one latest-active fragment; differential oracle drifted")
		}
		legacyLeg := strings.Replace(groupedInventoryKubernetesNamespaceEnvLeg, newFrag, legacyK8sNamespaceLatestActiveSQL(""), 1)
		renumber := strings.NewReplacer("$19", "$2", "$18", "$1")
		for label, scopes := range map[string][]string{"unscoped": {}, "scope-a grant": {scopeA}} {
			legacyRows := k8sNSDiffRows(t, ctx, database,
				"SELECT repository_id, subject_digest, dim_id, granted FROM ("+renumber.Replace(legacyLeg)+") AS leg",
				array.Of([]string{}), array.Of(scopes))
			currentRows := k8sNSDiffRows(t, ctx, database,
				"SELECT repository_id, subject_digest, dim_id, granted FROM ("+renumber.Replace(groupedInventoryKubernetesNamespaceEnvLeg)+") AS leg",
				array.Of([]string{}), array.Of(scopes))
			assertK8sNSDiffEqual(t, stage, "grouped leg "+label, legacyRows, currentRows)
		}

		newExtra := "\n      AND %[3]s <> ''\n      AND BTRIM(%[3]s) IN (" + supplyChainKubernetesCanonicalEnvsSQL + ")\n      AND (\n            (\n              COALESCE(cardinality(%[4]s::text[]), 0) = 0\n              AND COALESCE(cardinality(%[5]s::text[]), 0) = 0\n            )\n            OR ns_obj.scope_id = ANY(%[5]s::text[])\n          )"
		ctNewFrag := supplyChainKubernetesNamespaceLatestActiveSQL(newExtra)
		if strings.Count(supplyChainKubernetesFilterEnvironmentMatchesCTESQL, ctNewFrag) != 1 {
			t.Fatalf("runtime-filter CTE does not contain exactly one latest-active fragment; differential oracle drifted")
		}
		legacyExtra := strings.Replace(newExtra, "ns_obj.scope_id", "ns_scope.scope_id", 1)
		legacyCTERaw := strings.Replace(supplyChainKubernetesFilterEnvironmentMatchesCTESQL, ctNewFrag, legacyK8sNamespaceLatestActiveSQL(legacyExtra), 1)
		formatCTE := func(raw string) string {
			formatted := fmt.Sprintf(raw, "unused1", "unused2", "$1", "$2", "$3")
			return "WITH " + strings.TrimSuffix(strings.TrimSpace(formatted), ",") +
				" SELECT subject_digest FROM runtime_kubernetes_environment_matches"
		}
		for _, env := range []string{"prod", "qa", "stage"} {
			for label, scopes := range map[string][]string{"unscoped": {}, "scope-a grant": {scopeA}} {
				legacyRows := k8sNSDiffRows(t, ctx, database, formatCTE(legacyCTERaw), env, array.Of([]string{}), array.Of(scopes))
				currentRows := k8sNSDiffRows(t, ctx, database, formatCTE(supplyChainKubernetesFilterEnvironmentMatchesCTESQL), env, array.Of([]string{}), array.Of(scopes))
				assertK8sNSDiffEqual(t, stage, "runtime-filter env="+env+" "+label, legacyRows, currentRows)
			}
		}
	}
	compare("generation-1")

	activateK8sNSDiffGeneration(t, ctx, database, scopeA, "gen:nsdiff:a2")
	seedK8sNSDiffGeneration(t, ctx, database, projector, scopeA, "gen:nsdiff:a2", "cluster-a", t2, 2, []k8sNSDiffSeed{
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "payments", labels: map[string]string{"environment": "qa", "app.kubernetes.io/environment": "production"}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "shared", labels: map[string]string{"app.kubernetes.io/environment": "production"}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "cleared", labels: map[string]string{}},
		{scopeID: scopeA, clusterID: "cluster-a", namespace: "gone", labels: map[string]string{"environment": "prod"}, tombstone: true},
	})
	compare("generation-2")

	// The newer unlabeled snapshot must have cleared the read-model labels
	// through the real projector, and the tombstone must have deleted its row.
	var clearedLabels string
	if err := database.QueryRowContext(ctx, `
SELECT labels::text FROM kubernetes_live_objects_current WHERE cluster_id = 'cluster-a' AND name = 'cleared'`).Scan(&clearedLabels); err != nil {
		t.Fatalf("read cleared labels: %v", err)
	}
	if clearedLabels != "{}" {
		t.Fatalf("cleared namespace labels = %s, want {} (projector did not clear labels on newer unlabeled fact)", clearedLabels)
	}
	var goneRows int
	if err := database.QueryRowContext(ctx, `
SELECT COUNT(*) FROM kubernetes_live_objects_current WHERE cluster_id = 'cluster-a' AND name = 'gone'`).Scan(&goneRows); err != nil {
		t.Fatalf("count gone rows: %v", err)
	}
	if goneRows != 0 {
		t.Fatalf("tombstoned namespace rows = %d, want 0", goneRows)
	}

	// EXPLAIN proof: the new fragment never scans fact_records.
	explain := func(label, fragment string) string {
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) SELECT cluster_id, namespace, ns_scope_id, canonical_env FROM ("+fragment+") AS latest")
		if err != nil {
			t.Fatalf("explain %s: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			lines = append(lines, line)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("=== EXPLAIN %s ===\n%s", label, plan)
		return plan
	}
	legacyPlan := explain("legacy fact_records leg", legacyK8sNamespaceLatestActiveSQL(""))
	currentPlan := explain("read-model leg", supplyChainKubernetesNamespaceLatestActiveSQL(""))
	if !strings.Contains(legacyPlan, "fact_records") {
		t.Errorf("legacy plan does not scan fact_records; comparison is vacuous:\n%s", legacyPlan)
	}
	if strings.Contains(currentPlan, "fact_records") {
		t.Errorf("read-model plan still scans fact_records:\n%s", currentPlan)
	}
	if !strings.Contains(currentPlan, "kubernetes_live_objects_current") {
		t.Errorf("read-model plan does not scan kubernetes_live_objects_current:\n%s", currentPlan)
	}
}
