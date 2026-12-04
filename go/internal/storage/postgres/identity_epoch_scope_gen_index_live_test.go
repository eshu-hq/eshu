// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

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
	scopeGenIndexOnly   bool
	heapFetches         int64
	rowsRemovedByFilter int64
	seqScanOnFacts      bool
	executionTimeMS     float64
	sharedHitBlocks     int64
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
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		index, _ := node["Index Name"].(string)
		if nodeType == "Index Only Scan" && index == "fact_records_identity_epoch_scope_gen_idx" {
			out.scopeGenIndexOnly = true
			if hf, ok := node["Heap Fetches"].(float64); ok {
				out.heapFetches += int64(hf)
			}
			if rr, ok := node["Rows Removed by Filter"].(float64); ok {
				out.rowsRemovedByFilter += int64(rr)
			}
		}
		if nodeType == "Seq Scan" && relation == "fact_records" {
			out.seqScanOnFacts = true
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
	oidsBefore := make(map[string]uint32, len(requiredIndexes))
	for _, idxName := range requiredIndexes {
		var oid uint32
		var valid, ready bool
		if err := sqlDB.QueryRowContext(ctx, `
SELECT c.oid, i.indisvalid, i.indisready
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&oid, &valid, &ready); err != nil {
			t.Fatalf("required index %s missing: %v", idxName, err)
		}
		if !valid || !ready {
			t.Fatalf("required index %s valid=%t ready=%t, want true/true", idxName, valid, ready)
		}
		oidsBefore[idxName] = oid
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
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
	)
	SELECT 'fa-' || s || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'oci_registry.image_tag_observation', 'sk-a-' || s || '-' || i,
	       'oci_registry', 'src-a-' || s || '-' || i,
	       now() - ((s * 10 + i) * interval '1 second'), now(), FALSE,
	       '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 10) AS i`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
	)
	SELECT 'fs-' || s || '-' || g || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-sup-' || lpad(g::text, 2, '0'),
	       'oci_registry.image_tag_observation', 'sk-s-' || s || '-' || g || '-' || i,
	       'oci_registry', 'src-s-' || s || '-' || g || '-' || i,
	       now() - ((g * 86400 + s * 10 + i) * interval '1 second'), now(), FALSE,
	       '{"registry":"example.com","repository":"repo","tag":"old"}'::jsonb
	FROM generate_series(1, 500) AS s
	CROSS JOIN generate_series(1, 10) AS g
	CROSS JOIN generate_series(1, 10) AS i`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
	)
	SELECT 'ft-' || s, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'oci_registry.image_tag_observation', 'sk-t-' || s,
	       'oci_registry', 'src-t-' || s,
	       now(), now(), TRUE, '{}'::jsonb
	FROM generate_series(1, 500) AS s`)

	exec(`INSERT INTO fact_records (
	    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
	    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
	)
	SELECT 'fn-' || s || '-' || i, 'scope-' || lpad(s::text, 4, '0'),
	       'gen-' || lpad(s::text, 4, '0') || '-active',
	       'file', 'sk-n-' || s || '-' || i,
	       'git', 'src-n-' || s || '-' || i,
	       now() - (i * interval '1 minute'), now(), FALSE, '{}'::jsonb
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

	// 1. Plan proof for probeIdentityEpochQuery.
	probePlan := explainIdentityEpochProbePlan(ctx, t, sqlDB, probeIdentityEpochQuery)
	t.Logf("probeIdentityEpochQuery: exec=%.3fms shared_hit=%d heap_fetches=%d rows_filtered=%d",
		probePlan.executionTimeMS, probePlan.sharedHitBlocks, probePlan.heapFetches, probePlan.rowsRemovedByFilter)
	if !probePlan.scopeGenIndexOnly {
		t.Fatalf("probeIdentityEpochQuery did not use Index Only Scan on fact_records_identity_epoch_scope_gen_idx:\n%s", probePlan.raw)
	}
	if probePlan.heapFetches != 0 {
		t.Fatalf("probeIdentityEpochQuery heap fetches = %d, want 0:\n%s", probePlan.heapFetches, probePlan.raw)
	}
	if probePlan.rowsRemovedByFilter != 0 {
		t.Fatalf("probeIdentityEpochQuery rows removed by filter = %d, want 0:\n%s", probePlan.rowsRemovedByFilter, probePlan.raw)
	}
	if probePlan.seqScanOnFacts {
		t.Fatalf("probeIdentityEpochQuery fell back to Seq Scan on fact_records:\n%s", probePlan.raw)
	}

	// 2. Plan proof for listContainerIdentityReopenCandidatesQuery.
	reopenPlan := explainIdentityEpochProbePlan(ctx, t, sqlDB, listContainerIdentityReopenCandidatesQuery, "container_image_identity")
	t.Logf("listContainerIdentityReopenCandidatesQuery: exec=%.3fms shared_hit=%d heap_fetches=%d rows_filtered=%d",
		reopenPlan.executionTimeMS, reopenPlan.sharedHitBlocks, reopenPlan.heapFetches, reopenPlan.rowsRemovedByFilter)
	if !reopenPlan.scopeGenIndexOnly {
		t.Fatalf("listContainerIdentityReopenCandidatesQuery did not use Index Only Scan on fact_records_identity_epoch_scope_gen_idx:\n%s", reopenPlan.raw)
	}
	if reopenPlan.heapFetches != 0 || reopenPlan.rowsRemovedByFilter != 0 {
		t.Fatalf("listContainerIdentityReopenCandidatesQuery heap_fetches=%d rows_filtered=%d, want 0/0:\n%s",
			reopenPlan.heapFetches, reopenPlan.rowsRemovedByFilter, reopenPlan.raw)
	}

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
