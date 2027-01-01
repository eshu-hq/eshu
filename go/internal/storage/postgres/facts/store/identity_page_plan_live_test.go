// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13184 disposable PostgreSQL 18 plan guard: EXPLAIN (FORMAT JSON) of the streaming identity load on the migrated schema must drive from active (scope_id, active_generation_id) pairs into fact_records_identity_epoch_scope_gen_idx or partitioned fact_records_*_active_fact_kind_idx (bounding scope_id and generation_id) with no hashed SubPlan and no Seq Scan on fact_records, under custom and forced-generic plans, and stream the full active set in global (observed_at, fact_id) order in one statement
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// identityPagePlan is what the plan guard reads from one EXPLAIN (FORMAT JSON)
// of the streaming identity load (#13184).
type identityPagePlan struct {
	raw       string
	nodeTypes []string
	// scopeGenIndexScan records an Index Scan or Index Only Scan on
	// fact_records_identity_epoch_scope_gen_idx (or a partition leaf of it),
	// or a seek on partitioned fact_records_*_active_fact_kind_idx bounding
	// scope_id and generation_id, the node a healthy streaming load rides
	// for every active (scope_id, generation_id) pair.
	scopeGenIndexScan   bool
	nonScopeGenFactScan []string
	hashedSubPlan       bool
	seqScanOnFacts      bool
	sorts               bool
}

// identityPageGenericStatement names the prepared statement the generic-plan
// guard plans.
const identityPageGenericStatement = "identity_page_generic_probe"

// explainIdentityStream plans the parameter-free production streaming query
// and walks the plan tree. This is the custom plan a fresh statement gets.
func explainIdentityStream(
	ctx context.Context, t *testing.T, db *sql.DB, query string,
) identityPagePlan {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+query).Scan(&raw); err != nil {
		t.Fatalf("explain stream query: %v", err)
	}
	return decodeIdentityPagePlan(t, raw)
}

// explainIdentityStreamGeneric plans the streaming query as a prepared
// statement under plan_cache_mode = force_generic_plan (the equivalent of the
// retired keyset generic-plan guard, #13184). The production store runs this
// one statement on every cache-miss load through a driver that caches
// prepared statements, so PostgreSQL may serve the generic plan after five
// executions. The query binds no parameters, so the generic plan cannot hide
// a cursor the way the keyset query's could; this guard proves the forced
// generic plan still rides the scope-generation index with no sequential
// scan. A bare EXPLAIN never shows that plan; PREPARE and EXECUTE do.
func explainIdentityStreamGeneric(
	ctx context.Context, t *testing.T, db *sql.DB, query string,
) identityPagePlan {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("force generic plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	var mode string
	if err := conn.QueryRowContext(ctx, "SHOW plan_cache_mode").Scan(&mode); err != nil || mode != "force_generic_plan" {
		t.Fatalf("plan_cache_mode = %q (err %v), want force_generic_plan", mode, err)
	}
	prepare := "PREPARE " + identityPageGenericStatement + " AS " + query
	if _, err := conn.ExecContext(ctx, prepare); err != nil {
		t.Fatalf("prepare stream query: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+identityPageGenericStatement)
	}()
	var raw []byte
	if err := conn.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) EXECUTE "+identityPageGenericStatement).Scan(&raw); err != nil {
		t.Fatalf("explain generic stream query: %v", err)
	}
	return decodeIdentityPagePlan(t, raw)
}

// decodeIdentityPagePlan walks an EXPLAIN (FORMAT JSON) document of the
// streaming identity query.
func decodeIdentityPagePlan(t *testing.T, raw []byte) identityPagePlan {
	t.Helper()
	var plans []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode plan: %v (%d plans)\n%s", err, len(plans), raw)
	}
	plan := identityPagePlan{raw: string(raw)}
	var walk func(node map[string]any, parentRelation string)
	walk = func(node map[string]any, parentRelation string) {
		nodeType, _ := node["Node Type"].(string)
		plan.nodeTypes = append(plan.nodeTypes, nodeType)
		relation, _ := node["Relation Name"].(string)
		effectiveRelation := relation
		if effectiveRelation == "" {
			effectiveRelation = parentRelation
		}
		index, _ := node["Index Name"].(string)
		indexCond, _ := node["Index Cond"].(string)
		filter, _ := node["Filter"].(string)
		isActiveFactKindIndex := strings.HasPrefix(index, "fact_records_") &&
			strings.HasSuffix(index, "_active_fact_kind_idx") &&
			strings.Contains(indexCond, "scope_id") &&
			strings.Contains(indexCond, "generation_id")
		isScopeGenIndex := index == "fact_records_identity_epoch_scope_gen_idx" ||
			strings.HasPrefix(index, "fact_records_identity_epoch_scope_gen_idx_") ||
			isActiveFactKindIndex
		if (nodeType == "Index Scan" || nodeType == "Index Only Scan") && isScopeGenIndex {
			plan.scopeGenIndexScan = true
		}
		if (nodeType == "Index Scan" || nodeType == "Index Only Scan" || nodeType == "Bitmap Index Scan") &&
			strings.HasPrefix(effectiveRelation, "fact_records") && !isScopeGenIndex {
			plan.nonScopeGenFactScan = append(plan.nonScopeGenFactScan, nodeType+":"+effectiveRelation+":"+index)
		}
		if nodeType == "Seq Scan" && strings.HasPrefix(relation, "fact_records") {
			actualRows, _ := node["Actual Rows"].(float64)
			removed, _ := node["Rows Removed by Filter"].(float64)
			hit, _ := node["Shared Hit Blocks"].(float64)
			read, _ := node["Shared Read Blocks"].(float64)
			if relation == "fact_records" || actualRows > 0 || removed > 0 || hit+read > 0 {
				plan.seqScanOnFacts = true
			}
		}
		if nodeType == "Sort" {
			// The streaming load sorts the active set once for its global
			// ORDER BY; the field is recorded for diagnostics only (#13184).
			actualRows, hasActual := node["Actual Rows"].(float64)
			if !hasActual || actualRows > 0 {
				plan.sorts = true
			}
		}
		if strings.Contains(filter, "hashed SubPlan") {
			plan.hashedSubPlan = true
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m, effectiveRelation)
				}
			}
		}
	}
	walk(plans[0].Plan, "")
	return plan
}

// TestIdentityPageQueryPlanRidesOrderedIndexLive pins the plan shape of the
// streaming identity load on a real server (#13184). The load must drive from
// the active (scope_id, active_generation_id) pairs into
// fact_records_identity_epoch_scope_gen_idx or a partitioned
// fact_records_*_active_fact_kind_idx bounding scope_id and generation_id,
// with no hashed SubPlan (the retired idx_v2 "OR FALSE" shape, #7805) and no
// sequential scan on fact_records, so superseded generations are never read.
// A single Sort for the global ORDER BY is expected and allowed: unlike the
// retired per-page top-N sort it runs once per load.
//
// The guard also plans the load as a prepared statement under
// plan_cache_mode = force_generic_plan (PREPARE and EXECUTE, since a bare
// EXPLAIN never shows the generic plan) and requires the same healthy shape,
// then streams the whole active set through one prepared statement under the
// default plan_cache_mode = auto past the five-execution generic-plan
// threshold and requires the full set in global order on every execution.
//
// Run locally with ESHU_IDENTITY_EPOCH_PROOF_DSN and
// ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE=1, or ESHU_POSTGRES_TEST_DSN.
func TestIdentityPageQueryPlanRidesOrderedIndexLive(t *testing.T) {
	db, ctx := openIdentityEpochProofSchema(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("exec %.80q: %v", query, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
	      SELECT 'scope-'||n, 'src', 'oci_registry', 'key-'||n, 'col', 'p'||n, now(), now(), 'active', 'gen-'||n||'-a' FROM generate_series(1,150) n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	      SELECT 'gen-'||n||'-'||g, 'scope-'||n, 'sched', now(), now(), CASE g WHEN 'a' THEN 'active' ELSE 'superseded' END
	      FROM generate_series(1,150) n, (VALUES ('a'),('s')) gs(g)`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'f-'||n||'-'||g||'-'||i, 'scope-'||n, 'gen-'||n||'-'||g, 'oci_registry.image_tag_observation',
	             'k'||n||'-'||g||'-'||i, 'oci_registry', 'sk'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	      FROM generate_series(1,150) n, (VALUES ('a',500),('s',400)) gs(g,cnt), LATERAL generate_series(1,gs.cnt) i`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'b-'||n||'-'||i, 'scope-'||n, 'gen-'||n||'-a', 'file', 'b'||n||'-'||i, 'git', 'bk'||i, now(), now(), '{}'::jsonb, fact_domain_family('file')
	      FROM generate_series(1,150) n, generate_series(1,800) i`)
	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)
	exec(`ANALYZE fact_records`)

	assertIdentityPageShape(t, "identity stream (custom plan)",
		explainIdentityStream(ctx, t, db, activefacts.ListActiveContainerImageIdentityFactsQuery))
	assertIdentityPageShape(t, "identity stream (generic plan)",
		explainIdentityStreamGeneric(ctx, t, db, activefacts.ListActiveContainerImageIdentityFactsQuery))

	assertIdentityStreamAutoModeServesFullOrderedSet(ctx, t, db)
}

// assertIdentityStreamAutoModeServesFullOrderedSet streams the whole active
// identity set through one prepared statement under the default
// plan_cache_mode = auto, the way the production driver (pgx statement
// cache) executes the load, past the five-execution point where PostgreSQL
// may switch to the generic plan. Every execution must return the full
// 75,000-row active set in non-decreasing (observed_at, fact_id) order; the
// forced-generic EXPLAIN guard above already pinned that plan's shape, so a
// generic plan here is safe by construction (the query binds no parameters).
func assertIdentityStreamAutoModeServesFullOrderedSet(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	const statement = "identity_stream_auto_probe"
	if _, err := conn.ExecContext(ctx, "PREPARE "+statement+" AS "+
		activefacts.ListActiveContainerImageIdentityFactsQuery); err != nil {
		t.Fatalf("prepare stream query: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+statement) }()
	var mode string
	if err := conn.QueryRowContext(ctx, "SHOW plan_cache_mode").Scan(&mode); err != nil || mode != "auto" {
		t.Fatalf("plan_cache_mode = %q (err %v), want auto", mode, err)
	}

	const executions = 7
	const wantRows = 150 * 500
	for run := 1; run <= executions; run++ {
		rows, err := conn.QueryContext(ctx, "EXECUTE "+statement)
		if err != nil {
			t.Fatalf("execute stream %d: %v", run, err)
		}
		n := 0
		var prevObserved time.Time
		var prevFactID string
		for rows.Next() {
			var factID string
			var observedAt time.Time
			// fact_id is column 1 and observed_at column 14 of the stream select.
			dest := make([]any, 16)
			for i := range dest {
				dest[i] = new(any)
			}
			dest[0], dest[13] = &factID, &observedAt
			if err := rows.Scan(dest...); err != nil {
				_ = rows.Close()
				t.Fatalf("scan stream %d: %v", run, err)
			}
			if n > 0 && (observedAt.Before(prevObserved) ||
				(observedAt.Equal(prevObserved) && factID < prevFactID)) {
				_ = rows.Close()
				t.Fatalf("stream %d out of order at row %d: (%s, %q) after (%s, %q)",
					run, n, observedAt.Format(time.RFC3339Nano), factID,
					prevObserved.Format(time.RFC3339Nano), prevFactID)
			}
			prevObserved, prevFactID = observedAt, factID
			n++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatalf("read stream %d: %v", run, err)
		}
		_ = rows.Close()
		if n != wantRows {
			t.Fatalf("stream %d rows = %d, want %d", run, n, wantRows)
		}
	}
	var generic, custom int
	if err := conn.QueryRowContext(ctx,
		"SELECT generic_plans, custom_plans FROM pg_prepared_statements WHERE name = $1", statement,
	).Scan(&generic, &custom); err != nil {
		t.Fatalf("read pg_prepared_statements: %v", err)
	}
	t.Logf("auto mode: %d streaming executions of %d rows, generic_plans=%d custom_plans=%d",
		executions, wantRows, generic, custom)
	if generic+custom < executions {
		t.Fatalf("pg_prepared_statements counted %d executions, want >= %d (walk too short to cross the generic-plan threshold)",
			generic+custom, executions)
	}
}

// assertIdentityPageShape fails the test when a streaming plan loses the
// scope-generation index drive, regains the retired hashed SubPlan filter, or
// sequentially scans fact_records (#13184).
func assertIdentityPageShape(t *testing.T, name string, plan identityPagePlan) {
	t.Helper()
	if !plan.scopeGenIndexScan {
		t.Errorf("%s: no Index Scan on fact_records_identity_epoch_scope_gen_idx or scope/generation-bounded fact_records_*_active_fact_kind_idx; node types %v\n%s", name, plan.nodeTypes, plan.raw)
	}
	if len(plan.nonScopeGenFactScan) > 0 {
		t.Errorf("%s: scanned fact_records via non-scope-gen index(es) %v; node types %v\n%s", name, plan.nonScopeGenFactScan, plan.nodeTypes, plan.raw)
	}
	if plan.hashedSubPlan {
		t.Errorf("%s: active generations are filtered with a hashed SubPlan (retired idx_v2 shape); node types %v\n%s", name, plan.nodeTypes, plan.raw)
	}
	if plan.seqScanOnFacts {
		t.Errorf("%s: plan sequentially scans fact_records; node types %v\n%s", name, plan.nodeTypes, plan.raw)
	}
}

// TestKubernetesCorrelationOCISourceReadLive proves the #12231 OCI-only read on
// the migrated schema: the streaming query keeps the identity load's healthy
// plan (scope-generation index drive, no hashed SubPlan, no Seq Scan,
// #13184), the loader returns only active OCI rows plus the epoch of exactly
// those rows, the git rows that move the 7-arm epoch never reach it, and the
// OCI-epoch reopen listing executes against the live schema.
func TestKubernetesCorrelationOCISourceReadLive(t *testing.T) {
	db, ctx := openIdentityEpochProofSchema(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("exec %.80q: %v", query, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
	      SELECT 'k8s-oci-scope-'||n, 'src', 'oci_registry', 'k8s-oci-key-'||n, 'col', 'kp'||n, now(), now(), 'active', 'k8s-oci-gen-'||n||'-a' FROM generate_series(1,150) n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	      SELECT 'k8s-oci-gen-'||n||'-'||g, 'k8s-oci-scope-'||n, 'sched', now(), now(), CASE g WHEN 'a' THEN 'active' ELSE 'superseded' END
	      FROM generate_series(1,150) n, (VALUES ('a'),('s')) gs(g)`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'ko-'||n||'-'||g||'-'||i, 'k8s-oci-scope-'||n, 'k8s-oci-gen-'||n||'-'||g, 'oci_registry.image_manifest',
	             'ko'||n||'-'||g||'-'||i, 'oci_registry', 'ksk'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb, fact_domain_family('oci_registry.image_manifest')
	      FROM generate_series(1,150) n, (VALUES ('a',500),('s',400)) gs(g,cnt), LATERAL generate_series(1,gs.cnt) i`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'kg-'||n||'-'||i, 'k8s-oci-scope-'||n, 'k8s-oci-gen-'||n||'-a', 'file', 'kg'||n||'-'||i, 'git', 'kgk'||i, now(), now(),
	             '{"parsed_file_data":{"dockerfile_stages":[]}}'::jsonb, fact_domain_family('file')
	      FROM generate_series(1,150) n, generate_series(1,800) i`)
	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)
	exec(`ANALYZE fact_records`)

	assertIdentityPageShape(t, "kubernetes correlation oci stream",
		explainIdentityStream(ctx, t, db, activefacts.ListActiveKubernetesCorrelationOCISourceFactsQuery))

	store := NewFactStore(SQLDB{DB: db})
	loaded, epoch, err := store.ListActiveKubernetesCorrelationOCISourceFacts(ctx)
	if err != nil {
		t.Fatalf("ListActiveKubernetesCorrelationOCISourceFacts() error = %v", err)
	}
	ours := 0
	for _, env := range loaded {
		if !strings.HasPrefix(env.FactKind, "oci_registry.") {
			t.Fatalf("loader returned non-OCI fact %s (%s)", env.FactID, env.FactKind)
		}
		if strings.HasPrefix(env.FactID, "ko-") {
			if !strings.Contains(env.GenerationID, "-a") {
				t.Fatalf("loader returned superseded-generation fact %s", env.FactID)
			}
			ours++
		}
	}
	if ours != 150*500 {
		t.Fatalf("active OCI rows loaded = %d, want %d", ours, 150*500)
	}
	if epoch.EpochCount != int64(len(loaded)) || epoch.EpochFingerprint == "" {
		t.Fatalf("epoch = %+v, want count %d over the rows read", epoch, len(loaded))
	}

	// Git churn moves the 7-arm epoch but not the OCI epoch.
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      VALUES ('kg-churn', 'k8s-oci-scope-1', 'k8s-oci-gen-1-a', 'file', 'kg-churn', 'git', 'kgk-churn', now(), now(),
	              '{"parsed_file_data":{"dockerfile_stages":[]}}'::jsonb, fact_domain_family('file'))`)
	_, after, err := store.ListActiveKubernetesCorrelationOCISourceFacts(ctx)
	if err != nil {
		t.Fatalf("second OCI read: %v", err)
	}
	if after.EpochCount != epoch.EpochCount || after.EpochFingerprint != epoch.EpochFingerprint ||
		(after.EpochMaxObservedAt == nil) != (epoch.EpochMaxObservedAt == nil) ||
		(after.EpochMaxObservedAt != nil && !after.EpochMaxObservedAt.Equal(*epoch.EpochMaxObservedAt)) {
		t.Fatalf("OCI epoch moved on git churn: before %+v after %+v", epoch, after)
	}

	rows, err := db.QueryContext(ctx, reopen.ListKubernetesCorrelationReopenCandidatesQuery, "kubernetes_correlation_materialization")
	if err != nil {
		t.Fatalf("kubernetes correlation reopen listing: %v", err)
	}
	_ = rows.Close()
}

// legacyIdentityFactIDsQuery13184 is the retired #7805 active-set restriction
// (idx_v2 ordered scan with the "OR FALSE" hashed SubPlan) projected to
// fact_id, built from the production activefacts.IdentityFactFilterSQL constant so the
// 7-arm filter can never drift from the shipped text. Only the
// active-generation mechanism is the legacy one under test.
const legacyIdentityFactIDsQuery13184 = `
SELECT fact.fact_id
FROM fact_records AS fact
WHERE ` + activefacts.IdentityFactFilterSQL + `
  AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)
  AND fact.is_tombstone = FALSE
  AND (
    (fact.scope_id, fact.generation_id) IN (
      SELECT scope.scope_id, scope.active_generation_id
      FROM ingestion_scopes AS scope
      JOIN scope_generations AS generation
        ON generation.scope_id = scope.scope_id
       AND generation.generation_id = scope.active_generation_id
      WHERE generation.status = 'active'
    )
    OR FALSE
  )
  AND fact.fact_id LIKE 'd13184-%'
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// legacyIdentityFactIDs runs the retired-mechanism oracle and returns its
// ordered d13184- fact_id list.
func legacyIdentityFactIDs(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, legacyIdentityFactIDsQuery13184)
	if err != nil {
		t.Fatalf("legacy identity oracle: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan legacy identity oracle: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read legacy identity oracle: %v", err)
	}
	return ids
}

// streamedIdentityFactIDs loads through the production FactStore and returns
// the ordered d13184- fact_id list.
func streamedIdentityFactIDs(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	loaded, err := NewFactStore(SQLDB{DB: db}).ListActiveContainerImageIdentityFacts(ctx)
	if err != nil {
		t.Fatalf("ListActiveContainerImageIdentityFacts(): %v", err)
	}
	var ids []string
	for _, env := range loaded {
		if strings.HasPrefix(env.FactID, "d13184-") {
			ids = append(ids, env.FactID)
		}
	}
	return ids
}

// TestIdentityStreamDifferentialAgainstLegacyLive proves #13184 exactness on
// live PostgreSQL 18: the streaming scope-generation load returns the
// byte-identical ordered fact_id list as the retired idx_v2 + OR FALSE load
// across all 7 identity arms, tombstones, superseded generations, a scope
// whose active generation row is not status 'active', a scope whose
// ingestion_scopes.status is not 'active' (which both mechanisms must still
// serve), and NULL domain_family rows on the pre-524 nullable schema.
func TestIdentityStreamDifferentialAgainstLegacyLive(t *testing.T) {
	db, ctx := openIdentityEpochProofSchema(t)
	base := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.60q: %v", query, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES
		('d13184-main', 'src', 'oci_registry', 'd13184-main', 'col', 'p1', $1, $1, 'active', 'd13184-main-a'),
		('d13184-disabled', 'src', 'oci_registry', 'd13184-disabled', 'col', 'p2', $1, $1, 'disabled', 'd13184-disabled-a'),
		('d13184-stale', 'src', 'oci_registry', 'd13184-stale', 'col', 'p3', $1, $1, 'active', 'd13184-stale-a')`, base)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES
		('d13184-main-a', 'd13184-main', 'sched', $1, $1, 'active'),
		('d13184-main-old', 'd13184-main', 'sched', $1, $1, 'superseded'),
		('d13184-disabled-a', 'd13184-disabled', 'sched', $1, $1, 'active'),
		('d13184-stale-a', 'd13184-stale', 'sched', $1, $1, 'superseded')`, base)
	insert := func(id, scope, gen, kind, src string, tombstone bool, payload string, sec int) {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, $2, $3, $4, $1, $5, $1, $6, $6, $7, $8::jsonb, fact_domain_family($4))`,
			id, scope, gen, kind, src, base.Add(time.Duration(sec)*time.Second), tombstone, payload)
	}
	// Included: one row per identity arm, split across the active and the
	// ingestion_scopes.status='disabled' scopes, plus an observed_at tie pair.
	insert("d13184-01-oci-tag", "d13184-main", "d13184-main-a", "oci_registry.image_tag_observation", "oci_registry", false, `{}`, 1)
	insert("d13184-02-oci-manifest", "d13184-main", "d13184-main-a", "oci_registry.image_manifest", "oci_registry", false, `{}`, 2)
	insert("d13184-03-oci-index", "d13184-disabled", "d13184-disabled-a", "oci_registry.image_index", "oci_registry", false, `{}`, 3)
	insert("d13184-04-aws", "d13184-main", "d13184-main-a", "aws_image_reference", "aws", false, `{}`, 4)
	insert("d13184-05-azure", "d13184-main", "d13184-main-a", "azure_image_reference", "azure", false, `{}`, 5)
	insert("d13184-06-gcp", "d13184-disabled", "d13184-disabled-a", "gcp_image_reference", "gcp", false, `{}`, 6)
	insert("d13184-07-awsrel", "d13184-main", "d13184-main-a", "aws_relationship", "aws", false, `{"target_type":"container_image"}`, 7)
	insert("d13184-08-entity-meta", "d13184-main", "d13184-main-a", "content_entity", "git", false, `{"entity_metadata":{"container_images":["reg/a:1"]}}`, 8)
	insert("d13184-09-entity-legacy-meta", "d13184-disabled", "d13184-disabled-a", "content_entity", "git", false, `{"metadata":{"container_images":["reg/b:1"]}}`, 9)
	insert("d13184-10-file", "d13184-main", "d13184-main-a", "file", "git", false, `{"parsed_file_data":{"dockerfile_stages":[]}}`, 10)
	insert("d13184-11-tie-b", "d13184-main", "d13184-main-a", "oci_registry.image_tag_observation", "oci_registry", false, `{}`, 11)
	insert("d13184-11-tie-a", "d13184-main", "d13184-main-a", "oci_registry.image_tag_observation", "oci_registry", false, `{}`, 11)
	// Excluded controls.
	insert("d13184-x-tombstone", "d13184-main", "d13184-main-a", "oci_registry.image_tag_observation", "oci_registry", true, `{}`, 12)
	insert("d13184-x-superseded", "d13184-main", "d13184-main-old", "aws_image_reference", "aws", false, `{}`, 13)
	insert("d13184-x-rel-target", "d13184-main", "d13184-main-a", "aws_relationship", "aws", false, `{"target_type":"ec2_instance"}`, 14)
	insert("d13184-x-entity-plain", "d13184-main", "d13184-main-a", "content_entity", "git", false, `{}`, 15)
	insert("d13184-x-file-plain", "d13184-main", "d13184-main-a", "file", "git", false, `{}`, 16)
	insert("d13184-x-wrong-source", "d13184-main", "d13184-main-a", "aws_image_reference", "gcp", false, `{}`, 17)
	insert("d13184-x-stale-gen", "d13184-stale", "d13184-stale-a", "oci_registry.image_tag_observation", "oci_registry", false, `{}`, 18)
	insert("d13184-x-other-kind", "d13184-main", "d13184-main-a", "repository", "git", false, `{}`, 19)

	want := []string{
		"d13184-01-oci-tag", "d13184-02-oci-manifest", "d13184-03-oci-index",
		"d13184-04-aws", "d13184-05-azure", "d13184-06-gcp", "d13184-07-awsrel",
		"d13184-08-entity-meta", "d13184-09-entity-legacy-meta", "d13184-10-file",
		"d13184-11-tie-a", "d13184-11-tie-b",
	}
	if legacy := legacyIdentityFactIDs(ctx, t, db); !slices.Equal(legacy, want) {
		t.Fatalf("legacy oracle IDs = %v, want %v (fixture does not pin the intended set)", legacy, want)
	}
	if got := streamedIdentityFactIDs(ctx, t, db); !slices.Equal(got, want) {
		t.Fatalf("streaming load IDs = %v, want byte-identical legacy list %v", got, want)
	}
}

// TestIdentityStreamNullFamilyAndSiblingPruningLive proves the #13184
// NULL-family arms on live PostgreSQL 18: on the pre-524 nullable schema the
// streaming load still matches the legacy oracle for NULL domain_family rows,
// and the warnings and SLSA sibling loads (which gained NULL-safe pruning
// predicates in #13184) prune to their single partition on the post-524
// schema while still returning NULL-family rows on the nullable schema.
func TestIdentityStreamNullFamilyAndSiblingPruningLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv(identityEpochProofDSNEnv))
	if dsn != "" {
		if os.Getenv(identityEpochProofDisposableEnv) != "1" {
			t.Fatalf("%s is set without %s=1", identityEpochProofDSNEnv, identityEpochProofDisposableEnv)
		}
	} else {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		dsn = reducerDomainFairnessDSN()
	}
	if dsn == "" {
		t.Skip("set ESHU_IDENTITY_EPOCH_PROOF_DSN (with ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE=1), ESHU_POSTGRES_TEST_DSN, or ESHU_REDUCER_FAIRNESS_PROOF_DSN to run the #13184 NULL-family live proof")
	}
	t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	base := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	t.Run("nullable_schema_differential_and_sibling_visibility", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "identity_13184_null", setupCoreReaderUnpartitionedNullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := db.ExecContext(ctx, q, args...); err != nil {
				t.Fatalf("exec %.60q: %v", q, err)
			}
		}
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status)
			VALUES ('d13184-null-scope', 'repository', 'git', 'd13184-null-scope', 'git', 'd13184-null-scope', NULL, $1, $1, 'active')`, base)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES
			('d13184-null-old', 'd13184-null-scope', 'synthetic', $1, $1, 'superseded', $1),
			('d13184-null-a', 'd13184-null-scope', 'synthetic', $1, $1, 'active', $1)`, base)
		exec(`UPDATE ingestion_scopes SET active_generation_id = 'd13184-null-a' WHERE scope_id = 'd13184-null-scope'`)
		insert := func(id, gen, kind, src string, family sql.NullString, tombstone bool, payload string, sec int) {
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
				VALUES ($1, 'd13184-null-scope', $2, $3, $4, $1, $5, $1, $6, $6, $7, $8::jsonb)`,
				id, gen, kind, family, src, base.Add(time.Duration(sec)*time.Second), tombstone, payload)
		}
		nullDF := sql.NullString{}
		insert("d13184-01-null-oci", "d13184-null-a", "oci_registry.image_tag_observation", "oci_registry", nullDF, false, `{}`, 1)
		insert("d13184-02-null-file", "d13184-null-a", "file", "git", nullDF, false, `{"parsed_file_data":{"dockerfile_stages":[]}}`, 2)
		insert("d13184-03-pop-entity", "d13184-null-a", "content_entity", "git", sql.NullString{String: "code", Valid: true}, false, `{"entity_metadata":{"container_images":["reg/a:1"]}}`, 3)
		insert("d13184-x-null-superseded", "d13184-null-old", "aws_image_reference", "aws", nullDF, false, `{}`, 4)
		insert("d13184-x-null-tombstone", "d13184-null-a", "aws_image_reference", "aws", nullDF, true, `{}`, 5)
		insert("d13184-04-null-warning", "d13184-null-a", "oci_registry.warning", "oci_registry", nullDF, false, `{"warning_code":"tag_list_truncated"}`, 6)
		insert("d13184-05-null-slsa", "d13184-null-a", "attestation.slsa_provenance", "sbom_attestation", nullDF, false, `{}`, 7)
		insert("d13184-x-warn-wrong-family", "d13184-null-a", "oci_registry.warning", "oci_registry", sql.NullString{String: "code", Valid: true}, false, `{"warning_code":"x"}`, 8)
		insert("d13184-x-slsa-wrong-family", "d13184-null-a", "attestation.slsa_provenance", "sbom_attestation", sql.NullString{String: "code", Valid: true}, false, `{}`, 9)

		want := []string{"d13184-01-null-oci", "d13184-02-null-file", "d13184-03-pop-entity"}
		if legacy := legacyIdentityFactIDs(ctx, t, db); !slices.Equal(legacy, want) {
			t.Fatalf("nullable legacy oracle IDs = %v, want %v", legacy, want)
		}
		if got := streamedIdentityFactIDs(ctx, t, db); !slices.Equal(got, want) {
			t.Fatalf("nullable streaming IDs = %v, want %v (NULL rows must stay visible)", got, want)
		}

		store := NewFactStore(SQLDB{DB: db})
		warnings, err := store.ListActiveContainerImageIdentityWarnings(ctx)
		if err != nil {
			t.Fatalf("ListActiveContainerImageIdentityWarnings(): %v", err)
		}
		var warningIDs []string
		for _, env := range warnings {
			warningIDs = append(warningIDs, env.FactID)
		}
		if !slices.Equal(warningIDs, []string{"d13184-04-null-warning"}) {
			t.Fatalf("warning IDs = %v, want only the NULL-family warning", warningIDs)
		}
		slsa, err := store.ListActiveContainerImageSLSAFacts(ctx)
		if err != nil {
			t.Fatalf("ListActiveContainerImageSLSAFacts(): %v", err)
		}
		var slsaIDs []string
		for _, env := range slsa {
			slsaIDs = append(slsaIDs, env.FactID)
		}
		if !slices.Equal(slsaIDs, []string{"d13184-05-null-slsa"}) {
			t.Fatalf("SLSA IDs = %v, want only the NULL-family SLSA row", slsaIDs)
		}
	})

	t.Run("partitioned_single_leaf_pruning", func(t *testing.T) {
		sqlDB, ctx := openIdentityEpochProofSchema(t)
		assertEightLeafPartitionedFactRecords(t, ctx, sqlDB)
		for name, tc := range map[string]struct {
			query string
			leaf  string
		}{
			"warnings": {query: activefacts.ListActiveContainerImageIdentityWarningsQuery, leaf: "fact_records_kubernetes_runtime"},
			"slsa":     {query: activefacts.ListActiveContainerImageSLSAFactsQuery, leaf: "fact_records_supply_chain"},
		} {
			var raw []byte
			if err := sqlDB.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+tc.query, nil, "", 500).Scan(&raw); err != nil {
				t.Fatalf("explain %s: %v", name, err)
			}
			m := parsePartitionPlanMetrics(t, raw)
			for _, planned := range m.PlannedPartitions {
				if planned != tc.leaf && planned != "fact_records_default" {
					t.Fatalf("%s planned non-matching partition %q (planned=%v):\n%s", name, planned, m.PlannedPartitions, m.RawJSON)
				}
			}
			if !slices.Contains(m.PlannedPartitions, tc.leaf) {
				t.Fatalf("%s did not plan its own leaf %q (planned=%v):\n%s", name, tc.leaf, m.PlannedPartitions, m.RawJSON)
			}
			t.Logf("%s planned partitions = %v", name, m.PlannedPartitions)
		}
	})
}

// TestIdentityStreamScaled500kLive is the #13184 scaled proof gate: with
// 500,000 active identity rows and 2,850,000 superseded siblings (85.1% of
// the 3,350,000 identity rows), the full streaming load must finish within
// 15s with no sequential scan on fact_records. The retired idx_v2 page load
// filtered every superseded row on every page of this shape.
func TestIdentityStreamScaled500kLive(t *testing.T) {
	db, ctx := openIdentityEpochProofSchema(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("exec %.60q: %v", query, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT 's13184-'||n, 'src', 'oci_registry', 'k'||n, 'col', 'p'||n, now(), now(), 'active', 's13184-gen-'||n||'-a' FROM generate_series(1,250) n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		SELECT 's13184-gen-'||n||'-'||g, 's13184-'||n, 'sched', now(), now(), CASE g WHEN 'a' THEN 'active' ELSE 'superseded' END
		FROM generate_series(1,250) n, (VALUES ('a'),('s')) gs(g)`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
		SELECT 's13184-a-'||n||'-'||i, 's13184-'||n, 's13184-gen-'||n||'-a', 'oci_registry.image_tag_observation',
			'ska'||n||'-'||i, 'oci_registry', 'sa'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
		FROM generate_series(1,250) n, generate_series(1,2000) i`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
		SELECT 's13184-s-'||n||'-'||i, 's13184-'||n, 's13184-gen-'||n||'-s', 'oci_registry.image_tag_observation',
			'sks'||n||'-'||i, 'oci_registry', 'ss'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
		FROM generate_series(1,250) n, generate_series(1,11400) i`)
	exec(`ANALYZE ingestion_scopes, scope_generations, fact_records`)

	assertIdentityPageShape(t, "identity stream scaled 500k",
		explainIdentityStream(ctx, t, db, activefacts.ListActiveContainerImageIdentityFactsQuery))

	started := time.Now()
	loaded, err := NewFactStore(SQLDB{DB: db}).ListActiveContainerImageIdentityFacts(ctx)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("scaled ListActiveContainerImageIdentityFacts(): %v", err)
	}
	const activeRows, supersededRows = 500_000, 2_850_000
	t.Logf("scaled stream: active=%d superseded=%d (%.1f%% superseded) loaded=%d wall=%s",
		activeRows, supersededRows, 100*float64(supersededRows)/float64(activeRows+supersededRows), len(loaded), elapsed)
	if len(loaded) != activeRows {
		t.Fatalf("scaled loaded = %d, want %d active rows", len(loaded), activeRows)
	}
	for i := 1; i < len(loaded); i++ {
		prev, cur := loaded[i-1], loaded[i]
		if cur.ObservedAt.Before(prev.ObservedAt) ||
			(cur.ObservedAt.Equal(prev.ObservedAt) && cur.FactID < prev.FactID) {
			t.Fatalf("scaled stream out of order at %d: %q after %q", i, cur.FactID, prev.FactID)
		}
	}
	if elapsed > 15*time.Second {
		t.Fatalf("scaled stream wall time %s exceeds the 15s #13184 gate", elapsed)
	}
}

// TestDecodeIdentityPagePlanFlagsBitmapIndexScanOnNonScopeGenIndex pins that
// Bitmap Index Scan inherits its parent Bitmap Heap Scan's Relation Name in
// PostgreSQL EXPLAIN (FORMAT JSON), so a non-scope-gen bitmap index scan on a
// fact_records partition is caught instead of silently ignored (#13184).
func TestDecodeIdentityPagePlanFlagsBitmapIndexScanOnNonScopeGenIndex(t *testing.T) {
	t.Parallel()

	badRaw := []byte(`[{
		"Plan": {
			"Node Type": "Bitmap Heap Scan",
			"Relation Name": "fact_records_code",
			"Plans": [{
				"Node Type": "Bitmap Index Scan",
				"Index Name": "fact_records_code_scope_gen_idx"
			}]
		}
	}]`)
	badPlan := decodeIdentityPagePlan(t, badRaw)
	if len(badPlan.nonScopeGenFactScan) != 1 ||
		badPlan.nonScopeGenFactScan[0] != "Bitmap Index Scan:fact_records_code:fact_records_code_scope_gen_idx" {
		t.Fatalf("nonScopeGenFactScan = %v, want [Bitmap Index Scan:fact_records_code:fact_records_code_scope_gen_idx]", badPlan.nonScopeGenFactScan)
	}

	goodRaw := []byte(`[{
		"Plan": {
			"Node Type": "Bitmap Heap Scan",
			"Relation Name": "fact_records_code",
			"Plans": [{
				"Node Type": "Bitmap Index Scan",
				"Index Name": "fact_records_identity_epoch_scope_gen_idx_1"
			}]
		}
	}]`)
	goodPlan := decodeIdentityPagePlan(t, goodRaw)
	if len(goodPlan.nonScopeGenFactScan) != 0 {
		t.Fatalf("scope-gen Bitmap Index Scan falsely flagged: %v", goodPlan.nonScopeGenFactScan)
	}
}
