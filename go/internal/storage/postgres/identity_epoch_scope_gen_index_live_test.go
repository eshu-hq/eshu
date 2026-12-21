// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openIdentityEpochScopeGenProofDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12031 identity-epoch index live proof")
	}
	optIn := reducerFairnessProofOptIn(t, dsn)
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget identity-epoch proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		})
	ctx, db := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	return db, ctx
}

type identityEpochProbePlanSummary struct {
	raw                    string
	scopeGenIndexScan      bool
	scopeGenUnexpectedFilt string
	factRelations          []string
	heapFetches            int64
	rowsRemovedByFilter    int64
	seqScanOnFacts         bool
	executionTimeMS        float64
	sharedHitBlocks        int64
}

func explainIdentityEpochProbePlan(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	query string,
	args ...any,
) identityEpochProbePlanSummary {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain analyze query: %v", err)
	}
	var docs []struct {
		Plan            map[string]any `json:"Plan"`
		ExecutionTimeMS float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain JSON: %v (%d docs)\n%s", err, len(docs), raw)
	}
	out := identityEpochProbePlanSummary{
		raw:             string(raw),
		executionTimeMS: docs[0].ExecutionTimeMS,
	}
	if hit, ok := docs[0].Plan["Shared Hit Blocks"].(float64); ok {
		out.sharedHitBlocks = int64(hit)
	}
	relSet := make(map[string]struct{})
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		index, _ := node["Index Name"].(string)
		if strings.HasPrefix(relation, "fact_records") {
			relSet[relation] = struct{}{}
		}
		if (nodeType == "Index Only Scan" || nodeType == "Index Scan") &&
			(index == "fact_records_identity_epoch_scope_gen_idx" || strings.HasPrefix(index, "fact_records_identity_epoch_scope_gen_idx_")) {
			out.scopeGenIndexScan = true
			if nodeType == "Index Only Scan" {
				if hf, ok := node["Heap Fetches"].(float64); ok {
					out.heapFetches += int64(hf)
				}
			} else if filter, _ := node["Filter"].(string); filter != "" &&
				(!strings.Contains(filter, "domain_family") || strings.Contains(filter, "fact_kind") || strings.Contains(filter, "is_tombstone")) {
				out.scopeGenUnexpectedFilt = filter
			}
			if rr, ok := node["Rows Removed by Filter"].(float64); ok {
				out.rowsRemovedByFilter += int64(rr)
			}
		}
		if nodeType == "Seq Scan" && strings.HasPrefix(relation, "fact_records") {
			actualRows, _ := node["Actual Rows"].(float64)
			removed, _ := node["Rows Removed by Filter"].(float64)
			hit, _ := node["Shared Hit Blocks"].(float64)
			read, _ := node["Shared Read Blocks"].(float64)
			if relation == "fact_records" || actualRows > 0 || removed > 0 || hit+read > 0 {
				out.seqScanOnFacts = true
			}
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)
	for rel := range relSet {
		out.factRelations = append(out.factRelations, rel)
	}
	sort.Strings(out.factRelations)
	return out
}

// legacyPre12031ProbeIdentityEpochQuery is the pre-#12031 IN/OR FALSE oracle
// used strictly inside this live differential test to prove EXCEPT ALL 0/0
// byte-identical triple equivalence against probeIdentityEpochQuery.
const legacyPre12031ProbeIdentityEpochQuery = `
SELECT
    COALESCE(SUM(fact.cnt), 0)::bigint AS cnt, MAX(fact.max_observed) AS max_observed,
    encode(sha256(convert_to(COALESCE(string_agg(DISTINCT fact.scope_id::text || ':' || fact.generation_id::text, '|' ORDER BY fact.scope_id::text || ':' || fact.generation_id::text), ''), 'UTF8')), 'hex') AS fingerprint
FROM (
    SELECT
        fact.scope_id,
        fact.generation_id,
        COUNT(*) AS cnt,
        MAX(fact.observed_at) AS max_observed
    FROM fact_records AS fact
    WHERE ` + identityFactFilterSQL + `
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
    GROUP BY fact.scope_id, fact.generation_id
) AS fact
`

// TestIdentityEpochScopeGenIndexPlanAndEquivalenceLive proves #12031 end-to-end
// on live PostgreSQL 18 against the migrated schema:
//  1. Both fact_records_identity_epoch_scope_gen_idx and
//     fact_records_identity_epoch_idx_v2 are valid, ready, and unchanged on
//     idempotent ApplyBootstrap replay.
//  2. On a multi-generation fixture (500 scopes x 10 superseded + 1 active =
//     5,500 generations, 50k superseded + 5k active identity rows + 50k
//     background rows + NULL active_generation_id + tombstones),
//     probeIdentityEpochQuery and listContainerIdentityReopenCandidatesQuery
//     both execute an Index Only Scan using
//     fact_records_identity_epoch_scope_gen_idx with 0 Heap Fetches and 0
//     superseded rows filtered.
//  3. probeIdentityEpochQuery matches the pre-#12031 IN/OR FALSE query with
//     EXCEPT ALL = 0/0.
func TestIdentityEpochScopeGenIndexPlanAndEquivalenceLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)

	requiredIndexes := []string{
		"fact_records_identity_epoch_scope_gen_idx",
		"fact_records_identity_epoch_idx_v2",
	}
	oidsBefore := make(map[string]uint32)
	for _, idxName := range requiredIndexes {
		rows, err := sqlDB.QueryContext(ctx, `
SELECT c.relname, c.oid, i.indisvalid, i.indisready
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1 OR c.relname LIKE $1 || '_%'
ORDER BY c.relname`, idxName)
		if err != nil {
			t.Fatalf("query required index %s: %v", idxName, err)
		}
		matched := 0
		for rows.Next() {
			var relname string
			var oid uint32
			var valid, ready bool
			if err := rows.Scan(&relname, &oid, &valid, &ready); err != nil {
				_ = rows.Close()
				t.Fatalf("scan required index %s: %v", idxName, err)
			}
			if !valid || !ready {
				_ = rows.Close()
				t.Fatalf("required index %s (%s) valid=%t ready=%t, want true/true", idxName, relname, valid, ready)
			}
			oidsBefore[relname] = oid
			matched++
		}
		_ = rows.Close()
		if matched == 0 {
			t.Fatalf("required index %s (or per-leaf %s_*) missing", idxName, idxName)
		}
	}

	if err := ApplyBootstrap(ctx, SQLDB{DB: sqlDB}); err != nil {
		t.Fatalf("idempotent ApplyBootstrap replay: %v", err)
	}
	for idxName, wantOID := range oidsBefore {
		var gotOID uint32
		if err := sqlDB.QueryRowContext(ctx, `
SELECT c.oid
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&gotOID); err != nil {
			t.Fatalf("recheck oid for %s: %v", idxName, err)
		}
		if gotOID != wantOID {
			t.Fatalf("index %s rebuilt on replay: oid %d -> %d", idxName, wantOID, gotOID)
		}
	}

	exec := func(q string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %.80q: %v", q, err)
		}
	}

	// 500 active scopes + 10 scopes with NULL active_generation_id (edge case).
	exec(`INSERT INTO ingestion_scopes (
	    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	    observed_at, ingested_at, status, active_generation_id
	)
	SELECT 'scope-' || lpad(s::text, 4, '0'), 'repository', 'oci_registry', 'key-' || s,
	       'oci_registry', 'p-' || (s % 16), now() - interval '1 day', now() - interval '1 day',
	       'active', CASE WHEN s <= 500 THEN 'gen-' || lpad(s::text, 4, '0') || '-active' ELSE NULL END
	FROM generate_series(1, 510) AS s`)

	// 500 active + 5,000 superseded generations.
	exec(`INSERT INTO scope_generations (
	    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at
	)
	SELECT 'gen-' || lpad(s::text, 4, '0') || '-active', 'scope-' || lpad(s::text, 4, '0'),
	       'scheduled', now() - interval '1 hour', now() - interval '1 hour', 'active',
	       now() - interval '1 hour', NULL
	FROM generate_series(1, 500) AS s
	UNION ALL
	SELECT 'gen-' || lpad(s::text, 4, '0') || '-sup-' || lpad(g::text, 2, '0'),
	       'scope-' || lpad(s::text, 4, '0'), 'scheduled',
	       now() - (g * interval '1 day'), now() - (g * interval '1 day'), 'superseded',
	       now() - (g * interval '1 day'), now() - ((g - 1) * interval '1 day')
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 10) AS g`)

	// 5,000 active identity rows + 50,000 superseded identity rows + 50,000 non-identity rows + 500 tombstones.
	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
	)
	SELECT 'fa-' || s || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'oci_registry.image_tag_observation', 'sk-a-' || s || '-' || i,
	       'oci_registry', 'src-a-' || s || '-' || i,
	       now() - ((s * 10 + i) * interval '1 second'), now(), FALSE,
	       '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 10) AS i`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
	)
	SELECT 'fs-' || s || '-' || g || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-sup-' || lpad(g::text, 2, '0'),
	       'oci_registry.image_tag_observation', 'sk-s-' || s || '-' || g || '-' || i,
	       'oci_registry', 'src-s-' || s || '-' || g || '-' || i,
	       now() - ((g * 86400 + s * 10 + i) * interval '1 second'), now(), FALSE,
	       '{"registry":"example.com","repository":"repo","tag":"old"}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 10) AS g
	CROSS JOIN generate_series(1, 10) AS i`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
	)
	SELECT 'ft-' || s, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'oci_registry.image_tag_observation', 'sk-t-' || s,
	       'oci_registry', 'src-t-' || s,
	       now(), now(), TRUE, '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	FROM generate_series(1, 500) AS s`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
	)
	SELECT 'fn-' || s || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'file', 'sk-n-' || s || '-' || i,
	       'git', 'src-n-' || s || '-' || i,
	       now() - (i * interval '1 minute'), now(), FALSE, '{}'::jsonb, fact_domain_family('file')
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 100) AS i`)

	exec(`INSERT INTO fact_work_items (
	    work_item_id, scope_id, generation_id, stage, domain, status,
	    attempt_count, visible_at, created_at, updated_at, payload
	)
	SELECT 'wi-' || lpad(s::text, 4, '0'), 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'reducer', 'container_image_identity', 'succeeded',
	       1, now(), now() - interval '1 hour', now() - interval '30 minutes', '{}'::jsonb
	FROM generate_series(1, 500) AS s`)

	exec(`INSERT INTO container_identity_reopen_epochs (
	    work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
	    logic_version, claimed_at, recorded_at
	)
	SELECT 'wi-' || lpad(s::text, 4, '0'), 5000, now(), repeat('a', 64),
	       1, now() - interval '30 minutes', now() - interval '30 minutes'
	FROM generate_series(1, 500) AS s`)

	exec(`VACUUM ANALYZE fact_records, ingestion_scopes, scope_generations, fact_work_items, container_identity_reopen_epochs`)

	prunedLeaves := []string{
		"fact_records_documentation",
		"fact_records_identity_secrets",
		"fact_records_operations",
		"fact_records_reducer_derived",
		"fact_records_supply_chain",
	}
	assertScopeGenPlan := func(name string, plan identityEpochProbePlanSummary) {
		t.Helper()
		t.Logf("%s: relations=%v exec=%.3fms shared_hit=%d heap_fetches=%d rows_filtered=%d",
			name, plan.factRelations, plan.executionTimeMS, plan.sharedHitBlocks, plan.heapFetches, plan.rowsRemovedByFilter)
		if !plan.scopeGenIndexScan {
			t.Fatalf("%s did not use fact_records_identity_epoch_scope_gen_idx:\n%s", name, plan.raw)
		}
		if plan.scopeGenUnexpectedFilt != "" {
			t.Fatalf("%s had non-domain_family filter %q on scope_gen index scan:\n%s", name, plan.scopeGenUnexpectedFilt, plan.raw)
		}
		if plan.heapFetches != 0 || plan.rowsRemovedByFilter != 0 {
			t.Fatalf("%s heap_fetches=%d rows_filtered=%d, want 0/0:\n%s", name, plan.heapFetches, plan.rowsRemovedByFilter, plan.raw)
		}
		if plan.seqScanOnFacts {
			t.Fatalf("%s fell back to Seq Scan on fact_records:\n%s", name, plan.raw)
		}
		for _, forbidden := range prunedLeaves {
			if strings.Contains(plan.raw, forbidden) {
				t.Fatalf("%s scanned pruned leaf %s:\n%s", name, forbidden, plan.raw)
			}
		}
	}

	// 1. Plan proof for probeIdentityEpochQuery (post-#13121 prunes the 5
	// non-identity leaves; PG18 retains the partition-key Filter on leaf scans
	// so Index Scan over fact_records_identity_epoch_scope_gen_idx_* runs with
	// zero superseded rows filtered).
	assertScopeGenPlan("probeIdentityEpochQuery", explainIdentityEpochProbePlan(ctx, t, sqlDB, probeIdentityEpochQuery))

	// 2. Plan proof for listContainerIdentityReopenCandidatesQuery.
	assertScopeGenPlan("listContainerIdentityReopenCandidatesQuery",
		explainIdentityEpochProbePlan(ctx, t, sqlDB, listContainerIdentityReopenCandidatesQuery, "container_image_identity"))

	// 3. EXCEPT ALL 0/0 triple equivalence proof against pre-#12031 IN/OR FALSE oracle.
	var oldMinusNew, newMinusOld int64
	if err := sqlDB.QueryRowContext(ctx, `
WITH old_q AS (`+legacyPre12031ProbeIdentityEpochQuery+`),
     new_q AS (`+probeIdentityEpochQuery+`)
SELECT
    (SELECT count(*) FROM (SELECT * FROM old_q EXCEPT ALL SELECT * FROM new_q) d1),
    (SELECT count(*) FROM (SELECT * FROM new_q EXCEPT ALL SELECT * FROM old_q) d2)`).Scan(&oldMinusNew, &newMinusOld); err != nil {
		t.Fatalf("EXCEPT ALL equivalence query: %v", err)
	}
	if oldMinusNew != 0 || newMinusOld != 0 {
		t.Fatalf("EXCEPT ALL mismatch: old_minus_new=%d new_minus_old=%d, want 0/0", oldMinusNew, newMinusOld)
	}
}

// TestKubernetesTopologyReopenEpochSemanticsAndPlanLive proves the #12231
// bridge-target epoch on live PostgreSQL against the migrated schema: which
// rows are tokens, that a same-generation producer re-run (timestamp churn)
// does not move the epoch while a new bridge target does, that the gated
// listing turns exactly those two facts into input_changed false and true, and
// the plan of the probe at fleet scale (logged, with the fact_records
// no-scan guard).
func TestKubernetesTopologyReopenEpochSemanticsAndPlanLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %.80q: %v", q, err)
		}
	}
	scope := func(id, system, active string) {
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		    observed_at, ingested_at, status, active_generation_id)
		    VALUES ($1, 'repository', $2, $1, $2, 'p', now(), now(), 'active', NULLIF($3, ''))`, id, system, active)
	}
	generation := func(id, scopeID, status string) {
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		    VALUES ($1, $2, 'scheduled', now(), now(), $3)`, id, scopeID, status)
	}
	item := func(id, scopeID, genID, domain, status string) {
		exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
		    VALUES ($1, $2, $3, 'reducer', $4, $5, '{}'::jsonb, now(), now())`, id, scopeID, genID, domain, status)
	}
	scope("git:topo-a", "git", "topo-a-g1")
	generation("topo-a-g0", "git:topo-a", "superseded")
	generation("topo-a-g1", "git:topo-a", "active")
	scope("aws:topo-b", "aws", "topo-b-g1")
	generation("topo-b-g1", "aws:topo-b", "active")
	item("w-wl", "git:topo-a", "topo-a-g1", "workload_materialization", "succeeded")
	item("w-dns", "aws:topo-b", "topo-b-g1", "dns_record_materialization", "succeeded")
	item("w-other", "git:topo-a", "topo-a-g1", "deployable_unit_correlation", "succeeded")
	item("w-stale-gen", "git:topo-a", "topo-a-g0", "aws_resource_materialization", "succeeded")
	item("w-pending", "aws:topo-b", "topo-b-g1", "aws_resource_materialization", "pending")
	item("w-topology", "aws:topo-b", "topo-b-g1", "kubernetes_topology_materialization", "succeeded")

	store := NewFactStore(SQLDB{DB: sqlDB})
	// A seeded workload_materialization row never claimed has a NULL
	// last_attempt_at, so its run marker renders empty.
	wantTokens := []string{
		"dns_record_materialization:aws:topo-b:topo-b-g1",
		"repository:git:topo-a:topo-a-g1",
		"workload_materialization:git:topo-a:topo-a-g1:",
	}
	sort.Strings(wantTokens)
	sum := sha256.Sum256([]byte(strings.Join(wantTokens, "|")))
	epoch, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v", err)
	}
	if epoch.EpochCount != 3 || epoch.EpochFingerprint != hex.EncodeToString(sum[:]) || epoch.EpochMaxObservedAt != nil {
		t.Fatalf("epoch = %+v, want count 3, fingerprint over %v, nil max", epoch, wantTokens)
	}

	exec(`INSERT INTO container_identity_reopen_epochs (work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
	    logic_version, claimed_at, recorded_at) VALUES ('w-topology', $1, NULL, $2, $3, now(), now())`,
		epoch.EpochCount, epoch.EpochFingerprint, reducercontract.KubernetesTopologyMaterializationLogicVersion)
	changed := func() bool {
		t.Helper()
		var verdict bool
		if err := sqlDB.QueryRowContext(ctx, `SELECT input_changed FROM (`+listKubernetesTopologyReopenCandidatesQuery+`) AS l
		    WHERE work_item_id = 'w-topology'`, "kubernetes_topology_materialization").Scan(&verdict); err != nil {
			t.Fatalf("topology reopen listing: %v", err)
		}
		return verdict
	}
	if changed() {
		t.Fatal("recorded epoch reads as changed on a quiet fleet")
	}
	exec(`UPDATE fact_work_items SET updated_at = now() + interval '1 hour', reopened_at = now(), attempt_count = attempt_count + 1
	    WHERE work_item_id IN ('w-wl', 'w-dns')`)
	if changed() {
		t.Fatal("same-generation timestamp and attempt churn without a claim moved the topology epoch")
	}
	// replay runs the production replay sequence on one item: the maintenance
	// reopen set clause (attempt_count = 0), a claim that stamps
	// last_attempt_at and sets attempt_count = 1, then the ack. attempt_count
	// lands on the same value it started with, so only the claim stamp can
	// tell the two runs apart.
	replay := func(workItemID string, claimedAt time.Time) {
		t.Helper()
		exec(`UPDATE fact_work_items SET `+ReopenSucceededReducerSetClause(telemetry.RequeueReasonMaintenanceReopen)+`
		    WHERE work_item_id = $2`, claimedAt.Add(-time.Minute), workItemID)
		exec(`UPDATE fact_work_items SET status = 'running', attempt_count = attempt_count + 1, last_attempt_at = $2::timestamptz,
		    lease_owner = 'proof', claim_until = $2::timestamptz + interval '1 minute', updated_at = $2 WHERE work_item_id = $1`,
			workItemID, claimedAt)
		exec(`UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, updated_at = $2
		    WHERE work_item_id = $1`, workItemID, claimedAt.Add(time.Second))
	}
	rerecord := func() {
		t.Helper()
		current, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
		if err != nil {
			t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v", err)
		}
		exec(`UPDATE container_identity_reopen_epochs SET epoch_count = $1, epoch_fingerprint = $2 WHERE work_item_id = 'w-topology'`,
			current.EpochCount, current.EpochFingerprint)
		if changed() {
			t.Fatal("re-recorded epoch reads as changed")
		}
	}
	base := time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)
	replay("w-wl", base)
	if !changed() {
		t.Fatal("a same-generation workload_materialization replay did not move the topology epoch")
	}
	rerecord()
	replay("w-wl", base.Add(time.Hour))
	if !changed() {
		t.Fatal("a second same-generation workload_materialization replay did not move the topology epoch")
	}
	rerecord()
	// The other producers' output is a function of their generation: a
	// same-generation replay of one does not move the epoch.
	replay("w-dns", base.Add(2*time.Hour))
	if changed() {
		t.Fatal("a same-generation dns_record_materialization replay moved the topology epoch")
	}
	item("w-ec2", "aws:topo-b", "topo-b-g1", "ec2_instance_node_materialization", "succeeded")
	if !changed() {
		t.Fatal("a new succeeded bridge producer did not move the topology epoch")
	}

	// Fleet-scale plan: 2,000 active scopes, 12 reducer domains each.
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	    observed_at, ingested_at, status, active_generation_id)
	    SELECT 'plan-' || s, 'repository', CASE WHEN s % 2 = 0 THEN 'git' ELSE 'aws' END, 'k-' || s, 'x', 'p',
	           now(), now(), 'active', 'plan-g-' || s
	    FROM generate_series(1, 2000) AS s`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	    SELECT 'plan-g-' || s, 'plan-' || s, 'scheduled', now(), now(), 'active' FROM generate_series(1, 2000) AS s`)
	exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
	    SELECT 'plan-wi-' || s || '-' || d, 'plan-' || s, 'plan-g-' || s, 'reducer',
	           (ARRAY['aws_resource_materialization','ec2_instance_node_materialization','dns_record_materialization',
	                  'workload_materialization','deployable_unit_correlation','service_catalog_correlation',
	                  'container_image_identity','code_call_materialization','semantic_entity_materialization',
	                  'sql_relationship_materialization','inheritance_materialization','deployment_mapping'])[d],
	           'succeeded', '{}'::jsonb, now(), now()
	    FROM generate_series(1, 2000) AS s CROSS JOIN generate_series(1, 12) AS d`)
	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_work_items`)
	plan := explainIdentityEpochProbePlan(ctx, t, sqlDB, probeKubernetesTopologyReopenEpochQuery)
	var docs []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(plan.raw), &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode topology probe plan: %v", err)
	}
	var workItemIndex string
	seqScanOnWorkItems := false
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		relation, _ := node["Relation Name"].(string)
		nodeType, _ := node["Node Type"].(string)
		if index, _ := node["Index Name"].(string); relation == "fact_work_items" && index != "" {
			workItemIndex = index
		}
		if relation == "fact_work_items" && nodeType == "Seq Scan" {
			seqScanOnWorkItems = true
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)
	t.Logf("probeKubernetesTopologyReopenEpochQuery: exec=%.3fms shared_hit=%d fact_work_items_index=%q seq_scan_fact_work_items=%t",
		plan.executionTimeMS, plan.sharedHitBlocks, workItemIndex, seqScanOnWorkItems)
	if plan.seqScanOnFacts || seqScanOnWorkItems || workItemIndex == "" {
		t.Fatalf("topology probe must read fact_work_items through an index and never touch fact_records:\n%s", plan.raw)
	}
}
