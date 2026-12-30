// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	schemadecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
)

// Frozen pre-#11082 baseline of the ownership load, copied verbatim from the
// listActivePackageOwnershipFactsQuery const (facts_active_package_ownership.go
// at fc458eb345, the drive/11082-code-import-hang base) before the split. It
// is the "before" side of the #11082 differential: the shipped statements
// must return exactly this row set on the same corpus, and its generic plan
// (kind/tombstone/cursor-OR left as a Filter with rows removed scaling per
// page) is the regression the split plus migration 327 removes.
const legacyActivePackageOwnershipFactsQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind IN (
    'package_registry.package',
    'reducer_package_ownership_correlation',
    'reducer_package_publication_correlation'
  )
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    $1::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// TestActivePackageOwnershipDriveFromFactLive proves migration 327
// (fact_records_package_ownership_active_idx) with the split first/cursor
// statements on a live Postgres against the #11082 shape: many generations
// sharing one observed_at each, plus inactive-generation target-kind rows
// interleaved in (observed_at, fact_id) order that a pre-join LIMIT would
// silently drop.
//
// It covers what the fake-based tests structurally cannot. Those pin
// statement shape; they cannot see a planner decision. The assertions that
// matter here are that the cursor statement seeks the partial index with the
// row comparison as an Index Cond under a GENERIC plan (the mode the services
// actually get through database/sql), that the full drain stays buffers
// bounded independent of corpus size, and that the drained row set is exactly
// the legacy row set including inactive-generation exclusion.
func TestActivePackageOwnershipDriveFromFactLive(t *testing.T) {
	const (
		schema    = "eshu_11082_package_ownership_live"
		indexName = "fact_records_package_ownership_active_idx"
		scopes    = 60
	)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live #11082 ownership proof")
	}
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	adminDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = adminDB.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	if _, err := adminDB.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated proof schema: %v", err)
		}
	})

	parsedDSN, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse Postgres DSN: %v", err)
	}
	query := parsedDSN.Query()
	query.Set("search_path", schema)
	parsedDSN.RawQuery = query.Encode()
	db, err := sql.Open("pgx", parsedDSN.String())
	if err != nil {
		t.Fatalf("open isolated Postgres schema: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	// The #11082 shape, scaled for CI: 60 scopes x (200 active-gen rows +
	// 200 superseded-gen rows) sharing one observed_at per scope, 20 active
	// target-kind rows per scope (1200 total), 25 inactive target-kind rows
	// per scope (1500 total) interleaved in (observed_at, fact_id) order, and
	// tombstoned file rows the partial index must skip.
	if _, err := db.ExecContext(ctx, `
CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL,
    stable_fact_key TEXT NOT NULL,
    schema_version TEXT NOT NULL DEFAULT '0.0.0',
    collector_kind TEXT NOT NULL DEFAULT 'unknown',
    fencing_token BIGINT NOT NULL DEFAULT 0,
    source_confidence TEXT NOT NULL DEFAULT 'unknown',
    source_system TEXT NOT NULL,
    source_fact_key TEXT NOT NULL,
    source_uri TEXT NULL,
    source_record_id TEXT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb
);
CREATE TABLE ingestion_scopes (
    scope_id TEXT PRIMARY KEY,
    active_generation_id TEXT NOT NULL
);
CREATE TABLE scope_generations (
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    status TEXT NOT NULL,
    PRIMARY KEY (scope_id, generation_id)
);
INSERT INTO ingestion_scopes (scope_id, active_generation_id)
SELECT 'scope-' || i, 'gen-' || i || '-active' FROM generate_series(0, 59) AS i;
INSERT INTO scope_generations (scope_id, generation_id, status)
SELECT 'scope-' || i, 'gen-' || i || '-active', 'active' FROM generate_series(0, 59) AS i
UNION ALL
SELECT 'scope-' || i, 'gen-' || i || '-sup', 'superseded' FROM generate_series(0, 59) AS i;
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, is_tombstone, payload
)
SELECT
    'fact-11082-' || lpad(s::text, 9, '0'),
    'scope-' || ((s - 1) / 400),
    CASE WHEN (s - 1) % 400 < 200 THEN 'gen-' || ((s - 1) / 400) || '-active'
         ELSE 'gen-' || ((s - 1) / 400) || '-sup' END,
    CASE
        WHEN (s - 1) % 400 < 200 AND (s - 1) % 400 < 20 THEN
            (ARRAY['package_registry.package',
                   'reducer_package_ownership_correlation',
                   'reducer_package_publication_correlation'])[((s - 1) % 400) % 3 + 1]
        WHEN (s - 1) % 400 >= 200 AND (s - 1) % 400 < 225 THEN
            (ARRAY['package_registry.package',
                   'reducer_package_ownership_correlation',
                   'reducer_package_publication_correlation'])[((s - 1) % 400) % 3 + 1]
        ELSE 'file' END,
    'key-11082-' || lpad(s::text, 9, '0'),
    'git',
    'fact-11082-' || lpad(s::text, 9, '0'),
    TIMESTAMPTZ '2026-01-01 00:00:00+00' + ((((s - 1) / 400)) || ' minutes')::interval,
    CASE WHEN (s - 1) % 400 >= 20 AND (s - 1) % 23 = 0 THEN TRUE ELSE FALSE END,
    jsonb_build_object('data', repeat('x', 800))
FROM generate_series(1, 24000) AS s;
ANALYZE fact_records;
`); err != nil {
		t.Fatalf("seed ownership fixture: %v", err)
	}

	definitions := ownershipIndexDefinitions(t)

	// First application, then an identical reapplication: CONCURRENTLY
	// IF NOT EXISTS must be a clean no-op the second time.
	for pass := 1; pass <= 2; pass++ {
		if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
			t.Fatalf("apply %s pass %d: %v", indexName, pass, err)
		}
	}
	assertKeysetIndexState(ctx, t, db, schema, indexName, true)

	// Drain through the real paging loop: this exercises statement
	// selection, cursor advance, and the short-page stop, not just one page.
	store := NewFactStore(SQLDB{DB: db})
	loaded, err := store.ListActivePackageOwnershipFacts(ctx)
	if err != nil {
		t.Fatalf("drain ownership facts: %v", err)
	}
	if got, want := len(loaded), 1200; got != want {
		t.Fatalf("drained rows = %d, want %d (inactive generations must be excluded)", got, want)
	}
	for _, e := range loaded {
		if strings.HasSuffix(e.GenerationID, "-sup") {
			t.Fatalf("drained superseded-generation row %q", e.FactID)
		}
	}
	for i := 1; i < len(loaded); i++ {
		prev, curr := loaded[i-1], loaded[i]
		if prev.ObservedAt.After(curr.ObservedAt) ||
			(prev.ObservedAt.Equal(curr.ObservedAt) && prev.FactID >= curr.FactID) {
			t.Fatalf("drain out of order at %d", i)
		}
	}

	// Differential against the frozen legacy statement, drained with the
	// same short-page-stop loop production used before the split.
	legacy := drainLegacyOwnership(t, ctx, db)
	if len(legacy) != len(loaded) {
		t.Fatalf("legacy rows = %d, shipped rows = %d, want equal", len(legacy), len(loaded))
	}
	for i := range legacy {
		shipped := ownershipTupleKey(loaded[i].ObservedAt, loaded[i].FactID, loaded[i].FactKind, loaded[i].ScopeID, loaded[i].GenerationID)
		if legacy[i] != shipped {
			t.Fatalf("row %d differs: legacy %q shipped %q", i, legacy[i], shipped)
		}
	}

	// Plans under the generic plan the services actually run.
	deep := loaded[len(loaded)/2]
	assertOwnershipPlanSeeks(t, ctx, db, indexName, "first", "", "")
	assertOwnershipPlanSeeks(t, ctx, db, indexName, "cursor",
		deep.ObservedAt.UTC().Format(time.RFC3339Nano), deep.FactID)

	// Buffers-bounded full drain: every page's shared buffers must stay
	// bounded by the matching set, never by the corpus.
	var totalBuffers int64
	totalBuffers += explainOwnershipPageBuffers(t, ctx, db, false, "", "")
	for _, c := range ownershipPageCursors(loaded) {
		totalBuffers += explainOwnershipPageBuffers(t, ctx, db, true, c[0], c[1])
	}
	t.Logf("full drain shared buffers=%d over %d pages", totalBuffers, len(loaded)/listFactsByKindPageSize+1)
	// Calibrated 2026-11-21 on disposable Postgres 18: 5080 buffers for the
	// 1200-row/3-page drain above. The 3x ceiling leaves plan-choice margin
	// while staying two orders of magnitude below a corpus-scaled scan (the
	// folded statement spent 145647 buffers on a single 500-row page of the
	// 1.2M-row deciding fixture).
	if totalBuffers > 15000 {
		t.Fatalf("full drain shared buffers=%d, want <= 15000 (corpus-scaled scan)", totalBuffers)
	}
}

// TestListScopeCodeImportFileFactsParityAndPlanLive proves on live PostgreSQL 18
// (#12994) that ListScopeCodeImportFileFacts returns exact row and ordering
// parity with ListFactsByKind(..., ["file"]) across first-page and tail-key
// chunk hydration while projecting valid payloads to repo_id, relative_path,
// optional language, parsed_file_data.imports, and (on the four manifest
// basenames) parsed_file_data.variables, and preserving malformed payloads
// verbatim.
func TestListScopeCodeImportFileFactsParityAndPlanLive(t *testing.T) {
	db := openContainerImageIdentityAckCapabilityProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	const (
		targetScope = "git-repository-scope:repository:r_12994_target"
		otherScope  = "git-repository-scope:repository:r_12994_other"
		targetGen   = "generation:12994:target:active"
		otherGen    = "generation:12994:target:old"
		foreignGen  = "generation:12994:other:active"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, targetScope)
	seedContainerImageIdentityAckScope(t, ctx, db, otherScope)
	seedContainerImageIdentityAckGeneration(t, ctx, db, targetScope, targetGen)
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($1, $2, 'snapshot', NOW(), NOW(), 'superseded', '{}'::jsonb)
`, otherGen, targetScope); err != nil {
		t.Fatalf("seed superseded generation: %v", err)
	}
	seedContainerImageIdentityAckGeneration(t, ctx, db, otherScope, foreignGen)

	baseTime := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	insertFact := func(factID, scopeID, genID, factKind string, observed time.Time, tombstone bool, payload string) {
		t.Helper()
		const q = `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES ($1, $2, $3, $4, $1, '1.0.0', 'git', 0, 'reported', 'git', $1, $5, $5, $6, $7::jsonb, fact_domain_family($4))`
		if _, err := db.ExecContext(ctx, q, factID, scopeID, genID, factKind, observed, tombstone, payload); err != nil {
			t.Fatalf("seed fact %s: %v", factID, err)
		}
	}

	hugeAST := strings.Repeat("x", 32768)
	insertFact("file-code-1", targetScope, targetGen, "file", baseTime, false, `{"repo_id":"r_12994","relative_path":"src/app.go","language":"go","extra_blob":"`+hugeAST+`","parsed_file_data":{"imports":[{"name":"github.com/acme/sdk"}],"variables":[{"name":"v"}],"functions":["`+hugeAST+`"]}}`)
	insertFact("file-manifest-1", targetScope, targetGen, "file", baseTime, false, `{"repo_id":"r_12994","relative_path":"services\\web\\Package.JSON/","language":"json","parsed_file_data":{"variables":[{"config_kind":"dependency","name":"@acme/ui"}],"functions":["`+hugeAST+`"]}}`)
	insertFact("file-manifest-ws", targetScope, targetGen, "file", baseTime.Add(500*time.Millisecond), false, "{\"repo_id\":\"r_12994\",\"relative_path\":\"pkg/package.json\\t\u00a0\",\"parsed_file_data\":{\"variables\":[{\"config_kind\":\"dependency\",\"name\":\"@acme/ws\"}]}}")
	insertFact("file-manifest-lead", targetScope, targetGen, "file", baseTime.Add(750*time.Millisecond), false, "{\"repo_id\":\"r_12994\",\"relative_path\":\"\u00a0 package.json\",\"parsed_file_data\":{\"variables\":[{\"config_kind\":\"dependency\",\"name\":\"@acme/lead\"}]}}")
	insertFact("file-empty-pfd", targetScope, targetGen, "file", baseTime.Add(time.Second), false, `{"repo_id":"r_12994","relative_path":"README.md","parsed_file_data":{}}`)
	insertFact("file-null-opts", targetScope, targetGen, "file", baseTime.Add(1500*time.Millisecond), false, `{"repo_id":"r_12994","relative_path":"src/nulls.go","language":null,"graph_id":null,"graph_kind":null,"is_dependency":null,"extra_blob":"`+hugeAST+`","parsed_file_data":{"imports":[{"name":"github.com/acme/nullopt"}]}}`)
	insertFact("file-tombstone", targetScope, targetGen, "file", baseTime.Add(2*time.Second), true, `{"repo_id":"r_12994","relative_path":"src/deleted.go","parsed_file_data":{"imports":[{"name":"example.com/old"}]}}`)
	insertFact("file-malformed-1", targetScope, targetGen, "file", baseTime.Add(3*time.Second), false, `{"relative_path":"src/broken.go","parsed_file_data":{"imports":[]},"keep_marker":"verbatim"}`)
	insertFact("file-malformed-2", targetScope, targetGen, "file", baseTime.Add(4*time.Second), false, `{"repo_id":"r_12994","relative_path":"src/badlang.go","language":123,"parsed_file_data":{}}`)
	insertFact("file-malformed-3", targetScope, targetGen, "file", baseTime.Add(5*time.Second), false, `{"repo_id":"r_12994","relative_path":"src/baddep.js","is_dependency":"yes","parsed_file_data":{"imports":[{"source":"express"}]}}`)
	insertFact("file-malformed-4", targetScope, targetGen, "file", baseTime.Add(6*time.Second), false, `{"repo_id":"r_12994","relative_path":"src/badgid.go","graph_id":5,"parsed_file_data":{}}`)
	insertFact("file-malformed-5", targetScope, targetGen, "file", baseTime.Add(7*time.Second), false, `{"repo_id":"r_12994","relative_path":"src/badgkind.go","graph_kind":true,"parsed_file_data":{}}`)
	insertFact("ce-ignored", targetScope, targetGen, "content_entity", baseTime, false, `{"entity_type":"Function"}`)
	insertFact("file-other-gen", targetScope, otherGen, "file", baseTime, false, `{"repo_id":"r_12994","relative_path":"old.go","parsed_file_data":{}}`)
	insertFact("file-other-scope", otherScope, foreignGen, "file", baseTime, false, `{"repo_id":"r_other","relative_path":"other.go","parsed_file_data":{}}`)

	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("ANALYZE fact_records: %v", err)
	}
	store := NewFactStore(SQLDB{DB: db})
	baseline, err := store.ListFactsByKind(ctx, targetScope, targetGen, []string{"file"})
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v", err)
	}
	projectedFull, err := store.ListScopeCodeImportFileFacts(ctx, targetScope, targetGen)
	if err != nil {
		t.Fatalf("ListScopeCodeImportFileFacts() error = %v", err)
	}
	projectedPaged, err := store.listScopeCodeImportFileFactsWithPageSize(ctx, targetScope, targetGen, 2)
	if err != nil {
		t.Fatalf("paged ListScopeCodeImportFileFacts() error = %v", err)
	}
	ids := func(envs []facts.Envelope) []string {
		out := make([]string, 0, len(envs))
		for _, env := range envs {
			out = append(out, env.FactID)
		}
		return out
	}
	wantIDs := []string{"file-code-1", "file-manifest-1", "file-manifest-ws", "file-manifest-lead", "file-empty-pfd", "file-null-opts", "file-tombstone", "file-malformed-1", "file-malformed-2", "file-malformed-3", "file-malformed-4", "file-malformed-5"}
	if !slices.Equal(ids(baseline), wantIDs) || !slices.Equal(ids(projectedFull), wantIDs) || !slices.Equal(ids(projectedPaged), wantIDs) {
		t.Fatalf("IDs mismatch: baseline=%v full=%v paged=%v want=%v", ids(baseline), ids(projectedFull), ids(projectedPaged), wantIDs)
	}
	for i := range baseline {
		_, baseErr := schemadecode.DecodeCodegraphFile(baseline[i])
		_, projErr := schemadecode.DecodeCodegraphFile(projectedPaged[i])
		if (baseErr == nil) != (projErr == nil) {
			t.Fatalf("DecodeCodegraphFile parity mismatch on %s: baseline=%v projected=%v", baseline[i].FactID, baseErr, projErr)
		}
	}
	byID := make(map[string]map[string]any, len(projectedPaged))
	for _, env := range projectedPaged {
		byID[env.FactID] = env.Payload
	}
	codePFD, _ := byID["file-code-1"]["parsed_file_data"].(map[string]any)
	if _, has := byID["file-code-1"]["extra_blob"]; has {
		t.Fatalf("file-code-1 retained extra_blob")
	}
	if _, has := codePFD["variables"]; has {
		t.Fatalf("file-code-1 should strip non-manifest variables")
	}
	if _, has := codePFD["functions"]; has {
		t.Fatalf("file-code-1 should strip functions AST bucket")
	}
	if _, has := codePFD["imports"]; !has {
		t.Fatalf("file-code-1 dropped imports")
	}
	for _, mID := range []string{"file-manifest-1", "file-manifest-ws", "file-manifest-lead"} {
		if mPFD, _ := byID[mID]["parsed_file_data"].(map[string]any); mPFD["variables"] == nil {
			t.Fatalf("%s dropped manifest variables", mID)
		}
	}
	if emptyPFD, ok := byID["file-empty-pfd"]["parsed_file_data"].(map[string]any); !ok || emptyPFD == nil {
		t.Fatalf("file-empty-pfd parsed_file_data = %#v, want non-nil map", byID["file-empty-pfd"]["parsed_file_data"])
	}
	if _, has := byID["file-null-opts"]["extra_blob"]; has {
		t.Fatalf("file-null-opts with JSON-null optional fields skipped projection and retained extra_blob")
	}
	if byID["file-malformed-1"]["keep_marker"] != "verbatim" {
		t.Fatalf("file-malformed-1 not preserved verbatim: %#v", byID["file-malformed-1"])
	}
	rawBaseline, _ := json.Marshal(baseline)
	rawProjected, _ := json.Marshal(projectedPaged)
	if len(rawProjected) >= len(rawBaseline)/10 {
		t.Fatalf("projected size %d not << baseline size %d", len(rawProjected), len(rawBaseline))
	}

	// Seed decoy rows with constant observed_at within the target generation
	// (matching production git snapshots) so Incremental Sort must read the
	// whole generation before LIMIT; pre-LATERAL LIMIT keeps Result loops <= 50.
	const decoySQL = `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) SELECT 'decoy-file-' || lpad(i::text, 5, '0'), CASE WHEN i <= 1500 THEN $1 ELSE $3 END, CASE WHEN i <= 1500 THEN $2 ELSE $4 END, 'file', 'decoy-' || i, '1.0.0', 'git', 0, 'reported', 'git', 'decoy-' || i, CASE WHEN i <= 1500 THEN $5::timestamptz ELSE $5::timestamptz + (i || ' milliseconds')::interval END, $5::timestamptz, FALSE, '{"repo_id":"r_12994","relative_path":"d.go","parsed_file_data":{}}'::jsonb, 'code' FROM generate_series(1, 10000) AS i`
	if _, err := db.ExecContext(ctx, decoySQL, targetScope, targetGen, otherScope, foreignGen, baseTime.Add(10*time.Second)); err != nil {
		t.Fatalf("seed decoy rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("ANALYZE fact_records after decoy: %v", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open EXPLAIN conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `PREPARE ci_first(text, text, int) AS `+listScopeCodeImportFileFactsFirstPageQuery); err != nil {
		t.Fatalf("PREPARE first: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE ci_first`) }()
	if _, err := conn.ExecContext(ctx, `PREPARE ci_tail(text, text, timestamptz, text) AS `+listScopeCodeImportFileTailKeysQuery); err != nil {
		t.Fatalf("PREPARE tail: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE ci_tail`) }()
	if _, err := conn.ExecContext(ctx, `PREPARE ci_hyd(text[], text, text) AS `+hydrateScopeCodeImportFileFactsByIDsQuery); err != nil {
		t.Fatalf("PREPARE hydrate: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE ci_hyd`) }()

	type planScanNode struct {
		NodeType     string         `json:"Node Type"`
		RelationName string         `json:"Relation Name"`
		IndexName    string         `json:"Index Name"`
		IndexCond    string         `json:"Index Cond"`
		ActualLoops  float64        `json:"Actual Loops"`
		Plans        []planScanNode `json:"Plans"`
	}
	findScan := func(raw string) (planScanNode, float64) {
		var root []struct {
			Plan planScanNode `json:"Plan"`
		}
		if err := json.Unmarshal([]byte(raw), &root); err != nil || len(root) == 0 {
			t.Fatalf("unmarshal plan: %v", err)
		}
		var found planScanNode
		var sawCode bool
		var maxResultLoops float64
		var walk func(n planScanNode)
		walk = func(n planScanNode) {
			if n.NodeType == "Seq Scan" {
				t.Fatalf("forbidden Seq Scan in plan:\n%s", raw)
			}
			if n.RelationName == "fact_records_code" {
				sawCode = true
			} else if strings.HasPrefix(n.RelationName, "fact_records_") {
				t.Fatalf("unexpected non-code partition %q in plan:\n%s", n.RelationName, raw)
			}
			if n.NodeType == "Result" && n.ActualLoops > maxResultLoops {
				maxResultLoops = n.ActualLoops
			}
			if n.IndexName != "" && n.IndexCond != "" {
				found = n
			}
			for _, c := range n.Plans {
				walk(c)
			}
		}
		walk(root[0].Plan)
		if !sawCode {
			t.Fatalf("plan never scanned fact_records_code:\n%s", raw)
		}
		return found, maxResultLoops
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = `+mode); err != nil {
			t.Fatalf("set %s: %v", mode, err)
		}
		var firstPlan, tailPlan, hydPlan string
		if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE ci_first('`+targetScope+`', '`+targetGen+`', 50)`).Scan(&firstPlan); err != nil {
			t.Fatalf("%s first EXPLAIN: %v", mode, err)
		}
		if _, loops := findScan(firstPlan); loops > 50 {
			t.Fatalf("%s first-page LATERAL detoast loops = %.0f, want <= 50:\n%s", mode, loops, firstPlan)
		}
		if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE ci_tail('`+targetScope+`', '`+targetGen+`', '`+baseTime.Format(time.RFC3339)+`', 'file-code-1')`).Scan(&tailPlan); err != nil {
			t.Fatalf("%s tail EXPLAIN: %v", mode, err)
		}
		if scan, _ := findScan(tailPlan); !strings.Contains(scan.IndexCond, "observed_at") {
			t.Fatalf("%s tail scan node must bound observed_at in Index Cond on fact_records_code, got %+v:\n%s", mode, scan, tailPlan)
		}
		if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE ci_hyd(ARRAY['file-code-1','file-manifest-1'], '`+targetScope+`', '`+targetGen+`')`).Scan(&hydPlan); err != nil {
			t.Fatalf("%s hydrate EXPLAIN: %v", mode, err)
		}
		// With (f.domain_family = 'code' OR f.domain_family IS NULL), PG 18 prunes
		// to fact_records_code and probes fact_records_code_pkey via B-tree skip
		// scan over the single-value leading domain_family column on fact_id.
		if scan, _ := findScan(hydPlan); scan.IndexName != "fact_records_code_pkey" || !strings.Contains(scan.IndexCond, "fact_id") {
			t.Fatalf("%s hydrate scan node must probe fact_records_code_pkey on fact_id, got %+v:\n%s", mode, scan, hydPlan)
		}
	}
	t.Run("null_domain_family_parity", runCodeImportFileNullDomainFamilyParityLive)
}
