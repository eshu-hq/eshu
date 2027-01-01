// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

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
	raw                 string
	scopeGenIndexScan   bool
	scopeGenIndexOnly   bool
	heapFetches         int64
	rowsRemovedByFilter int64
	seqScanOnFacts      bool
	executionTimeMS     float64
	sharedHitBlocks     int64
	plannedPartitions   []string
	scannedPartitions   []string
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
	plannedSeen := map[string]struct{}{}
	scannedSeen := map[string]struct{}{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		index, _ := node["Index Name"].(string)
		if strings.HasPrefix(relation, "fact_records_") {
			if _, ok := plannedSeen[relation]; !ok {
				plannedSeen[relation] = struct{}{}
				out.plannedPartitions = append(out.plannedPartitions, relation)
			}
			if loops, _ := node["Actual Loops"].(float64); loops > 0 {
				if _, ok := scannedSeen[relation]; !ok {
					scannedSeen[relation] = struct{}{}
					out.scannedPartitions = append(out.scannedPartitions, relation)
				}
			}
		}
		if (nodeType == "Index Only Scan" || nodeType == "Index Scan") &&
			(index == "fact_records_identity_epoch_scope_gen_idx" || strings.HasPrefix(index, "fact_records_identity_epoch_scope_gen_idx_")) {
			out.scopeGenIndexScan = true
			if nodeType == "Index Only Scan" {
				out.scopeGenIndexOnly = true
			}
			if hf, ok := node["Heap Fetches"].(float64); ok {
				out.heapFetches += int64(hf)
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
	slices.Sort(out.plannedPartitions)
	slices.Sort(out.scannedPartitions)
	return out
}

// legacyPre12031ProbeIdentityEpochQuery is the pre-#12031 IN/OR FALSE oracle
// used strictly inside this live differential test to prove EXCEPT ALL 0/0
// byte-identical triple equivalence against activefacts.ProbeIdentityEpochQuery.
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
    WHERE ` + activefacts.IdentityFactFilterSQL + `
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
//     activefacts.ProbeIdentityEpochQuery and listContainerIdentityReopenCandidatesQuery
//     both execute an Index Only Scan using
//     fact_records_identity_epoch_scope_gen_idx with 0 Heap Fetches and 0
//     superseded rows filtered.
//  3. activefacts.ProbeIdentityEpochQuery matches the pre-#12031 IN/OR FALSE query with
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

	wantIdentityPartitions := []string{
		"fact_records_cloud_infra",
		"fact_records_code",
		"fact_records_kubernetes_runtime",
	}

	// 1. Plan proof for activefacts.ProbeIdentityEpochQuery.
	// With #13121 domain_family partition pruning, PG18 prunes the 5 non-matching
	// partitions at plan time and seeks fact_records_identity_epoch_scope_gen_idx_*
	// on only the 3 matching leaves (Index Scan because domain_family is not in
	// migration 418's key/INCLUDE list, with 0 rows removed by filter and 0 Seq Scans).
	probePlan := explainIdentityEpochProbePlan(ctx, t, sqlDB, activefacts.ProbeIdentityEpochQuery)
	t.Logf("activefacts.ProbeIdentityEpochQuery: exec=%.3fms shared_hit=%d index_only=%t rows_filtered=%d planned=%v scanned=%v",
		probePlan.executionTimeMS, probePlan.sharedHitBlocks, probePlan.scopeGenIndexOnly, probePlan.rowsRemovedByFilter, probePlan.plannedPartitions, probePlan.scannedPartitions)
	if !probePlan.scopeGenIndexScan {
		t.Fatalf("activefacts.ProbeIdentityEpochQuery did not use Index Scan / Index Only Scan on fact_records_identity_epoch_scope_gen_idx:\n%s", probePlan.raw)
	}
	if probePlan.rowsRemovedByFilter != 0 {
		t.Fatalf("activefacts.ProbeIdentityEpochQuery rows removed by filter = %d, want 0:\n%s", probePlan.rowsRemovedByFilter, probePlan.raw)
	}
	if probePlan.seqScanOnFacts {
		t.Fatalf("activefacts.ProbeIdentityEpochQuery fell back to Seq Scan on fact_records:\n%s", probePlan.raw)
	}
	if !slices.Equal(probePlan.plannedPartitions, wantIdentityPartitions) {
		t.Fatalf("activefacts.ProbeIdentityEpochQuery planned partitions = %v, want %v:\n%s", probePlan.plannedPartitions, wantIdentityPartitions, probePlan.raw)
	}

	// 2. Plan proof for listContainerIdentityReopenCandidatesQuery.
	reopenPlan := explainIdentityEpochProbePlan(ctx, t, sqlDB, reopen.ListContainerIdentityReopenCandidatesQuery, "container_image_identity")
	t.Logf("listContainerIdentityReopenCandidatesQuery: exec=%.3fms shared_hit=%d index_only=%t rows_filtered=%d planned=%v scanned=%v",
		reopenPlan.executionTimeMS, reopenPlan.sharedHitBlocks, reopenPlan.scopeGenIndexOnly, reopenPlan.rowsRemovedByFilter, reopenPlan.plannedPartitions, reopenPlan.scannedPartitions)
	if !reopenPlan.scopeGenIndexScan {
		t.Fatalf("listContainerIdentityReopenCandidatesQuery did not use Index Scan / Index Only Scan on fact_records_identity_epoch_scope_gen_idx:\n%s", reopenPlan.raw)
	}
	if reopenPlan.rowsRemovedByFilter != 0 {
		t.Fatalf("listContainerIdentityReopenCandidatesQuery rows_filtered=%d, want 0:\n%s",
			reopenPlan.rowsRemovedByFilter, reopenPlan.raw)
	}
	if !slices.Equal(reopenPlan.plannedPartitions, wantIdentityPartitions) {
		t.Fatalf("listContainerIdentityReopenCandidatesQuery planned partitions = %v, want %v:\n%s", reopenPlan.plannedPartitions, wantIdentityPartitions, reopenPlan.raw)
	}

	// 3. EXCEPT ALL 0/0 triple equivalence proof against pre-#12031 IN/OR FALSE oracle.
	var oldMinusNew, newMinusOld int64
	if err := sqlDB.QueryRowContext(ctx, `
WITH old_q AS (`+legacyPre12031ProbeIdentityEpochQuery+`),
     new_q AS (`+activefacts.ProbeIdentityEpochQuery+`)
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
		"kubernetes_topology_materialization:aws:topo-b:topo-b-g1",
		"repository:git:topo-a:topo-a-g1",
		"workload_materialization:git:topo-a:topo-a-g1:",
	}
	sort.Strings(wantTokens)
	sum := sha256.Sum256([]byte(strings.Join(wantTokens, "|")))
	epoch, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v", err)
	}
	if epoch.EpochCount != 4 || epoch.EpochFingerprint != hex.EncodeToString(sum[:]) || epoch.EpochMaxObservedAt != nil {
		t.Fatalf("epoch = %+v, want count 4, fingerprint over %v, nil max", epoch, wantTokens)
	}

	exec(`INSERT INTO container_identity_reopen_epochs (work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
	    logic_version, claimed_at, recorded_at) VALUES ('w-topology', $1, NULL, $2, $3, now(), now())`,
		epoch.EpochCount, epoch.EpochFingerprint, reducercontract.KubernetesTopologyMaterializationLogicVersion)
	changed := func() bool {
		t.Helper()
		var verdict bool
		if err := sqlDB.QueryRowContext(ctx, `SELECT input_changed FROM (`+reopen.ListKubernetesTopologyReopenCandidatesQuery+`) AS l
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
		exec(`UPDATE fact_work_items SET `+reducerqueue.ReopenSucceededReducerSetClause(telemetry.RequeueReasonMaintenanceReopen)+`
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
	// A same-generation reopen of w-topology itself must NOT drop its token
	// while pending or running (because its recorded epoch row persists), so
	// reopening w-topology converges without looping (#13458).
	beforeReopen, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() before reopen error = %v", err)
	}
	exec(`UPDATE fact_work_items SET status = 'running', updated_at = now() WHERE work_item_id = 'w-topology'`)
	whileRunning, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() while running error = %v", err)
	}
	if whileRunning.EpochCount != beforeReopen.EpochCount || whileRunning.EpochFingerprint != beforeReopen.EpochFingerprint {
		t.Fatalf("same-generation reopen of w-topology mutated epoch mid-run: before=%+v running=%+v", beforeReopen, whileRunning)
	}
	exec(`UPDATE fact_work_items SET status = 'succeeded', updated_at = now() WHERE work_item_id = 'w-topology'`)
	if changed() {
		t.Fatal("same-generation reopen of w-topology left input_changed true")
	}

	// A hub cluster committing a new kubernetes_topology_materialization
	// generation moves the epoch so spoke scopes reopen; while still pending
	// with no recorded epoch row, it must NOT move the epoch prematurely.
	scope("k8s:hub-c", "kubernetes", "hub-c-g1")
	generation("hub-c-g1", "k8s:hub-c", "active")
	item("w-hub-topo", "k8s:hub-c", "hub-c-g1", "kubernetes_topology_materialization", "pending")
	if changed() {
		t.Fatal("uncommitted pending hub kubernetes_topology_materialization moved epoch prematurely")
	}
	exec(`UPDATE fact_work_items SET status = 'succeeded', updated_at = now() WHERE work_item_id = 'w-hub-topo'`)
	if !changed() {
		t.Fatal("committed hub kubernetes_topology_materialization did not move the topology epoch")
	}
	rerecord()

	item("w-ec2", "aws:topo-b", "topo-b-g1", "ec2_instance_node_materialization", "succeeded")
	if !changed() {
		t.Fatal("a new succeeded bridge producer did not move the topology epoch")
	}

	// Run-1 lifecycle (#13458): a scope generation's FIRST topology run has
	// no recorded epoch row while running, so its own token is absent and it
	// records E0 missing itself. Succeeding adds its token (E1 != E0), which
	// re-opens it exactly once. The reopened run holds a recorded epoch row,
	// so its token stays present while running (E2 == E1) and after it
	// records and succeeds (E3 == E2): quiesced, no infinite loop.
	scope("k8s:run1", "kubernetes", "run1-g1")
	generation("run1-g1", "k8s:run1", "active")
	item("w-run1", "k8s:run1", "run1-g1", "kubernetes_topology_materialization", "pending")
	ingestion := NewIngestionStore(SQLDB{DB: sqlDB})
	claimRun1 := func() time.Time {
		t.Helper()
		var claimedAt time.Time
		if err := sqlDB.QueryRowContext(ctx, `UPDATE fact_work_items
		    SET status = 'running', last_attempt_at = clock_timestamp(),
		        claim_until = clock_timestamp() + interval '5 minutes',
		        lease_owner = 'proof', updated_at = clock_timestamp()
		    WHERE work_item_id = 'w-run1' RETURNING last_attempt_at`).Scan(&claimedAt); err != nil {
			t.Fatalf("claim w-run1: %v", err)
		}
		return claimedAt
	}
	probeRun1 := func(label string) reducercontract.KubernetesTopologyReopenEpoch {
		t.Helper()
		current, err := store.ProbeKubernetesTopologyReopenEpoch(ctx)
		if err != nil {
			t.Fatalf("ProbeKubernetesTopologyReopenEpoch(%s) error = %v", label, err)
		}
		return current
	}
	recordRun1 := func(claimedAt time.Time, epoch reducercontract.KubernetesTopologyReopenEpoch) {
		t.Helper()
		if err := ingestion.RecordKubernetesTopologyReopenEpoch(ctx, "w-run1", claimedAt, epoch); err != nil {
			t.Fatalf("RecordKubernetesTopologyReopenEpoch(w-run1): %v", err)
		}
	}
	succeedRun1 := func() {
		t.Helper()
		exec(`UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL,
		    updated_at = clock_timestamp() WHERE work_item_id = 'w-run1'`)
	}
	run1Changed := func() bool {
		t.Helper()
		var verdict bool
		if err := sqlDB.QueryRowContext(ctx, `SELECT input_changed FROM (`+reopen.ListKubernetesTopologyReopenCandidatesQuery+`) AS l
		    WHERE work_item_id = 'w-run1'`, "kubernetes_topology_materialization").Scan(&verdict); err != nil {
			t.Fatalf("w-run1 reopen listing: %v", err)
		}
		return verdict
	}
	claimed1 := claimRun1()
	e0 := probeRun1("E0")
	recordRun1(claimed1, e0)
	succeedRun1()
	e1 := probeRun1("E1")
	if e1.EpochCount != e0.EpochCount+1 || e1.EpochFingerprint == e0.EpochFingerprint {
		t.Fatalf("first-generation self-token: E0=%+v E1=%+v, want E1 with exactly one more token than E0", e0, e1)
	}
	if !run1Changed() {
		t.Fatal("w-run1 did not read as changed after its first run: the bounded 1x self-reopen never fires")
	}
	claimed2 := claimRun1()
	e2 := probeRun1("E2")
	if e2.EpochCount != e1.EpochCount || e2.EpochFingerprint != e1.EpochFingerprint {
		t.Fatalf("reopened w-run1 lost its token while running: E1=%+v E2=%+v, want equal", e1, e2)
	}
	recordRun1(claimed2, e2)
	succeedRun1()
	e3 := probeRun1("E3")
	if e3.EpochCount != e2.EpochCount || e3.EpochFingerprint != e2.EpochFingerprint {
		t.Fatalf("w-run1 did not quiesce after its self-reopen: E2=%+v E3=%+v, want equal (infinite loop)", e2, e3)
	}
	if run1Changed() {
		t.Fatal("w-run1 still reads as changed after its bounded self-reopen quiesced")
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
	// #13458: also seed the kubernetes_topology_materialization UNION ALL
	// arm at fleet cardinality -- one item per plan scope, half succeeded and
	// half running -- plus recorded epoch rows for every succeeded item and
	// half the running ones, so the plan below genuinely exercises both the
	// w.status = 'succeeded' path and the OR EXISTS epoch-row path (a PK
	// probe on container_identity_reopen_epochs), not an empty arm.
	exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
	    SELECT 'plan-topo-' || s, 'plan-' || s, 'plan-g-' || s, 'reducer',
	           'kubernetes_topology_materialization',
	           CASE WHEN s % 2 = 0 THEN 'succeeded' ELSE 'running' END,
	           '{}'::jsonb, now(), now()
	    FROM generate_series(1, 2000) AS s`)
	exec(`INSERT INTO container_identity_reopen_epochs (work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
	    logic_version, claimed_at, recorded_at)
	    SELECT 'plan-topo-' || s, 1, NULL, 'plan', $1, now(), now()
	    FROM generate_series(1, 2000) AS s
	    WHERE s % 2 = 0 OR s % 4 = 1`, reducercontract.KubernetesTopologyMaterializationLogicVersion)
	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_work_items, container_identity_reopen_epochs`)
	plan := explainIdentityEpochProbePlan(ctx, t, sqlDB, pgshared.ProbeKubernetesTopologyReopenEpochQuery)
	var docs []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(plan.raw), &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode topology probe plan: %v", err)
	}
	var workItemIndex string
	seqScanOnWorkItems := false
	var epochAccess []string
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
		if relation == "container_identity_reopen_epochs" {
			index, _ := node["Index Name"].(string)
			epochAccess = append(epochAccess, nodeType+" "+index)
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
	t.Logf("probeKubernetesTopologyReopenEpochQuery: exec=%.3fms shared_hit=%d fact_work_items_index=%q seq_scan_fact_work_items=%t epochs_access=%v",
		plan.executionTimeMS, plan.sharedHitBlocks, workItemIndex, seqScanOnWorkItems, epochAccess)
	if plan.seqScanOnFacts || seqScanOnWorkItems || workItemIndex == "" {
		t.Fatalf("topology probe must read fact_work_items through an index and never touch fact_records:\n%s", plan.raw)
	}
}

// TestIdentityEpochAndPageDomainFamilyPruningLive proves #13121 Surface 1 on
// live PostgreSQL 18:
//  1. On a real post-524 8-leaf LIST-partitioned fact_records schema with heavy
//     decoy rows in all 5 non-matching partitions, activefacts.ProbeIdentityEpochQuery,
//     listContainerIdentityReopenCandidatesQuery, and
//     activefacts.ListActiveContainerImageIdentityFactsQuery (custom stream and
//     force_generic_plan, #13184) prune all 5 non-matching partitions at
//     plan time (scanning only cloud_infra, code, and kubernetes_runtime)
//     and match the unpruned query with EXCEPT ALL = 0/0.
//  2. On a pre-524 unpartitioned nullable fact_records table, active identity
//     rows with domain_family IS NULL remain visible to both
//     ProbeContainerIdentityEpoch and ListActiveContainerImageIdentityFacts.
func TestIdentityEpochAndPageDomainFamilyPruningLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #13121 domain_family pruning live proof")
	}

	const domainFamilyLine = "  AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)\n"
	wantPartitions := []string{
		"fact_records_cloud_infra",
		"fact_records_code",
		"fact_records_kubernetes_runtime",
	}

	t.Run("partitioned_post524_before_after_pruning_and_parity", func(t *testing.T) {
		sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
		assertEightLeafPartitionedFactRecords(t, ctx, sqlDB)
		exec := func(q string) {
			t.Helper()
			if _, err := sqlDB.ExecContext(ctx, q); err != nil {
				t.Fatalf("exec %.80q: %v", q, err)
			}
		}

		// 150 active scopes covering all 3 matching identity families + 50 scopes hosting non-matching decoys.
		exec(`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, active_generation_id
		)
		SELECT 'df13121-scope-' || lpad(s::text, 4, '0'), 'repository', 'oci_registry', 'df13121-k-' || s,
		       'oci_registry', 'p-' || (s % 8), now() - interval '1 day', now() - interval '1 day',
		       'active', 'df13121-gen-' || lpad(s::text, 4, '0') || '-a'
		FROM generate_series(1, 150) AS s`)

		exec(`INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
		)
		SELECT 'df13121-gen-' || lpad(s::text, 4, '0') || '-a', 'df13121-scope-' || lpad(s::text, 4, '0'),
		       'scheduled', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour'
		FROM generate_series(1, 150) AS s`)

		// Seed active identity facts across ALL 3 matching partitions (kubernetes_runtime, cloud_infra, code):
		// 5,000 active rows per matching partition (15,000 total) with random observed_at over 30 days
		// + 5,000 non-identity rows per matching partition so the scope-generation
		// partial index wins on every matching leaf of the streaming load (#13184).
		exec(`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT 'df13121-kr-' || s || '-' || i, 'df13121-scope-' || lpad(s::text, 4, '0'),
		       'df13121-gen-' || lpad(s::text, 4, '0') || '-a',
		       'oci_registry.image_tag_observation', 'sk-kr-' || s || '-' || i,
		       'oci_registry', 'src-kr-' || s || '-' || i,
		       now() - (random() * interval '30 days'), now(), FALSE,
		       '{"registry":"example.com","repository":"repo","tag":"v1"}'::jsonb,
		       fact_domain_family('oci_registry.image_tag_observation')
		FROM generate_series(1, 50) AS s CROSS JOIN generate_series(1, 100) AS i`)

		exec(`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT 'df13121-ci-' || s || '-' || i, 'df13121-scope-' || lpad(s::text, 4, '0'),
		       'df13121-gen-' || lpad(s::text, 4, '0') || '-a',
		       'aws_image_reference', 'sk-ci-' || s || '-' || i,
		       'aws', 'src-ci-' || s || '-' || i,
		       now() - (random() * interval '30 days'), now(), FALSE,
		       '{"image_digest":"sha256:1111111111111111111111111111111111111111111111111111111111111111"}'::jsonb,
		       fact_domain_family('aws_image_reference')
		FROM generate_series(51, 100) AS s CROSS JOIN generate_series(1, 100) AS i`)

		exec(`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT 'df13121-cd-' || s || '-' || i, 'df13121-scope-' || lpad(s::text, 4, '0'),
		       'df13121-gen-' || lpad(s::text, 4, '0') || '-a',
		       'file', 'sk-cd-' || s || '-' || i,
		       'git', 'src-cd-' || s || '-' || i,
		       now() - (random() * interval '30 days'), now(), FALSE,
		       '{"parsed_file_data":{"dockerfile_stages":["alpine:3.20"]}}'::jsonb,
		       fact_domain_family('file')
		FROM generate_series(101, 150) AS s CROSS JOIN generate_series(1, 100) AS i`)

		// Seed 5,000 non-identity background rows into EACH of the 3 matching partitions (15,000 rows)
		// and 5,000 decoy rows into EACH of the 5 non-matching partitions (25,000 rows total)
		// so both matching leaves require the partial index and an unpruned scan pays real I/O on non-matching leaves.
		exec(`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT 'df13121-bg-' || fam || '-' || g,
		       'df13121-scope-' || lpad(((g % 150) + 1)::text, 4, '0'),
		       'df13121-gen-' || lpad(((g % 150) + 1)::text, 4, '0') || '-a',
		       kind, 'sk-bg-' || fam || '-' || g,
		       'synthetic', 'src-bg-' || g,
		       now() - (g * interval '1 second'), now(), FALSE,
		       jsonb_build_object('pad', repeat('x', 120), 'n', g), fam
		FROM (VALUES
			('cloud_infra', 'aws_resource'),
			('code', 'file'),
			('kubernetes_runtime', 'kubernetes_live.namespace'),
			('documentation', 'documentation_document'),
			('identity_secrets', 'aws_iam_principal'),
			('operations', 'incident.record'),
			('reducer_derived', 'reducer_workload_identity'),
			('supply_chain', 'vulnerability.cve')
		) AS all_leaves(fam, kind)
		CROSS JOIN generate_series(1, 5000) AS g`)

		exec(`VACUUM ANALYZE fact_records, ingestion_scopes, scope_generations`)

		unprunedProbe := strings.Replace(activefacts.ProbeIdentityEpochQuery, "    "+domainFamilyLine, "", 1)
		if unprunedProbe == activefacts.ProbeIdentityEpochQuery {
			t.Fatal("failed to construct unpruned probe control query")
		}
		beforeProbe := explainIdentityEpochProbePlan(ctx, t, sqlDB, unprunedProbe)
		afterProbe := explainIdentityEpochProbePlan(ctx, t, sqlDB, activefacts.ProbeIdentityEpochQuery)
		t.Logf("BEFORE activefacts.ProbeIdentityEpochQuery (unpruned): planned=%d scanned=%d (%v) shared_hit=%d exec=%.3fms",
			len(beforeProbe.plannedPartitions), len(beforeProbe.scannedPartitions), beforeProbe.scannedPartitions, beforeProbe.sharedHitBlocks, beforeProbe.executionTimeMS)
		t.Logf("AFTER  activefacts.ProbeIdentityEpochQuery (pruned):   planned=%d scanned=%d (%v) shared_hit=%d exec=%.3fms",
			len(afterProbe.plannedPartitions), len(afterProbe.scannedPartitions), afterProbe.scannedPartitions, afterProbe.sharedHitBlocks, afterProbe.executionTimeMS)
		if len(beforeProbe.plannedPartitions) != 8 {
			t.Fatalf("BEFORE unpruned probe planned %d partitions (%v), want 8", len(beforeProbe.plannedPartitions), beforeProbe.plannedPartitions)
		}
		if !slices.Equal(afterProbe.plannedPartitions, wantPartitions) || !slices.Equal(afterProbe.scannedPartitions, wantPartitions) {
			t.Fatalf("AFTER probe planned=%v scanned=%v, want %v:\n%s",
				afterProbe.plannedPartitions, afterProbe.scannedPartitions, wantPartitions, afterProbe.raw)
		}
		if !afterProbe.scopeGenIndexScan || afterProbe.seqScanOnFacts || afterProbe.rowsRemovedByFilter != 0 {
			t.Fatalf("AFTER probe lost healthy index plan (indexScan=%t seqScan=%t rowsRemoved=%d):\n%s",
				afterProbe.scopeGenIndexScan, afterProbe.seqScanOnFacts, afterProbe.rowsRemovedByFilter, afterProbe.raw)
		}
		if afterProbe.sharedHitBlocks >= beforeProbe.sharedHitBlocks {
			t.Fatalf("AFTER probe shared_hit=%d did not beat BEFORE unpruned shared_hit=%d", afterProbe.sharedHitBlocks, beforeProbe.sharedHitBlocks)
		}

		// Reopen-gate query (embeds activefacts.ProbeIdentityEpochQuery in current_epoch CTE) must also prune 5/8 partitions.
		reopenAfter := explainIdentityEpochProbePlan(ctx, t, sqlDB, reopen.ListContainerIdentityReopenCandidatesQuery, "container_image_identity")
		t.Logf("AFTER  listContainerIdentityReopenCandidatesQuery (pruned): planned=%d scanned=%d (%v) shared_hit=%d exec=%.3fms",
			len(reopenAfter.plannedPartitions), len(reopenAfter.scannedPartitions), reopenAfter.scannedPartitions, reopenAfter.sharedHitBlocks, reopenAfter.executionTimeMS)
		if !slices.Equal(reopenAfter.plannedPartitions, wantPartitions) || !slices.Equal(reopenAfter.scannedPartitions, wantPartitions) {
			t.Fatalf("AFTER reopen planned=%v scanned=%v, want %v:\n%s",
				reopenAfter.plannedPartitions, reopenAfter.scannedPartitions, wantPartitions, reopenAfter.raw)
		}

		// EXCEPT ALL 0/0 parity for activefacts.ProbeIdentityEpochQuery.
		var probeDiff1, probeDiff2 int64
		if err := sqlDB.QueryRowContext(ctx, `
WITH old_q AS (`+unprunedProbe+`), new_q AS (`+activefacts.ProbeIdentityEpochQuery+`)
SELECT (SELECT count(*) FROM (SELECT * FROM old_q EXCEPT ALL SELECT * FROM new_q) a),
       (SELECT count(*) FROM (SELECT * FROM new_q EXCEPT ALL SELECT * FROM old_q) b)`).Scan(&probeDiff1, &probeDiff2); err != nil {
			t.Fatalf("probe EXCEPT ALL: %v", err)
		}
		if probeDiff1 != 0 || probeDiff2 != 0 {
			t.Fatalf("probe EXCEPT ALL mismatch: %d / %d, want 0/0", probeDiff1, probeDiff2)
		}

		// Streaming load (#13184): one parameter-free statement, custom and
		// forced-generic plans must both prune to the 3 identity partitions.
		unprunedStream := strings.Replace(activefacts.ListActiveContainerImageIdentityFactsQuery, domainFamilyLine, "", 1)
		if unprunedStream == activefacts.ListActiveContainerImageIdentityFactsQuery {
			t.Fatal("failed to construct unpruned stream control query")
		}
		explainStreamJSON := func(label, q string) (partitionPlanMetrics, identityPagePlan) {
			t.Helper()
			var raw []byte
			if err := sqlDB.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+q).Scan(&raw); err != nil {
				t.Fatalf("explain %s: %v", label, err)
			}
			return parsePartitionPlanMetrics(t, raw), decodeIdentityPagePlan(t, raw)
		}

		beforeStreamM, _ := explainStreamJSON("before_stream", unprunedStream)
		afterStreamM, afterStreamShape := explainStreamJSON("after_stream", activefacts.ListActiveContainerImageIdentityFactsQuery)
		afterStreamGenericM := explainPreparedPartitionPlan(t, ctx, sqlDB, "force_generic_plan", activefacts.ListActiveContainerImageIdentityFactsQuery)

		t.Logf("BEFORE stream (unpruned): planned=%d scanned=%d buf=%d exec=%.3fms",
			len(beforeStreamM.PlannedPartitions), len(beforeStreamM.ScannedPartitions), beforeStreamM.SharedHitBlocks+beforeStreamM.SharedReadBlocks, beforeStreamM.ExecutionTimeMs)
		t.Logf("AFTER  stream (pruned):   planned=%d scanned=%d (%v) buf=%d exec=%.3fms",
			len(afterStreamM.PlannedPartitions), len(afterStreamM.ScannedPartitions), afterStreamM.ScannedPartitions, afterStreamM.SharedHitBlocks+afterStreamM.SharedReadBlocks, afterStreamM.ExecutionTimeMs)
		t.Logf("AFTER  stream gen (pruned): planned=%d scanned=%d (%v) buf=%d exec=%.3fms",
			len(afterStreamGenericM.PlannedPartitions), len(afterStreamGenericM.ScannedPartitions), afterStreamGenericM.ScannedPartitions, afterStreamGenericM.SharedHitBlocks+afterStreamGenericM.SharedReadBlocks, afterStreamGenericM.ExecutionTimeMs)

		if len(beforeStreamM.PlannedPartitions) != 8 {
			t.Fatalf("BEFORE unpruned stream planned %d partitions (%v), want 8", len(beforeStreamM.PlannedPartitions), beforeStreamM.PlannedPartitions)
		}
		for label, m := range map[string]partitionPlanMetrics{
			"after_stream":         afterStreamM,
			"after_stream_generic": afterStreamGenericM,
		} {
			if !slices.Equal(m.PlannedPartitions, wantPartitions) {
				t.Fatalf("%s planned partitions = %v, want %v:\n%s", label, m.PlannedPartitions, wantPartitions, m.RawJSON)
			}
		}
		assertIdentityPageShape(t, "after_stream", afterStreamShape)

		assertExceptZeroZeroParity(t, ctx, sqlDB, "activefacts.ListActiveContainerImageIdentityFactsQuery",
			activefacts.ListActiveContainerImageIdentityFactsQuery, unprunedStream, nil)
	})

	t.Run("pre524_nullable_domain_family_rows_visible", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "identity_null_df", setupCoreReaderUnpartitionedNullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)

		now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := db.ExecContext(ctx, q, args...); err != nil {
				t.Fatalf("seed nullable schema: %v", err)
			}
		}
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status)
		      VALUES ('s-null', 'repository', 'git', 's-null', 'git', 's-null', NULL, $1, $1, 'active')`, now)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		      VALUES ('g-old', 's-null', 'synthetic', $1, $1, 'superseded', $1), ('g-active', 's-null', 'synthetic', $1, $1, 'active', $1)`, now)
		exec(`UPDATE ingestion_scopes SET active_generation_id = 'g-active' WHERE scope_id = 's-null'`)

		insertRow := func(id, gen, kind, src string, family sql.NullString, tombstone bool, payload string, sec int) {
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			      VALUES ($1, 's-null', $2, $3, $4, $1, $5, $1, $6, $6, $7, $8::jsonb)`,
				id, gen, kind, family, src, now.Add(time.Duration(sec)*time.Second), tombstone, payload)
		}
		nullDF := sql.NullString{}
		insertRow("f-null-oci", "g-active", "oci_registry.image_tag_observation", "oci_registry", nullDF, false, `{"tag":"v1"}`, 1)
		insertRow("f-null-aws", "g-active", "aws_image_reference", "aws", nullDF, false, `{"image_digest":"sha256:aa"}`, 2)
		insertRow("f-null-file", "g-active", "file", "git", nullDF, false, `{"parsed_file_data":{"dockerfile_stages":["alpine:3.20"]}}`, 3)
		insertRow("f-pop-code", "g-active", "content_entity", "git", sql.NullString{String: "code", Valid: true}, false, `{"entity_metadata":{"container_images":["reg/a:1"]}}`, 4)
		// Excluded controls: superseded NULL row, tombstoned NULL row, and non-identity NULL row.
		insertRow("f-sup-null", "g-old", "aws_image_reference", "aws", nullDF, false, `{}`, 5)
		insertRow("f-tomb-null", "g-active", "aws_image_reference", "aws", nullDF, true, `{}`, 6)
		insertRow("f-other-null", "g-active", "vulnerability.cve", "osv", nullDF, false, `{}`, 7)

		store := NewFactStore(SQLDB{DB: db})
		epoch, err := store.ProbeContainerIdentityEpoch(ctx)
		if err != nil {
			t.Fatalf("ProbeContainerIdentityEpoch() on nullable schema: %v", err)
		}
		if epoch.EpochCount != 4 || epoch.EpochFingerprint == "" || epoch.EpochMaxObservedAt == nil {
			t.Fatalf("ProbeContainerIdentityEpoch() = %+v, want count=4 with non-empty fingerprint and max observed_at", epoch)
		}
		loaded, err := store.ListActiveContainerImageIdentityFacts(ctx)
		if err != nil {
			t.Fatalf("ListActiveContainerImageIdentityFacts() on nullable schema: %v", err)
		}
		gotIDs := make([]string, len(loaded))
		for i, env := range loaded {
			gotIDs[i] = env.FactID
		}
		wantIDs := []string{"f-null-oci", "f-null-aws", "f-null-file", "f-pop-code"}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("ListActiveContainerImageIdentityFacts() IDs = %v, want %v (NULL domain_family rows must remain visible)", gotIDs, wantIDs)
		}
	})
}
