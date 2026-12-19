// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestFactRecordsKeysetIndexLifecycleAndSeekLive proves migration 099
// (fact_records_scope_generation_keyset_idx) on a live Postgres against the
// shape that made pagination quadratic: one generation whose facts all share a
// single observed_at.
//
// It covers what the fake-based tests structurally cannot. Those pin statement
// shape; they cannot see a planner decision. The assertion that matters here is
// the last one: that the cursor statement takes an index seek under a GENERIC
// plan. That is the exact regression #6154 was about — the folded predicate
// planned fine with literal parameters and collapsed to a filter scan under the
// generic plan the services actually get through database/sql, so an EXPLAIN
// with literals reported 4.7ms for a shape that cost 580ms per page in
// production.
func TestFactRecordsKeysetIndexLifecycleAndSeekLive(t *testing.T) {
	const (
		schema    = "eshu_6154_fact_records_keyset_live"
		indexName = "fact_records_scope_generation_keyset_idx"
		scopeID   = "git-repository-scope:repository:keyset-live"
		genID     = "generation-keyset-live"
	)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the live #6154 keyset index proof")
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

	// The pathological shape, reduced: 20,000 facts in one generation, every
	// one carrying the same observed_at, so the cursor's leading column cannot
	// advance and only fact_id can bound a page. A second generation and a
	// second fact_kind are present so the seek has to discriminate rather than
	// matching the whole table.
	if _, err := db.ExecContext(ctx, `
CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL,
    domain_family TEXT DEFAULT 'code',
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
    ingested_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb
);

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT 'keyset-live-' || lpad(i::text, 8, '0'),
       '`+scopeID+`', '`+genID+`', 'content_entity',
       'content_entity:keyset-live:' || i,
       'git', 'keyset-live-' || i,
       TIMESTAMPTZ '2026-08-12 14:17:59.452906+00',
       TIMESTAMPTZ '2026-08-12 14:17:59.452906+00',
       '{}'::jsonb
FROM generate_series(1, 20000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT 'keyset-live-other-' || lpad(i::text, 8, '0'),
       '`+scopeID+`', 'generation-keyset-live-other', 'content_entity',
       'content_entity:keyset-live-other:' || i,
       'git', 'keyset-live-other-' || i,
       TIMESTAMPTZ '2026-08-13 09:00:00+00',
       TIMESTAMPTZ '2026-08-13 09:00:00+00',
       '{}'::jsonb
FROM generate_series(1, 5000) AS i;
`); err != nil {
		t.Fatalf("seed constant-observed_at generation: %v", err)
	}

	definitions := factRecordsKeysetIndexDefinitions(t)

	// First application, then an identical reapplication: CONCURRENTLY
	// IF NOT EXISTS must be a clean no-op the second time, not an error and not
	// a rebuild.
	for pass := 1; pass <= 2; pass++ {
		if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
			t.Fatalf("apply %s pass %d: %v", indexName, pass, err)
		}
	}
	assertKeysetIndexState(ctx, t, db, schema, indexName, true)

	// The seek, under both plan modes. Custom plan first, then a forced generic
	// plan — the mode the services actually run, and the one that made the
	// pre-fix statement collapse to a filter scan.
	for _, mode := range []string{"auto", "force_generic_plan"} {
		assertKeysetCursorPlanSeeks(ctx, t, db, indexName, mode, scopeID, genID)
	}

	// Rollback from a populated, previously-indexed store.
	if _, err := db.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+indexName); err != nil {
		t.Fatalf("rollback %s: %v", indexName, err)
	}
	assertKeysetIndexState(ctx, t, db, schema, indexName, false)

	// Reapplying after a rollback must rebuild cleanly, which is the path a
	// retry takes after the schema apply drops an invalid index by name.
	if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
		t.Fatalf("rebuild %s after rollback: %v", indexName, err)
	}
	assertKeysetIndexState(ctx, t, db, schema, indexName, true)

	// Prove #12963: two-phase single-pass ListFactsByKind parity, primary-key
	// hydration plan under auto + force_generic_plan, and buffer/timing drop
	// vs legacy per-page cursor rescan.
	t.Run("list_facts_by_kind_single_pass_pk_hydration", func(t *testing.T) {
		verifyListFactsByKindSinglePassLive(ctx, t, db, scopeID, genID)
	})
}

// assertKeysetIndexState checks presence and, when present, that the index is
// both valid and ready.
//
// This duplicates a helper that already exists in
// content_entities_k8s_select_partial_index_live_test.go rather than sharing
// it, because that file is behind `//go:build integration` and this one is
// not. Sharing would drag this test back behind a tag nothing in the repo
// passes.
func assertKeysetIndexState(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	schema string,
	indexName string,
	wantPresent bool,
) {
	t.Helper()

	var (
		present bool
		valid   bool
		ready   bool
	)
	err := db.QueryRowContext(ctx, `
SELECT true, i.indisvalid, i.indisready
FROM pg_index AS i
JOIN pg_class AS c ON c.oid = i.indexrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2
`, schema, indexName).Scan(&present, &valid, &ready)
	switch {
	case err == sql.ErrNoRows:
		present = false
	case err != nil:
		t.Fatalf("inspect index %s: %v", indexName, err)
	}

	if present != wantPresent {
		t.Fatalf("index %s present = %t, want %t", indexName, present, wantPresent)
	}
	if present && (!valid || !ready) {
		t.Fatalf("index %s state valid=%t ready=%t, want true/true", indexName, valid, ready)
	}
}

func factRecordsKeysetIndexDefinitions(t *testing.T) []Definition {
	t.Helper()
	for _, definition := range BootstrapDefinitions() {
		if definition.Name == "fact_records_keyset_index" {
			return []Definition{definition}
		}
	}
	t.Fatal("fact_records_keyset_index definition not found")
	return nil
}

// assertKeysetCursorPlanSeeks fails unless the cursor statement plans as an
// index scan over the keyset index with the row comparison pushed down as an
// index condition rather than left as a filter.
//
// Checking the plan text for "Index Cond" carrying the row comparison is the
// point: a plan that names the index but leaves the comparison in "Filter" is
// the regression this migration exists to prevent, and it reads as a perfectly
// healthy index scan to anyone who only checks which index was chosen.
func assertKeysetCursorPlanSeeks(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	indexName string,
	planMode string,
	scopeID string,
	generationID string,
) {
	t.Helper()

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection for %s plan: %v", planMode, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	if _, err := conn.ExecContext(ctx, `
PREPARE keyset_cursor_probe (text, text, timestamptz, text, int) AS `+
		listFactsCursorPageQuery); err != nil {
		t.Fatalf("prepare cursor probe for %s plan: %v", planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE keyset_cursor_probe") }()

	// EXECUTE carries its arguments as literals rather than bind parameters:
	// under the extended protocol an EXECUTE cannot take outer parameters of its
	// own. The values are test-controlled constants. What matters for this probe
	// is that the PREPARED statement underneath has parameters, which is what
	// gives Postgres a generic plan to choose.
	execute := "EXECUTE keyset_cursor_probe(" +
		"'" + scopeID + "', " +
		"'" + generationID + "', " +
		"TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', " +
		"'keyset-live-00000500', " +
		"500)"

	// Six executions so a generic plan is actually in play by the time the plan
	// is captured; Postgres only considers one from the sixth onward.
	for i := 0; i < 6; i++ {
		if _, err := conn.ExecContext(ctx, execute); err != nil {
			t.Fatalf("execute cursor probe under %s plan: %v", planMode, err)
		}
	}

	rows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+execute)
	if err != nil {
		t.Fatalf("explain cursor probe under %s plan: %v", planMode, err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line under %s plan: %v", planMode, err)
		}
		plan.WriteString(line)
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan under %s plan: %v", planMode, err)
	}

	planText := plan.String()
	if !strings.Contains(planText, indexName) {
		t.Fatalf("cursor statement did not use %s under %s plan:\n%s", indexName, planMode, planText)
	}

	condStart := strings.Index(planText, "Index Cond")
	if condStart < 0 {
		t.Fatalf("cursor statement has no index condition under %s plan:\n%s", planMode, planText)
	}
	condLine := planText[condStart:]
	if end := strings.Index(condLine, "\n"); end >= 0 {
		condLine = condLine[:end]
	}
	if !strings.Contains(condLine, "observed_at") || !strings.Contains(condLine, "fact_id") {
		t.Fatalf(
			"row comparison is not in the index condition under %s plan, so the page cannot seek:\n%s",
			planMode, planText,
		)
	}
}

func verifyListFactsByKindSinglePassLive(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID string) {
	t.Helper()
	const wantFileRows = 5500
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`CREATE INDEX IF NOT EXISTS fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`, nil},
		{`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'keyset-live-' || lpad((i * 3)::text, 8, '0') || '-file', $1, $2, 'file', 'code', 'file:keyset-live:' || i, 'git', 'file-single-pass-' || i,
       TIMESTAMPTZ '2026-08-12 14:17:59.452906+00',
       TIMESTAMPTZ '2026-08-12 14:17:59.452906+00',
       jsonb_build_object('seq', i, 'h1', md5(i::text), 'h2', md5((i+1)::text), 'pad', repeat(md5(i::text), 16))
FROM generate_series(1, $3) AS i`, []any{scopeID, genID, wantFileRows}},
		{`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('vuln-cve-excluded-1', $1, $2, 'vulnerability.cve', 'supply_chain', 'cve:1', 'nvd', 'cve:1', TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', '{"cve_id":"CVE-2026-0001"}'::jsonb)`, []any{scopeID, genID}},
		{`ANALYZE fact_records`, nil},
	} {
		if _, err := db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed single-pass ListFactsByKind fixture: %v", err)
		}
	}

	const legacyFirstSQL = `SELECT fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, COALESCE(source_uri, ''), COALESCE(source_record_id, ''), observed_at, is_tombstone, payload FROM fact_records WHERE scope_id = $1 AND generation_id = $2 AND fact_kind = ANY($3::text[]) ORDER BY observed_at ASC, fact_id ASC LIMIT $4`
	const legacyCursorSQL = `SELECT fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, COALESCE(source_uri, ''), COALESCE(source_record_id, ''), observed_at, is_tombstone, payload FROM fact_records WHERE scope_id = $1 AND generation_id = $2 AND fact_kind = ANY($3::text[]) AND (observed_at, fact_id) > ($4::timestamptz, $5::text) ORDER BY observed_at ASC, fact_id ASC LIMIT $6`

	type rowKey struct {
		id  string
		obs time.Time
	}
	legacyStart := time.Now()
	var legacy []rowKey
	var cursorObs *time.Time
	var cursorID string
	for {
		var rows *sql.Rows
		var err error
		if cursorObs == nil {
			rows, err = db.QueryContext(ctx, legacyFirstSQL, scopeID, genID, []string{"file"}, listFactsByKindPageSize)
		} else {
			rows, err = db.QueryContext(ctx, legacyCursorSQL, scopeID, genID, []string{"file"}, *cursorObs, cursorID, listFactsByKindPageSize)
		}
		if err != nil {
			t.Fatalf("legacy page query: %v", err)
		}
		pageCount := 0
		for rows.Next() {
			env, scanErr := scanFactEnvelopeForLiveParity(rows)
			if scanErr != nil {
				_ = rows.Close()
				t.Fatalf("scan legacy envelope: %v", scanErr)
			}
			legacy = append(legacy, rowKey{id: env.FactID, obs: env.ObservedAt})
			pageCount++
		}
		_ = rows.Close()
		if pageCount < listFactsByKindPageSize {
			break
		}
		last := legacy[len(legacy)-1]
		obs := last.obs.UTC()
		cursorObs = &obs
		cursorID = last.id
	}
	legacyElapsed := time.Since(legacyStart)

	store := NewFactStore(SQLDB{DB: db})
	newStart := time.Now()
	got, err := store.ListFactsByKind(ctx, scopeID, genID, []string{"file"})
	if err != nil {
		t.Fatalf("ListFactsByKind(file) error = %v", err)
	}
	newElapsed := time.Since(newStart)

	if len(got) != wantFileRows || len(legacy) != wantFileRows {
		t.Fatalf("row counts new=%d legacy=%d, want %d", len(got), len(legacy), wantFileRows)
	}
	for i := range got {
		if got[i].FactID != legacy[i].id || !got[i].ObservedAt.UTC().Equal(legacy[i].obs.UTC()) {
			t.Fatalf("parity mismatch at %d: got (%s, %v), want (%s, %v)",
				i, got[i].FactID, got[i].ObservedAt.UTC(), legacy[i].id, legacy[i].obs.UTC())
		}
	}

	// Protected static snapshot must filter vulnerability.cve across both phases.
	protectedStore := NewFactStore(SQLDB{DB: db})
	protectedStore.impactStaticSnapshot = true
	gotProtected, err := protectedStore.ListFactsByKind(ctx, scopeID, genID, []string{"file", "vulnerability.cve"})
	if err != nil {
		t.Fatalf("ListFactsByKind(protected) error = %v", err)
	}
	if len(gotProtected) != wantFileRows {
		t.Fatalf("ListFactsByKind(protected) len = %d, want %d (cve excluded)", len(gotProtected), wantFileRows)
	}

	// Verify EXPLAIN (ANALYZE, BUFFERS) plans under auto and true prepared force_generic_plan.
	sampleIDs := make([]string, listFactsByKindPageSize)
	for i := range sampleIDs {
		sampleIDs[i] = got[i].FactID
	}
	sampleIDArrayLit := "ARRAY['" + strings.Join(sampleIDs, "','") + "']::text[]"
	midObsLit := "TIMESTAMPTZ '" + got[2500].ObservedAt.UTC().Format(time.RFC3339Nano) + "'"
	firstCursorObsLit := "TIMESTAMPTZ '" + got[listFactsByKindPageSize-1].ObservedAt.UTC().Format(time.RFC3339Nano) + "'"
	firstCursorID := got[listFactsByKindPageSize-1].FactID
	for _, mode := range []string{"auto", "force_generic_plan"} {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire conn (%s): %v", mode, err)
		}
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
			_ = conn.Close()
			t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
		}
		p1Plan, p1Bufs := explainPreparedJSONBuffers(ctx, t, conn, "p1_probe", "(text, text, text[], timestamptz, text)", listFactsByKindTailKeysQuery,
			fmt.Sprintf("'%s', '%s', ARRAY['file']::text[], %s, '%s'", scopeID, genID, firstCursorObsLit, firstCursorID))
		p2Plan, p2Bufs := explainPreparedJSONBuffers(ctx, t, conn, "p2_probe", "(text[], text, text)", hydrateFactsByIDsQuery,
			fmt.Sprintf("%s, '%s', '%s'", sampleIDArrayLit, scopeID, genID))
		legacyPagePlan, legacyPageBufs := explainPreparedJSONBuffers(ctx, t, conn, "leg_probe", "(text, text, text[], timestamptz, text, int)", legacyCursorSQL,
			fmt.Sprintf("'%s', '%s', ARRAY['file']::text[], %s, '%s', %d", scopeID, genID, midObsLit, got[2500].FactID, listFactsByKindPageSize))
		_ = conn.Close()

		if mode == "force_generic_plan" && !strings.Contains(p2Plan, "$1") {
			t.Fatalf("Phase 2 (force_generic_plan) did not produce a generic plan ($1 missing):\n%s", p2Plan)
		}
		if strings.Contains(p1Plan, "Seq Scan") {
			t.Fatalf("Phase 1 (%s) used Seq Scan:\n%s", mode, p1Plan)
		}
		if !strings.Contains(p2Plan, "fact_records_pkey") || strings.Contains(p2Plan, "fact_records_scope_generation_idx") || strings.Contains(p2Plan, "Seq Scan") {
			t.Fatalf("Phase 2 (%s) must probe fact_records_pkey (never fact_records_scope_generation_idx or Seq Scan):\n%s", mode, p2Plan)
		}
		t.Logf("#12963 PG18 (%s, %d rows): legacy_wall=%v new_wall=%v | phase1_buffers=%d phase2_chunk_buffers=%d legacy_midpage_buffers=%d",
			mode, wantFileRows, legacyElapsed, newElapsed, p1Bufs, p2Bufs, legacyPageBufs)
		if totalNew, totalLegacy := p1Bufs+int64(wantFileRows/listFactsByKindPageSize)*p2Bufs, int64(wantFileRows/listFactsByKindPageSize)*legacyPageBufs; totalNew >= totalLegacy {
			t.Fatalf("#12963 (%s): new estimated buffers %d >= legacy %d\nlegacy_plan=%s\np2_plan=%s", mode, totalNew, totalLegacy, legacyPagePlan, p2Plan)
		}
	}
	verifySkewedScopeHydrateGenericPlansLive(ctx, t, db, scopeID, genID, sampleIDs, false)
}

func explainPreparedJSONBuffers(ctx context.Context, t *testing.T, conn *sql.Conn, name, paramTypes, query, execArgs string) (string, int64) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "PREPARE "+name+" "+paramTypes+" AS "+query); err != nil {
		t.Fatalf("PREPARE %s: %v", name, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+name) }()
	var raw string
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE "+name+"("+execArgs+")").Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN EXECUTE %s: %v", name, err)
	}
	var parsed []struct {
		Plan struct {
			SharedHitBlocks  int64 `json:"Shared Hit Blocks"`
			SharedReadBlocks int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		t.Fatalf("parse EXPLAIN JSON (%s): err=%v raw=%s", name, err, raw)
	}
	return raw, parsed[0].Plan.SharedHitBlocks + parsed[0].Plan.SharedReadBlocks
}

func scanFactEnvelopeForLiveParity(rows *sql.Rows) (facts.Envelope, error) {
	return backfill.ScanFactEnvelope(rows)
}
