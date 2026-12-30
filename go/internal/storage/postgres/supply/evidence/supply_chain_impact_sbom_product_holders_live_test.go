// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11743 disposable PostgreSQL 18 proof for NVD-to-SBOM arrival-order convergence: validates FindSBOMProductHolderCandidates active/superseded/tombstone/escaped-colon/uppercase semantics, pins EXPLAIN (ANALYZE, BUFFERS) on fact_records_sbom_component_cpe_product_idx under custom, force_generic_plan, and forced-bitmap regimes with seeded-RED drop verification, and proves ReopenHolderDetailed + FindQueuedHolderScopes sentinel full-pass reopen/widen/replay-flag queue semantics; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

func TestFindSBOMProductHolderCandidatesAndReopenLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the #11743 live proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}

	const prefix = "sbom11743:"
	cleanup := func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM fact_work_items WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM fact_records WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM scope_generations WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM ingestion_scopes WHERE scope_id LIKE $1`, prefix+"%")
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		nvdScope    = prefix + "nvd"
		matchScope  = prefix + "match"
		upperScope  = prefix + "upper"
		escapeScope = prefix + "escape"
		tombScope   = prefix + "tombstone"
		noiseScopes = 250
	)
	seedSBOMProductHolderFixture(t, ctx, db, prefix, nvdScope, matchScope, upperScope, escapeScope, tombScope, noiseScopes)

	store := supplyfanout.SupplyChainImpactFanOutStore{
		Beginner:   postgres.SQLDB{DB: db},
		DB:         postgres.SQLDB{DB: db},
		LeaseOwner: "worker-11743",
	}

	// 1. Functional proof: active-only, tombstones excluded, ownScopeID excluded,
	//    uppercase and escaped-colon CPEs matched, empty list returns nil.
	if empty, err := store.FindSBOMProductHolderCandidates(ctx, nvdScope, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty productKeys = (%v, %v), want (nil, nil)", empty, err)
	}
	cands, err := store.FindSBOMProductHolderCandidates(ctx, nvdScope, []string{"a:openssl:openssl", `a:foo\:bar:baz\:qux`})
	if err != nil {
		t.Fatalf("FindSBOMProductHolderCandidates() error = %v", err)
	}
	var gotScopes []string
	for _, c := range cands {
		gotScopes = append(gotScopes, c.ScopeID+"|"+c.CPE+"|"+c.Version)
	}
	slices.Sort(gotScopes)
	wantScopes := []string{
		escapeScope + `|cpe:2.3:a:foo\:bar:baz\:qux:1.2.0:*:*:*:*:*:*:*|1.2.0`,
		matchScope + `|cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*|3.0.11-r1`,
		upperScope + `|CPE:2.3:A:OPENSSL:OPENSSL:3.0.10:*:*:*:*:*:*:*|3.0.10`,
	}
	if !slices.Equal(gotScopes, wantScopes) {
		t.Fatalf("candidates = %v, want %v", gotScopes, wantScopes)
	}

	// 2. EXPLAIN (ANALYZE, BUFFERS) plan proof under custom, force_generic_plan,
	//    forced-bitmap regimes, and seeded RED without the index.
	verifySBOMProductHolderPlanLive(t, ctx, db, nvdScope)

	// 3. Queue reopen proof: succeeded -> pending with ["*"] stamp, queued scoped ->
	//    not prefiltered and widened to ["*"], claimed -> replay_flagged.
	verifySBOMProductHolderReopenLive(t, ctx, db, store, nvdScope, matchScope, upperScope, escapeScope)
}

func seedSBOMProductHolderFixture(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	prefix, nvdScope, matchScope, upperScope, escapeScope, tombScope string,
	noiseScopes int,
) {
	t.Helper()
	named := []string{nvdScope, matchScope, upperScope, escapeScope, tombScope}
	for _, s := range named {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'sbom', 'synthetic', $1, 'synthetic', $1, now(), now(), 'active', '{}'::jsonb)`, s); err != nil {
			t.Fatalf("insert scope %s: %v", s, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1 || '/g1', $1, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb),
       ($1 || '/g0', $1, 'synthetic', now(), now(), 'superseded', now(), '{}'::jsonb)`, s); err != nil {
			t.Fatalf("insert generations %s: %v", s, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 || '/g1' WHERE scope_id = $1`, s); err != nil {
			t.Fatalf("activate scope %s: %v", s, err)
		}
	}
	seedFact := func(id, scope, gen string, tombstone bool, payload string) {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'sbom.component', fact_domain_family('sbom.component'), $1, '1.0.0', 'synthetic', $1, now(), now(), $4, $5::jsonb)`,
			id, scope, gen, tombstone, payload); err != nil {
			t.Fatalf("insert fact %s: %v", id, err)
		}
	}
	// Active matching rows + superseded row + tombstone + own-scope + legacy CPE + CPE-less row.
	seedFact(prefix+"f:own", nvdScope, nvdScope+"/g1", false, `{"document_id":"d0","cpe":"cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*","version":"3.0.11"}`)
	seedFact(prefix+"f:match", matchScope, matchScope+"/g1", false, `{"document_id":"d1","cpe":"cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*","version":"3.0.11-r1","purl":"pkg:apk/alpine/openssl@3.0.11-r1"}`)
	seedFact(prefix+"f:match-sup", matchScope, matchScope+"/g0", false, `{"document_id":"d1-old","cpe":"cpe:2.3:a:openssl:openssl:1.0.0:*:*:*:*:*:*:*","version":"1.0.0"}`)
	seedFact(prefix+"f:match-legacy", matchScope, matchScope+"/g1", false, `{"document_id":"d1","cpe":"cpe:/a:openssl:openssl:3.0.11","version":"3.0.11"}`)
	seedFact(prefix+"f:match-nocpe", matchScope, matchScope+"/g1", false, `{"document_id":"d1","version":"3.0.11","purl":"pkg:apk/alpine/openssl@3.0.11"}`)
	seedFact(prefix+"f:upper", upperScope, upperScope+"/g1", false, `{"document_id":"d2","cpe":"CPE:2.3:A:OPENSSL:OPENSSL:3.0.10:*:*:*:*:*:*:*","version":"3.0.10"}`)
	seedFact(prefix+"f:escape", escapeScope, escapeScope+"/g1", false, `{"document_id":"d3","cpe":"cpe:2.3:a:foo\\:bar:baz\\:qux:1.2.0:*:*:*:*:*:*:*","version":"1.2.0"}`)
	seedFact(prefix+"f:tomb", tombScope, tombScope+"/g1", true, `{"document_id":"d4","cpe":"cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*","version":"3.0.11"}`)

	// Bulk noise SBOM scopes (250 scopes x 100 active components = 25,000 rows)
	// so planner statistics reflect multi-image SBOM selectivity.
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
SELECT $1 || 'noise-' || g, 'sbom', 'synthetic', $1 || 'noise-' || g, 'synthetic',
  $1 || 'noise-' || g, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $2) g`, prefix, noiseScopes); err != nil {
		t.Fatalf("seed noise scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT $1 || 'noise-' || g || '/g1', $1 || 'noise-' || g, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb
FROM generate_series(1, $2) g`, prefix, noiseScopes); err != nil {
		t.Fatalf("seed noise generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = scope_id || '/g1' WHERE scope_id LIKE $1 || 'noise-%'`, prefix); err != nil {
		t.Fatalf("activate noise scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || 'noise:' || g || ':' || n,
  $1 || 'noise-' || g, $1 || 'noise-' || g || '/g1', 'sbom.component', fact_domain_family('sbom.component'),
  $1 || 'noise:' || g || ':' || n, '1.0.0', 'synthetic', 'noise', now(), now(), false,
  jsonb_build_object('document_id', 'doc-' || g,
    'cpe', 'cpe:2.3:a:noisevendor' || (n % 50) || ':noiseprod' || n || ':1.0.0:*:*:*:*:*:*:*',
    'version', '1.0.0')
FROM generate_series(1, $2) g CROSS JOIN generate_series(1, 100) n`, prefix, noiseScopes); err != nil {
		t.Fatalf("seed noise facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records, ingestion_scopes, scope_generations`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

func sbomProductHolderPlanViolation(plan string) string {
	if !strings.Contains(plan, sbomProductHolderIndex) {
		return fmt.Sprintf("plan does not use %s", sbomProductHolderIndex)
	}
	// The owning fact_records_supply_chain leaf is strictly forbidden from
	// Seq Scan; unpruned sibling leaves are excused only as zero-row probes.
	if planSeqScansOwnedLeafOrRowReturningSibling(plan, "fact_records_supply_chain") {
		return "plan Seq-Scans working fact_records leaves"
	}
	if !strings.Contains(plan, "Index Cond:") {
		return "plan lacks Index Cond on " + sbomProductHolderIndex
	}
	return ""
}

func verifySBOMProductHolderPlanLive(t *testing.T, ctx context.Context, db *sql.DB, ownScope string) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	explainSQL := func(q string) string {
		rows, err := conn.QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("explain (%s): %v", q, err)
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
		if err := rows.Err(); err != nil {
			t.Fatalf("rows explain: %v", err)
		}
		return strings.Join(lines, "\n")
	}

	inlined := strings.ReplaceAll(supplyevidence.FindSBOMProductHolderCandidatesQuery, "$1::text[]", "ARRAY['a:openssl:openssl','a:nonexistent:absent']::text[]")
	inlined = strings.ReplaceAll(inlined, "$2", "'"+ownScope+"'")

	// Custom plan + forced-bitmap regimes.
	for _, setting := range []string{"", "enable_nestloop", "enable_seqscan"} {
		if setting != "" {
			if _, err := conn.ExecContext(ctx, `SELECT set_config('`+setting+`', 'off', false)`); err != nil {
				t.Fatalf("disable %s: %v", setting, err)
			}
		}
		plan := explainSQL(`EXPLAIN (ANALYZE, BUFFERS) ` + inlined)
		if setting != "" {
			_, _ = conn.ExecContext(ctx, `SELECT set_config('`+setting+`', 'on', false)`)
		}
		if why := sbomProductHolderPlanViolation(plan); why != "" {
			t.Fatalf("custom plan (setting=%q): %s:\n%s", setting, why, plan)
		}
		if setting == "" {
			t.Logf("custom EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
		}
	}

	// Generic plan via PREPARE + SET plan_cache_mode = force_generic_plan.
	if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatalf("set force_generic_plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `SET plan_cache_mode = auto`) }()
	if _, err := conn.ExecContext(ctx, `PREPARE q_sbom_11743(text[], text) AS `+supplyevidence.FindSBOMProductHolderCandidatesQuery); err != nil {
		t.Fatalf("prepare generic plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE q_sbom_11743`) }()
	genericPlan := explainSQL(`EXPLAIN (ANALYZE, BUFFERS) EXECUTE q_sbom_11743(ARRAY['a:openssl:openssl']::text[], '` + ownScope + `')`)
	if why := sbomProductHolderPlanViolation(genericPlan); why != "" {
		t.Fatalf("force_generic_plan: %s:\n%s", why, genericPlan)
	}
	t.Logf("force_generic_plan EXPLAIN (ANALYZE, BUFFERS):\n%s", genericPlan)

	// Seeded RED: dropping the index in a rolled-back transaction must fail the pin.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin RED: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS `+sbomProductHolderIndex); err != nil {
		t.Fatalf("drop RED index: %v", err)
	}
	rows, err := tx.QueryContext(ctx, `EXPLAIN `+inlined)
	if err != nil {
		t.Fatalf("explain RED: %v", err)
	}
	var redLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan RED: %v", err)
		}
		redLines = append(redLines, line)
	}
	_ = rows.Close()
	redPlan := strings.Join(redLines, "\n")
	if why := sbomProductHolderPlanViolation(redPlan); !strings.Contains(why, sbomProductHolderIndex) {
		t.Fatalf("seeded RED expected violation naming %s, got %q:\n%s", sbomProductHolderIndex, why, redPlan)
	}
}

func verifySBOMProductHolderReopenLive(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	store supplyfanout.SupplyChainImpactFanOutStore,
	nvdScope, matchScope, upperScope, escapeScope string,
) {
	t.Helper()
	seedItem := func(id, scope, status string, attempts int, payload string) {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
  work_item_id, scope_id, generation_id, stage, domain, status,
  attempt_count, visible_at, created_at, updated_at, payload
) VALUES ($1, $2, $2 || '/g1', 'reducer', 'supply_chain_impact', $3, $4, now(), now(), now(), $5::jsonb)`,
			id, scope, status, attempts, payload); err != nil {
			t.Fatalf("seed work item %s: %v", id, err)
		}
	}
	// matchScope: already converged (succeeded) -> must reopen to pending with ["*"].
	seedItem("wi:11743:match", matchScope, "succeeded", 1, `{}`)
	// upperScope: freshly queued (attempt_count=0 -> next claim is attempt 1 scoped) for a bounded CVE ->
	// must NOT be prefiltered out under ["*"], and must widen to ["*"].
	seedItem("wi:11743:upper", upperScope, "pending", 0, `{"fanout_origin":{"scope_id":"other","generation_id":"g0","intent_id":"i0","cves":["CVE-2026-0001"]}}`)
	// escapeScope: currently claimed in-flight -> must be replay_flagged.
	seedItem("wi:11743:escape", escapeScope, "claimed", 1, `{}`)

	queued, err := store.FindQueuedHolderScopes(ctx, []string{matchScope, upperScope, escapeScope}, []string{supplychaincore.FanOutStampSentinel})
	if err != nil {
		t.Fatalf("FindQueuedHolderScopes() error = %v", err)
	}
	if len(queued) != 0 {
		t.Fatalf("FindQueuedHolderScopes(sentinel) = %v, want empty (scoped pending must not prefilter out)", queued)
	}

	origin := supplychaincore.FanOutOrigin{
		SourceScopeID:      nvdScope,
		SourceGenerationID: nvdScope + "/g1",
		SourceIntentID:     "intent-nvd-11743",
		CVEIDs:             []string{supplychaincore.FanOutStampSentinel},
		FencingToken:       42,
	}
	for _, tc := range []struct {
		scope string
		want  supplychaincore.FanOutOutcome
	}{
		{matchScope, supplychaincore.FanOutReopened},
		{upperScope, supplychaincore.FanOutStampWidened},
		{escapeScope, supplychaincore.FanOutReplayFlagged},
	} {
		got, err := store.ReopenHolderDetailed(ctx, tc.scope, origin)
		if err != nil {
			t.Fatalf("ReopenHolderDetailed(%s) error = %v", tc.scope, err)
		}
		if got.Outcome != tc.want {
			t.Fatalf("ReopenHolderDetailed(%s) outcome = %s, want %s", tc.scope, got.Outcome, tc.want)
		}
	}
}
