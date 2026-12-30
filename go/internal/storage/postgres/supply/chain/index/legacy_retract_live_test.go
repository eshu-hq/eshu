// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// seedLegacyVulnIntelSupports plants quiescent legacy supports rows: an
// empty-owner Alpine batch scope, a vuln-intel:// row carrying a repository,
// and live image:/git-repository-scope: copies of the same CVE, plus one
// EMPTY_OWNER legacy winner and the active asset winners.
func seedLegacyVulnIntelSupports(tb testing.TB, ctx context.Context, db *sql.DB) {
	tb.Helper()
	seedScopeGen(tb, ctx, db, "vuln-intel://osv/alpine", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-alp", "", false, "", true)
	seedScopeGen(tb, ctx, db, "vuln-intel://nvd/cve", "vulnerability_intelligence", "vulnerability_intelligence", "gen-vi-nvd", "", false, "", true)
	seedScopeGen(tb, ctx, db, "image:alpine:3.19", "image", "scanner_worker", "gen-img-1", "", false, "", true)
	seedScopeGen(tb, ctx, db, "git-repository-scope:repository:svc", "repository", "git", "gen-repo-1", "sha-1", false, "", true)
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, scope_id, generation_id, canonical_key, finding_id, has_payload_finding_id,
    cve_id, advisory_id, package_id, repository_id, subject_digest, impact_status,
    priority_score, source_confidence, suppression_state, payload, owner_scope_id, key_presence
)
VALUES
    ('leg-alp-1', 'vuln-intel://osv/alpine', 'gen-vi-alp', 'ck-alp-1', 'f-alp-1', 1, 'CVE-2026-9001', 'ALPINE-CVE-2026-9001', 'pkg:apk/alpine/openssl', '', '', 'affected_exact', 80, '1.0', 'active',
     '{"cve_id":"CVE-2026-9001","advisory_id":"ALPINE-CVE-2026-9001","package_id":"pkg:apk/alpine/openssl","impact_status":"affected_exact","priority_score":80,"finding_id":"f-alp-1","suppression_state":"active"}'::jsonb, '', 1),
    ('leg-alp-2', 'vuln-intel://osv/alpine', 'gen-vi-alp', 'ck-alp-2', 'f-alp-2', 1, 'CVE-2026-9002', 'ALPINE-CVE-2026-9002', 'pkg:apk/alpine/libssl', '', '', 'affected_exact', 80, '1.0', 'active',
     '{"cve_id":"CVE-2026-9002","advisory_id":"ALPINE-CVE-2026-9002","package_id":"pkg:apk/alpine/libssl","impact_status":"affected_exact","priority_score":80,"finding_id":"f-alp-2","suppression_state":"active"}'::jsonb, '', 1),
    ('leg-nvd-1', 'vuln-intel://nvd/cve', 'gen-vi-nvd', 'ck-nvd-1', 'f-nvd-1', 1, 'CVE-2026-9001', 'CVE-2026-9001', 'npm://registry.npmjs.org/lodash', 'repository:svc', '', 'affected_exact', 80, '1.0', 'active',
     '{"cve_id":"CVE-2026-9001","advisory_id":"CVE-2026-9001","package_id":"npm://registry.npmjs.org/lodash","repository_id":"repository:svc","impact_status":"affected_exact","priority_score":80,"finding_id":"f-nvd-1","suppression_state":"active"}'::jsonb, '', 3),
    ('img-1', 'image:alpine:3.19', 'gen-img-1', 'ck-img-1', 'f-img-1', 1, 'CVE-2026-9001', 'ALPINE-CVE-2026-9001', 'pkg:apk/alpine/openssl', '', '', 'affected_exact', 80, '1.0', 'active',
     '{"cve_id":"CVE-2026-9001","advisory_id":"ALPINE-CVE-2026-9001","package_id":"pkg:apk/alpine/openssl","impact_status":"affected_exact","priority_score":80,"finding_id":"f-img-1","suppression_state":"active"}'::jsonb, 'image:alpine:3.19', 1),
    ('repo-1', 'git-repository-scope:repository:svc', 'gen-repo-1', 'ck-repo-1', 'f-repo-1', 1, 'CVE-2026-9001', 'CVE-2026-9001', 'npm://registry.npmjs.org/lodash', 'repository:svc', '', 'affected_exact', 80, '1.0', 'active',
     '{"cve_id":"CVE-2026-9001","advisory_id":"CVE-2026-9001","package_id":"npm://registry.npmjs.org/lodash","repository_id":"repository:svc","impact_status":"affected_exact","priority_score":80,"finding_id":"f-repo-1","suppression_state":"active"}'::jsonb, 'git-repository-scope:repository:svc', 3)
ON CONFLICT (fact_id) DO NOTHING`); err != nil {
		tb.Fatalf("seed legacy supports rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, source_count,
    impact_status, ecosystem, severity_bucket, repository_id, cve_id, advisory_id, package_id,
    subject_digest, image_ref, priority_bucket, detection_profile, observed_version, match_reason,
    suppression_state, materialized_at, payload, source_confidence, owner_scope_id
)
VALUES
    ('ck-leg', 'leg-alp-1', 'vuln-intel://osv/alpine', 'f-alp-1', 80, 1, 'affected_exact', '', '', '', 'CVE-2026-9001', 'ALPINE-CVE-2026-9001', 'pkg:apk/alpine/openssl', '', '', '', '', '', '', 'active', NOW(), '{}'::jsonb, '1.0', ''),
    ('ck-img', 'img-1', 'image:alpine:3.19', 'f-img-1', 80, 1, 'affected_exact', '', '', '', 'CVE-2026-9001', 'ALPINE-CVE-2026-9001', 'pkg:apk/alpine/openssl', '', '', '', '', '', '', 'active', NOW(), '{}'::jsonb, '1.0', 'image:alpine:3.19'),
    ('ck-repo', 'repo-1', 'git-repository-scope:repository:svc', 'f-repo-1', 80, 1, 'affected_exact', '', '', 'repository:svc', 'CVE-2026-9001', 'CVE-2026-9001', 'npm://registry.npmjs.org/lodash', '', '', '', '', '', '', 'active', NOW(), '{}'::jsonb, '1.0', 'git-repository-scope:repository:svc')
ON CONFLICT (canonical_key) DO NOTHING`); err != nil {
		tb.Fatalf("seed winners rows: %v", err)
	}
}

func markCutoverReady(tb testing.TB, ctx context.Context, db *sql.DB, store supplychainindex.Store) {
	tb.Helper()
	for _, m := range []string{
		supplychainindex.MarkerVulnCatalogIndexV1,
		supplychainindex.MarkerAssetKeyIndexV1,
		supplychainindex.MarkerAssetOwnedEvalV1,
	} {
		if err := store.MarkComplete(ctx, m); err != nil {
			tb.Fatalf("MarkComplete(%s): %v", m, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, 1, NOW(), NOW())
ON CONFLICT (marker_name) DO UPDATE SET contract_version = 1, completed_at = NOW()`,
		supplyevidence.SupplyChainImpactOwnerScopeFillV2Marker); err != nil {
		tb.Fatalf("seed owner_scope_fill_v2 complete: %v", err)
	}
	if ready, err := store.IsCutoverReady(ctx); err != nil || !ready {
		tb.Fatalf("IsCutoverReady = (%v, %v), want (true, nil)", ready, err)
	}
}

// TestRetractLegacyVulnIntelSupportsBatchLive is the PG18 proof for #11943
// Stage 2B-3 PR1: the pair-selection query plans as an index range scan (zero
// Seq Scan on the supports table), retracting quiescent vuln-intel:// supports
// removes them while keeping active asset copies, winners materialization
// drops EMPTY_OWNER winners to zero, and a re-run is an idempotent no-op.
func TestRetractLegacyVulnIntelSupportsBatchLive(t *testing.T) {
	ctx, db := openStage2B1LiveDB(t, "s2b3_legacy_retract")
	store := supplychainindex.NewStore(postgres.SQLDB{DB: db})
	markCutoverReady(t, ctx, db, store)
	seedLegacyVulnIntelSupports(t, ctx, db)
	// Bulk asset-scope rows make the legacy vuln-intel:// fraction small, as
	// in production (hundreds of quiescent legacy rows beside a 230GB table):
	// the pair-selection range predicate must then plan as an index scan,
	// never a sequential scan.
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
)
SELECT 'git-repository-scope:repository:bulk-' || g, 'repository', 'git', 'git', 'git', 'p0',
       NOW(), NOW(), 'active', 'gen-bulk-' || g, '{}'::jsonb
FROM generate_series(0, 499) g
ON CONFLICT (scope_id) DO NOTHING`); err != nil {
		t.Fatalf("seed bulk scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at,
    source_commit_sha, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha
)
SELECT 'gen-bulk-' || g, 'git-repository-scope:repository:bulk-' || g, 'snapshot', 'active',
       NOW(), NOW(), NOW(), NULL, FALSE, NULL, NULL
FROM generate_series(0, 499) g
ON CONFLICT (generation_id) DO UPDATE SET status = 'active', activated_at = NOW()`); err != nil {
		t.Fatalf("seed bulk generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, scope_id, generation_id, canonical_key, finding_id, has_payload_finding_id,
    cve_id, advisory_id, package_id, repository_id, subject_digest, impact_status,
    priority_score, source_confidence, suppression_state, payload, owner_scope_id
)
SELECT 'bulk-' || g, 'git-repository-scope:repository:bulk-' || (g % 500), 'gen-bulk-' || (g % 500),
       'ck-bulk-' || g, 'f-bulk-' || g, 1, 'CVE-2026-8000', 'ADV-8000', 'npm://pkg-' || g,
       'repository:bulk', '', 'affected_exact', 80, '1.0', 'active', '{}'::jsonb,
       'git-repository-scope:repository:bulk-' || (g % 500)
FROM generate_series(1, 20000) g
ON CONFLICT (fact_id) DO NOTHING`); err != nil {
		t.Fatalf("seed bulk supports: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("ANALYZE supports: %v", err)
	}

	plan := explainAnalyze(t, ctx, db, `
SELECT scope_id, generation_id
FROM supply_chain_impact_finding_supports
WHERE scope_id >= 'vuln-intel://'
  AND scope_id < 'vuln-intem'
  AND scope_id LIKE 'vuln-intel://%'
GROUP BY scope_id, generation_id
ORDER BY scope_id ASC, generation_id ASC
LIMIT 50`)
	if strings.Contains(plan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("pair-selection query plans a sequential scan on supports:\n%s", plan)
	}

	res, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 3 || res.ScopesDrained != 2 || !res.Complete {
		t.Fatalf("result = %+v, want {ScopesDrained:2 RowsDeleted:3 Complete:true}", res)
	}
	var vulnIntelLeft, assetLeft int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'vuln-intel://%'`).Scan(&vulnIntelLeft); err != nil {
		t.Fatalf("count remaining vuln-intel supports: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id NOT LIKE 'vuln-intel://%'`).Scan(&assetLeft); err != nil {
		t.Fatalf("count asset supports: %v", err)
	}
	if vulnIntelLeft != 0 || assetLeft != 20002 {
		t.Fatalf("supports left = (vuln-intel:%d, asset:%d), want (0, 20002)", vulnIntelLeft, assetLeft)
	}
	var staged int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND source = 'fact_retract'`).Scan(&staged); err != nil {
		t.Fatalf("count staged dirty keys: %v", err)
	}
	if staged == 0 {
		t.Fatal("retraction staged zero winners dirty keys, want >= 1 fact_retract mark")
	}

	rebuildWinners(t, ctx, db)
	var emptyOwner, vulnIntelWinners, imgWinners, repoWinners int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = ''`).Scan(&emptyOwner); err != nil {
		t.Fatalf("count EMPTY_OWNER winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE LEFT(winner_scope_id, 13) = 'vuln-intel://'`).Scan(&vulnIntelWinners); err != nil {
		t.Fatalf("count vuln-intel winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = 'image:alpine:3.19'`).Scan(&imgWinners); err != nil {
		t.Fatalf("count image winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = 'git-repository-scope:repository:svc'`).Scan(&repoWinners); err != nil {
		t.Fatalf("count repo winners: %v", err)
	}
	if emptyOwner != 0 || vulnIntelWinners != 0 || imgWinners != 1 || repoWinners != 1 {
		t.Fatalf("winners = (empty:%d, vuln-intel:%d, img:%d, repo:%d), want (0, 0, 1, 1)",
			emptyOwner, vulnIntelWinners, imgWinners, repoWinners)
	}

	rerun, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, 50, 1000)
	if err != nil {
		t.Fatalf("idempotent re-run error = %v", err)
	}
	if rerun.RowsDeleted != 0 || rerun.ScopesDrained != 0 || !rerun.Complete {
		t.Fatalf("idempotent re-run = %+v, want zero rows and Complete:true", rerun)
	}
}

// TestRetractLegacyVulnIntelCollationSafeLive is the P0 #1 proof: the shipped
// ['vuln-intel://', 'vuln-intem') range matches vuln-intel:// rows under the
// live database collation, the alphabetical bound holds under C and — when
// the server ships it — under en_US, where the old 'vuln-intel::'
// punctuation bound demonstrably matches nothing (glibc primary-ignores the
// punctuation out of range).
func TestRetractLegacyVulnIntelCollationSafeLive(t *testing.T) {
	ctx, db := openStage2B1LiveDB(t, "s2b3_legacy_retract_collation")
	compare := func(query string) bool {
		t.Helper()
		var less bool
		if err := db.QueryRowContext(ctx, query).Scan(&less); err != nil {
			t.Fatalf("collation comparison %q: %v", query, err)
		}
		return less
	}
	if !compare(`SELECT 'vuln-intel://nvd/cve' < 'vuln-intem'`) {
		t.Fatal("'vuln-intel://nvd/cve' < 'vuln-intem' is false under the database collation, want true")
	}
	if !compare(`SELECT 'vuln-intel://nvd/cve' COLLATE "C" < 'vuln-intem'`) {
		t.Fatal("'vuln-intel://nvd/cve' < 'vuln-intem' is false under COLLATE C, want true")
	}
	// Both collation families that primary-ignore punctuation must keep
	// the alphabetical bound and reject the old punctuation bound: glibc
	// en_US when the server ships the libc locale, and ICU en-US (which the
	// Alpine PG image ships and which ignores punctuation at primary
	// strength the same way). A server with neither logs and keeps the C,
	// default-collation, and range-count proofs below.
	collationRows, err := db.QueryContext(ctx, `
SELECT collname FROM pg_collation
WHERE collname IN ('en_US.utf8', 'en_US.UTF-8')
   OR collname LIKE 'en-US%'
ORDER BY collname`)
	if err != nil {
		t.Fatalf("list punctuation-ignoring collations: %v", err)
	}
	var collations []string
	for collationRows.Next() {
		var name string
		if err := collationRows.Scan(&name); err != nil {
			t.Fatalf("scan collation name: %v", err)
		}
		collations = append(collations, name)
	}
	if err := collationRows.Err(); err != nil {
		t.Fatalf("iterate collations: %v", err)
	}
	_ = collationRows.Close()
	if len(collations) == 0 {
		t.Log("no en_US libc or ICU collation installed, skipping primary-ignorance checks")
	}
	// The new alphabetical bound must hold under every punctuation-ignoring
	// collation on the server. The old 'vuln-intel::' bound is asserted false
	// wherever the bug class is known to hold (glibc en_US: punctuation is
	// primary-ignorable, so a legacy row sorts out of range). ICU en-US
	// variants differ by tailoring — the root collation ignores punctuation
	// while the posix tailoring orders it — so their old-bound outcome is
	// recorded, not asserted: the hard requirement is the new bound.
	for _, name := range collations {
		quoted := `"` + name + `"`
		if !compare(`SELECT 'vuln-intel://nvd/cve' COLLATE ` + quoted + ` < 'vuln-intem'`) {
			t.Fatalf("'vuln-intel://nvd/cve' < 'vuln-intem' is false under COLLATE %s, want true", quoted)
		}
		oldSees := compare(`SELECT 'vuln-intel://nvd/cve' COLLATE ` + quoted + ` < 'vuln-intel::'`)
		if name == "en_US.utf8" || name == "en_US.UTF-8" {
			if oldSees {
				t.Fatalf("'vuln-intel://nvd/cve' < 'vuln-intel::' is true under COLLATE %s, want false: the old bound cannot see legacy rows there", quoted)
			}
			t.Logf("COLLATE %s exhibits the legacy-bound blind spot and the new bound holds", quoted)
		} else if !oldSees {
			t.Logf("COLLATE %s exhibits the legacy-bound blind spot and the new bound holds", quoted)
		} else {
			t.Logf("COLLATE %s orders punctuation, so the old bound also matches there; the new bound holds", quoted)
		}
	}
	seedScopeGen(t, ctx, db, "vuln-intel://osv/alpine", "vulnerability_intelligence", "vulnerability_intelligence", "gen-coll-1", "", false, "", true)
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, scope_id, generation_id, canonical_key, finding_id, has_payload_finding_id,
    cve_id, advisory_id, package_id, repository_id, subject_digest, impact_status,
    priority_score, source_confidence, suppression_state, payload, owner_scope_id, key_presence
)
VALUES (
    'coll-1', 'vuln-intel://osv/alpine', 'gen-coll-1', 'ck-coll-1', 'f-coll-1', 1, 'CVE-2026-9001', 'ALPINE-CVE-2026-9001', 'pkg:apk/alpine/openssl', '', '', 'affected_exact', 80, '1.0', 'active',
    '{"cve_id":"CVE-2026-9001","advisory_id":"ALPINE-CVE-2026-9001","package_id":"pkg:apk/alpine/openssl","impact_status":"affected_exact","priority_score":80,"finding_id":"f-coll-1","suppression_state":"active"}'::jsonb, '', 1
)
ON CONFLICT (fact_id) DO NOTHING`); err != nil {
		t.Fatalf("seed collation probe support row: %v", err)
	}
	var matched int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM supply_chain_impact_finding_supports
WHERE scope_id >= 'vuln-intel://'
  AND scope_id < 'vuln-intem'
  AND scope_id LIKE 'vuln-intel://%'`).Scan(&matched); err != nil {
		t.Fatalf("count range-matched supports: %v", err)
	}
	if matched != 1 {
		t.Fatalf("range-matched supports = %d, want 1: the shipped pair-selection range must see vuln-intel:// rows under the live collation", matched)
	}
}

// TestRetractLegacyVulnIntelChunkCapDrainsAcrossCallsLive is the P1 #3 proof:
// a pair holding more rows than one call's budget drains across repeated
// bounded calls — never more than rowLimit rows in one call — and the sweep
// reports Complete only when the pair is empty.
func TestRetractLegacyVulnIntelChunkCapDrainsAcrossCallsLive(t *testing.T) {
	ctx, db := openStage2B1LiveDB(t, "s2b3_legacy_retract_chunkcap")
	store := supplychainindex.NewStore(postgres.SQLDB{DB: db})
	markCutoverReady(t, ctx, db, store)
	seedScopeGen(t, ctx, db, "vuln-intel://chunk/big", "vulnerability_intelligence", "vulnerability_intelligence", "gen-big", "", false, "", true)
	const seeded = 2500
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, scope_id, generation_id, canonical_key, finding_id, has_payload_finding_id,
    cve_id, advisory_id, package_id, repository_id, subject_digest, impact_status,
    priority_score, source_confidence, suppression_state, payload, owner_scope_id, key_presence
)
SELECT 'chunk-' || g::text, 'vuln-intel://chunk/big', 'gen-big',
       'ck-chunk-' || g::text, 'f-chunk-' || g::text, 1, 'CVE-2026-9100', 'CHUNK-9100',
       'pkg:chunk/dep-' || (g % 50)::text, '', '', 'affected_exact', 80, '1.0', 'active',
       '{"cve_id":"CVE-2026-9100","advisory_id":"CHUNK-9100","impact_status":"affected_exact","priority_score":80}'::jsonb,
       '', 1
FROM generate_series(1, 2500) g
ON CONFLICT (fact_id) DO NOTHING`); err != nil {
		t.Fatalf("seed chunk-cap supports rows: %v", err)
	}
	var total int64
	drained := false
	for i := 0; i < 10; i++ {
		res, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, 50, 1000)
		if err != nil {
			t.Fatalf("RetractLegacyVulnIntelSupportsBatch() call %d error = %v", i, err)
		}
		if res.RowsDeleted > 1000 {
			t.Fatalf("call %d deleted %d rows, want at most rowLimit 1000 in one call", i, res.RowsDeleted)
		}
		total += res.RowsDeleted
		if res.Complete {
			drained = true
			if res.ScopesDrained != 1 {
				t.Fatalf("final ScopesDrained = %d, want 1 drained pair", res.ScopesDrained)
			}
			break
		}
	}
	if !drained {
		t.Fatal("oversized pair did not drain across bounded calls")
	}
	if total != seeded {
		t.Fatalf("deleted total = %d, want %d seeded rows", total, seeded)
	}
	var left, staged int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'vuln-intel://%'`).Scan(&left); err != nil {
		t.Fatalf("count remaining legacy supports: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND source = 'fact_retract'`).Scan(&staged); err != nil {
		t.Fatalf("count staged dirty keys: %v", err)
	}
	if left != 0 || staged == 0 {
		t.Fatalf("chunked drain left = (supports:%d, staged:%d), want (0, >=1)", left, staged)
	}
}

// drainWinnersKeyed runs the production keyed winners tick until the dirty
// log drains, failing on a skipped tick or an undrained log.
func drainWinnersKeyed(tb testing.TB, ctx context.Context, winners supplywinners.SupplyChainImpactWinnersStore) {
	tb.Helper()
	for i := 0; i < 20; i++ {
		res, err := winners.ResweepWinnersKeyed(ctx)
		if err != nil {
			tb.Fatalf("ResweepWinnersKeyed() error = %v", err)
		}
		if res.Skipped {
			tb.Fatal("ResweepWinnersKeyed() skipped: another resweep is in flight on a test-owned database")
		}
		if res.Remaining == 0 {
			return
		}
	}
	tb.Fatal("winners dirty log did not drain after 20 keyed ticks")
}

// TestRetractLegacyVulnIntelKeyedTickConvergesLive is the P1 #3 winners
// proof: after the bounded retraction stages fact_retract marks, the keyed
// winners tick (not a full resweep) retires the EMPTY_OWNER legacy winner
// and keeps the active asset copies.
func TestRetractLegacyVulnIntelKeyedTickConvergesLive(t *testing.T) {
	ctx, db := openStage2B1LiveDB(t, "s2b3_legacy_retract_keyed")
	sqldb := postgres.SQLDB{DB: db}
	store := supplychainindex.NewStore(sqldb)
	winners := supplywinners.SupplyChainImpactWinnersStore{DB: sqldb}
	drainWinnersKeyed(t, ctx, winners)
	markCutoverReady(t, ctx, db, store)
	seedLegacyVulnIntelSupports(t, ctx, db)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 3 || !res.Complete {
		t.Fatalf("result = %+v, want {RowsDeleted:3 Complete:true}", res)
	}
	var staged int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND source = 'fact_retract'`).Scan(&staged); err != nil {
		t.Fatalf("count staged dirty keys: %v", err)
	}
	if staged == 0 {
		t.Fatal("retraction staged zero winners dirty keys, want >= 1 fact_retract mark")
	}
	drainWinnersKeyed(t, ctx, winners)
	var emptyOwner, vulnIntelWinners, imgWinners, repoWinners int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = ''`).Scan(&emptyOwner); err != nil {
		t.Fatalf("count EMPTY_OWNER winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE LEFT(winner_scope_id, 13) = 'vuln-intel://'`).Scan(&vulnIntelWinners); err != nil {
		t.Fatalf("count vuln-intel winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = 'image:alpine:3.19'`).Scan(&imgWinners); err != nil {
		t.Fatalf("count image winners: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE owner_scope_id = 'git-repository-scope:repository:svc'`).Scan(&repoWinners); err != nil {
		t.Fatalf("count repo winners: %v", err)
	}
	if emptyOwner != 0 || vulnIntelWinners != 0 || imgWinners != 1 || repoWinners != 1 {
		t.Fatalf("keyed winners = (empty:%d, vuln-intel:%d, img:%d, repo:%d), want (0, 0, 1, 1)",
			emptyOwner, vulnIntelWinners, imgWinners, repoWinners)
	}
}

// TestRetractLegacyVulnIntelRefusesWhenNotReadyLive proves the fail-closed
// gate on a live database: without converged cutover markers the sweep
// refuses and leaves legacy rows untouched.
func TestRetractLegacyVulnIntelRefusesWhenNotReadyLive(t *testing.T) {
	ctx, db := openStage2B1LiveDB(t, "s2b3_legacy_retract_neg")
	store := supplychainindex.NewStore(postgres.SQLDB{DB: db})
	seedLegacyVulnIntelSupports(t, ctx, db)
	if _, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, 50, 1000); err == nil {
		t.Fatal("RetractLegacyVulnIntelSupportsBatch() succeeded without cutover readiness, want refusal")
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'vuln-intel://%'`).Scan(&left); err != nil {
		t.Fatalf("count untouched legacy supports: %v", err)
	}
	if left != 3 {
		t.Fatalf("legacy supports left = %d, want 3 untouched rows", left)
	}
}
