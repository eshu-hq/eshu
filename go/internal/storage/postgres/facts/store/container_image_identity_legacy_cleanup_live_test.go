// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func TestContainerImageIdentityLegacyCleanupProbeHonorsMarkerPresentRowsLive(
	t *testing.T,
) {
	db := openContainerImageIdentityAckCapabilityProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	const (
		scopeID      = "repository:5854-legacy-cleanup-probe"
		generationID = "generation:5854-legacy-cleanup-probe"
		workItemID   = "legacy-cleanup-probe-5854"
		owner        = "reducer-5854-legacy-cleanup-probe"
	)
	now := time.Date(2026, time.July, 30, 23, 30, 0, 0, time.UTC)
	seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generationID)
	seedContainerImageIdentityAckWorkItem(
		t,
		ctx,
		db,
		workItemID,
		scopeID,
		generationID,
		owner,
		now.Add(time.Minute),
		now,
	)
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeID, generationID)

	store := containerimage.NewContainerImageIdentityCutoverStore(SQLDB{DB: db})
	complete, err := store.ContainerImageIdentityLegacyCleanupComplete(
		ctx,
		scopeID,
		generationID,
	)
	if err != nil {
		t.Fatalf("probe empty completed cutover: %v", err)
	}
	if !complete {
		t.Fatal("empty completed cutover probe = false, want true")
	}

	if _, err := db.ExecContext(ctx, `
ALTER TABLE fact_records DISABLE TRIGGER USER
`); err != nil {
		t.Fatalf("disable fact guards for backfill-shape fixture: %v", err)
	}
	if _, err := db.ExecContext(
		ctx,
		containerImageIdentityAckLegacyFactInsertSQL("held-after-marker"),
		scopeID,
		generationID,
	); err != nil {
		t.Fatalf("seed marker-present held legacy row: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
ALTER TABLE fact_records ENABLE TRIGGER USER
`); err != nil {
		t.Fatalf("re-enable fact guards after backfill-shape fixture: %v", err)
	}

	complete, err = store.ContainerImageIdentityLegacyCleanupComplete(
		ctx,
		scopeID,
		generationID,
	)
	if err != nil {
		t.Fatalf("probe marker-present legacy row: %v", err)
	}
	if complete {
		t.Fatal("marker-present legacy row probe = true, want false")
	}
	if _, err := db.ExecContext(ctx, `
DELETE FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = 'reducer_container_image_identity'
  AND COALESCE(payload->>'identity_format', '') <> 'image_ref_v2'
`, scopeID, generationID); err != nil {
		t.Fatalf("remove held legacy row: %v", err)
	}
	complete, err = store.ContainerImageIdentityLegacyCleanupComplete(
		ctx,
		scopeID,
		generationID,
	)
	if err != nil {
		t.Fatalf("probe cleaned marker-present row: %v", err)
	}
	if !complete {
		t.Fatal("cleaned marker-present probe = false, want true")
	}
}

// TestListScopeContainerImageContentEntityFactsParityAndPlanLive proves on live
// PostgreSQL 18 (#12993) that ListScopeContainerImageContentEntityFacts returns
// exact parity with container_images-carrying content_entity rows across
// first-page and tail-key PK hydration (including tied observed_at timestamps)
// while anchoring on migration 418's fact_records_identity_epoch_scope_gen_idx
// with zero filtered noise rows on fact_records_code across force_generic_plan,
// warmed auto generic plans, and force_custom_plan — on both an analyzed
// generation and a freshly committed, unanalyzed generation.
func TestListScopeContainerImageContentEntityFactsParityAndPlanLive(t *testing.T) {
	db := openContainerImageIdentityAckCapabilityProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	const (
		targetScope = "git-repository-scope:repository:r_12993_target"
		freshScope  = "git-repository-scope:repository:r_12993_fresh"
		otherScope  = "git-repository-scope:repository:r_12993_other"
		targetGen   = "generation:12993:target:active"
		freshGen    = "generation:12993:fresh:active"
		otherGen    = "generation:12993:target:old"
		foreignGen  = "generation:12993:other:active"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, targetScope)
	seedContainerImageIdentityAckScope(t, ctx, db, otherScope)
	seedContainerImageIdentityAckGeneration(t, ctx, db, targetScope, targetGen)
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($1, $2, 'snapshot', NOW(), NOW(), 'superseded', '{}'::jsonb)
`, otherGen, targetScope); err != nil {
		t.Fatalf("seed superseded generation %s: %v", otherGen, err)
	}
	seedContainerImageIdentityAckGeneration(t, ctx, db, otherScope, foreignGen)

	// Seed 250 sibling scopes with 160 matching rows each (40,000 fleet-wide
	// matches observed after the target cursor) plus non-matching code rows so
	// fresh ANALYZE reflects a dense fleet where a naive cursor query would
	// flip to the non-partial 4-column index or the fleet-wide epoch index.
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
)
SELECT
    'git-repository-scope:repository:r_12993_sib_' || lpad(s::text, 3, '0'),
    'repository', 'git', 'sib-' || s, 'git', 'sib-' || s,
    NOW(), NOW(), 'active', '{}'::jsonb
FROM generate_series(1, 250) AS s;

INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
)
SELECT
    'generation:12993:sib:' || lpad(s::text, 3, '0'),
    'git-repository-scope:repository:r_12993_sib_' || lpad(s::text, 3, '0'),
    'snapshot', NOW(), NOW(), 'active', '{}'::jsonb
FROM generate_series(1, 250) AS s;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload, domain_family
)
SELECT
    'sib-' || s || '-' || i,
    'git-repository-scope:repository:r_12993_sib_' || lpad(s::text, 3, '0'),
    'generation:12993:sib:' || lpad(s::text, 3, '0'),
    'content_entity', 'sib-' || s || '-' || i,
    '1.0.0', 'git', 0, 'reported',
    'git', 'sib-' || s || '-' || i,
    TIMESTAMPTZ '2026-08-01T13:00:00Z' + (i || ' milliseconds')::interval,
    TIMESTAMPTZ '2026-08-01T13:00:00Z',
    FALSE,
    CASE WHEN i <= 160
         THEN '{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/sib:v1"]}}'::jsonb
         ELSE '{"entity_type":"Function","entity_name":"sib_fn"}'::jsonb
    END,
    'code'
FROM generate_series(1, 250) AS s, generate_series(1, 180) AS i;
`); err != nil {
		t.Fatalf("seed sibling scopes: %v", err)
	}

	baseTime := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	insertFact := func(factID, scopeID, generationID, factKind, sourceSystem string, observed time.Time, tombstone bool, payload string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload, domain_family
) VALUES (
    $1, $2, $3, $4, $1,
    '1.0.0', 'git', 0, 'reported',
    $5, $1, $6, $6,
    $7, $8::jsonb, fact_domain_family($4)
)`, factID, scopeID, generationID, factKind, sourceSystem, observed, tombstone, payload); err != nil {
			t.Fatalf("seed fact %s: %v", factID, err)
		}
	}

	// Positive rows in target scope+generation (both entity_metadata and legacy
	// metadata keys, with ce-match-1 and ce-match-2 sharing observed_at to prove
	// tie-breaking on fact_id across keyset pages).
	insertFact("ce-match-1", targetScope, targetGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/app:v1"]}}`)
	insertFact("ce-match-2", targetScope, targetGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"HelmRelease","metadata":{"container_images":["registry.example.com/worker:v2"]}}`)
	insertFact("ce-match-3", targetScope, targetGen, "content_entity", "git", baseTime.Add(time.Second), false,
		`{"entity_type":"TerraformResource","entity_metadata":{"container_images":["registry.example.com/job:v3"]}}`)

	// Negative rows that must never be returned: tombstoned, dockerfile file,
	// non-git source_system, other generation, other scope, and 10,000 ordinary
	// code content_entity rows without container_images.
	insertFact("ce-tombstone", targetScope, targetGen, "content_entity", "git", baseTime.Add(3*time.Second), true,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/deleted:v1"]}}`)
	insertFact("file-dockerfile", targetScope, targetGen, "file", "git", baseTime.Add(4*time.Second), false,
		`{"parsed_file_data":{"dockerfile_stages":[{"base_image":"alpine","base_tag":"3.20"}]}}`)
	insertFact("ce-non-git", targetScope, targetGen, "content_entity", "aws", baseTime.Add(5*time.Second), false,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/aws:v1"]}}`)
	insertFact("ce-other-gen", targetScope, otherGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/old:v1"]}}`)
	insertFact("ce-other-scope", otherScope, foreignGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/other:v1"]}}`)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload, domain_family
)
SELECT
    'ce-noise-' || lpad(i::text, 5, '0'),
    $1, $2, 'content_entity', 'ce-noise-' || i,
    '1.0.0', 'git', 0, 'reported',
    'git', 'ce-noise-' || i,
    $3::timestamptz + (i || ' microseconds')::interval,
    $3::timestamptz,
    FALSE,
    jsonb_build_object('entity_type', 'Function', 'entity_name', 'fn_' || i),
    'code'
FROM generate_series(1, 10000) AS i
`, targetScope, targetGen, baseTime.Add(10*time.Millisecond)); err != nil {
		t.Fatalf("seed 10000 noise content_entity rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("ANALYZE fact_records: %v", err)
	}

	// Seed a freshly committed scope + generation AFTER ANALYZE with 3 matches
	// and 10,000 non-matching code rows (no MCV entries yet).
	seedContainerImageIdentityAckScope(t, ctx, db, freshScope)
	seedContainerImageIdentityAckGeneration(t, ctx, db, freshScope, freshGen)
	insertFact("fresh-match-1", freshScope, freshGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/fresh:v1"]}}`)
	insertFact("fresh-match-2", freshScope, freshGen, "content_entity", "git", baseTime, false,
		`{"entity_type":"HelmRelease","metadata":{"container_images":["registry.example.com/fresh:v2"]}}`)
	insertFact("fresh-match-3", freshScope, freshGen, "content_entity", "git", baseTime.Add(time.Second), false,
		`{"entity_type":"TerraformResource","entity_metadata":{"container_images":["registry.example.com/fresh:v3"]}}`)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload, domain_family
)
SELECT
    'fresh-noise-' || lpad(i::text, 5, '0'),
    $1, $2, 'content_entity', 'fresh-noise-' || i,
    '1.0.0', 'git', 0, 'reported',
    'git', 'fresh-noise-' || i,
    $3::timestamptz + (i || ' microseconds')::interval,
    $3::timestamptz,
    FALSE,
    jsonb_build_object('entity_type', 'Function', 'entity_name', 'fresh_fn_' || i),
    'code'
FROM generate_series(1, 10000) AS i
`, freshScope, freshGen, baseTime.Add(10*time.Millisecond)); err != nil {
		t.Fatalf("seed 10000 fresh unanalyzed noise rows: %v", err)
	}

	store := NewFactStore(SQLDB{DB: db})
	assertParity := func(scopeID, gen string, wantIDs []string) {
		t.Helper()
		fullLoaded, err := store.ListScopeContainerImageContentEntityFacts(ctx, scopeID, gen)
		if err != nil {
			t.Fatalf("ListScopeContainerImageContentEntityFacts(%s) error = %v", gen, err)
		}
		var gotFull []string
		for _, env := range fullLoaded {
			gotFull = append(gotFull, env.FactID)
		}
		if !slices.Equal(gotFull, wantIDs) {
			t.Fatalf("full load(%s) fact IDs = %v, want %v", gen, gotFull, wantIDs)
		}
		pagedLoaded, err := store.listScopeContainerImageContentEntityFactsWithPageSize(ctx, scopeID, gen, 2)
		if err != nil {
			t.Fatalf("paged ListScopeContainerImageContentEntityFacts(%s) error = %v", gen, err)
		}
		var gotPaged []string
		for _, env := range pagedLoaded {
			gotPaged = append(gotPaged, env.FactID)
		}
		if !slices.Equal(gotPaged, wantIDs) {
			t.Fatalf("paged load(%s) fact IDs = %v, want %v", gen, gotPaged, wantIDs)
		}
	}
	assertParity(targetScope, targetGen, []string{"ce-match-1", "ce-match-2", "ce-match-3"})
	assertParity(freshScope, freshGen, []string{"fresh-match-1", "fresh-match-2", "fresh-match-3"})

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn for EXPLAIN: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `PREPARE cii_scope_ce_first(text, text, int) AS `+activefacts.ListScopeContainerImageContentEntityFactsFirstPageQuery); err != nil {
		t.Fatalf("PREPARE first: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE cii_scope_ce_first`) }()
	if _, err := conn.ExecContext(ctx, `PREPARE cii_scope_ce_tail(text, text, timestamptz, text) AS `+activefacts.ListScopeContainerImageContentEntityTailKeysQuery); err != nil {
		t.Fatalf("PREPARE tail: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE cii_scope_ce_tail`) }()

	verifyGenPlans := func(genLabel, scopeID, genID, firstFactID string) {
		t.Helper()
		execFirst500 := fmt.Sprintf(`EXECUTE cii_scope_ce_first('%s', '%s', 500)`, scopeID, genID)
		execFirst2 := fmt.Sprintf(`EXECUTE cii_scope_ce_first('%s', '%s', 2)`, scopeID, genID)
		execTail := fmt.Sprintf(`EXECUTE cii_scope_ce_tail('%s', '%s', '%s', '%s')`,
			scopeID, genID, baseTime.Format(time.RFC3339), firstFactID)

		for _, mode := range []string{"force_generic_plan", "force_custom_plan"} {
			if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = `+mode); err != nil {
				t.Fatalf("set %s: %v", mode, err)
			}
			assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/"+mode+"/first_500", execFirst500)
			assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/"+mode+"/first_2", execFirst2)
			assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/"+mode+"/tail_keys", execTail)
		}

		if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = auto`); err != nil {
			t.Fatalf("set auto: %v", err)
		}
		for range 6 {
			for _, q := range []string{execFirst500, execTail} {
				rows, err := conn.QueryContext(ctx, q)
				if err != nil {
					t.Fatalf("warm auto %s: %v", genLabel, err)
				}
				for rows.Next() {
				}
				if err := rows.Close(); err != nil {
					t.Fatalf("close warm auto %s: %v", genLabel, err)
				}
			}
		}
		assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/auto/first_500", execFirst500)
		assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/auto/first_2", execFirst2)
		assertScopeContainerImageContentEntityPlan(t, ctx, conn, genLabel+"/auto/tail_keys", execTail)
	}

	verifyGenPlans("analyzed", targetScope, targetGen, "ce-match-1")
	verifyGenPlans("fresh_unanalyzed", freshScope, freshGen, "fresh-match-1")

	for _, stmtName := range []string{"cii_scope_ce_first", "cii_scope_ce_tail"} {
		var genericPlans int64
		if err := conn.QueryRowContext(ctx, `SELECT generic_plans FROM pg_prepared_statements WHERE name = $1`, stmtName).Scan(&genericPlans); err != nil {
			t.Fatalf("probe pg_prepared_statements(%s): %v", stmtName, err)
		}
		if genericPlans == 0 {
			t.Fatalf("prepared statement %s never exercised a generic plan under auto mode (generic_plans = 0)", stmtName)
		}
	}

	// Verify pre-524 backfill parity: unpartitioned rows with domain_family IS NULL
	// must match ListFactsByKind across both first-page and tail-hydrate paths.
	t.Run("null_domain_family_parity", func(t *testing.T) {
		nullDB := postgresproof.OpenIsolatedSchema(t, strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN")), "cii_null_df", setupCoreReaderUnpartitionedNullableSchema)
		nullScope, nullGen := "git-repository-scope:repository:r_12993_null_df", "generation:12993:null_df"
		if _, err := nullDB.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status) VALUES ($1,'repository','git',$1,'git',$1,$2,$2,'active')`, nullScope, baseTime); err != nil {
			t.Fatalf("seed null_df scope: %v", err)
		}
		if _, err := nullDB.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ($1,$2,'snapshot',$3,$3,'active')`, nullGen, nullScope, baseTime); err != nil {
			t.Fatalf("seed null_df gen: %v", err)
		}
		insertNullRow := func(id string, family sql.NullString, obs time.Time, tomb bool, payload string) {
			if _, err := nullDB.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ($1,$2,$3,'content_entity',$4,$1,'git',$1,$5,$5,$6,$7::jsonb)`,
				id, nullScope, nullGen, family, obs, tomb, payload); err != nil {
				t.Fatalf("seed null_df %s: %v", id, err)
			}
		}
		var nilFam sql.NullString
		codeFam := sql.NullString{String: "code", Valid: true}
		insertNullRow("null-1", nilFam, baseTime, false, `{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/n:1"]}}`)
		insertNullRow("null-2", nilFam, baseTime, false, `{"entity_type":"HelmRelease","metadata":{"container_images":["registry.example.com/n:2"]}}`)
		insertNullRow("null-3", nilFam, baseTime.Add(time.Second), false, `{"entity_type":"TerraformResource","entity_metadata":{"container_images":["registry.example.com/n:3"]}}`)
		insertNullRow("code-4", codeFam, baseTime.Add(2*time.Second), false, `{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/c:4"]}}`)
		insertNullRow("null-noise", nilFam, baseTime.Add(3*time.Second), false, `{"entity_type":"Function","entity_name":"noop"}`)
		insertNullRow("null-tomb", nilFam, baseTime.Add(4*time.Second), true, `{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/t:1"]}}`)

		nullStore := NewFactStore(SQLDB{DB: nullDB})
		want := []string{"null-1", "null-2", "null-3", "code-4"}
		for _, sz := range []int{pgshared.ListFactsByKindPageSize, 2} {
			loaded, err := nullStore.listScopeContainerImageContentEntityFactsWithPageSize(ctx, nullScope, nullGen, sz)
			if err != nil {
				t.Fatalf("null_df pageSize=%d error = %v", sz, err)
			}
			var got []string
			for _, env := range loaded {
				got = append(got, env.FactID)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("null_df pageSize=%d ids = %v, want %v", sz, got, want)
			}
		}
	})
}

type scopeContainerImagePlanNode struct {
	NodeType            string                        `json:"Node Type"`
	RelationName        string                        `json:"Relation Name"`
	IndexName           string                        `json:"Index Name"`
	SharedHitBlocks     int64                         `json:"Shared Hit Blocks"`
	SharedReadBlocks    int64                         `json:"Shared Read Blocks"`
	RowsRemovedByFilter int64                         `json:"Rows Removed by Filter"`
	Plans               []scopeContainerImagePlanNode `json:"Plans"`
}

func assertScopeContainerImageContentEntityPlan(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	label string,
	executeSQL string,
) {
	t.Helper()
	var raw string
	if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+executeSQL).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN: %v", label, err)
	}
	if !strings.Contains(raw, "fact_records_identity_epoch_scope_gen_idx") {
		t.Fatalf("%s: expected fact_records_identity_epoch_scope_gen_idx, got:\n%s", label, raw)
	}
	for _, forbidden := range []string{
		"fact_records_scope_id_generation_id_obser",
		"fact_records_identity_epoch_idx_v2",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("%s: unexpected %q in plan:\n%s", label, forbidden, raw)
		}
	}
	var root []struct {
		Plan scopeContainerImagePlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &root); err != nil || len(root) == 0 {
		t.Fatalf("%s: unmarshal JSON plan: %v", label, err)
	}
	totalBuffers := root[0].Plan.SharedHitBlocks + root[0].Plan.SharedReadBlocks
	if totalBuffers > 50 {
		t.Fatalf("%s: shared buffers = %d, want <= 50 (non-partial scan regression):\n%s", label, totalBuffers, raw)
	}
	var sawCodeScan bool
	var walk func(n scopeContainerImagePlanNode)
	walk = func(n scopeContainerImagePlanNode) {
		if n.NodeType == "Seq Scan" {
			t.Fatalf("%s: forbidden Seq Scan in plan:\n%s", label, raw)
		}
		if n.RelationName == "fact_records_code" {
			sawCodeScan = true
			if !strings.HasPrefix(n.IndexName, "fact_records_identity_epoch_scope_gen_idx") {
				t.Fatalf("%s: fact_records_code scanned via %q, want fact_records_identity_epoch_scope_gen_idx*:\n%s", label, n.IndexName, raw)
			}
			if n.RowsRemovedByFilter > 0 {
				t.Fatalf("%s: rows removed by filter on fact_records_code = %d, want 0:\n%s", label, n.RowsRemovedByFilter, raw)
			}
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(root[0].Plan)
	if !sawCodeScan {
		t.Fatalf("%s: plan never scanned fact_records_code:\n%s", label, raw)
	}
}
