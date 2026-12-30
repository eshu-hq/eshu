// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
)

func seedCutoverBenchmarkWorkload(tb testing.TB, ctx context.Context, db *sql.DB, repoCount, sbomCount, osCount, coldAdvisoryCount int) {
	tb.Helper()
	// Hot npm/pypi/CPE/Alpine catalog scope.
	seedScopeGen(tb, ctx, db, "vuln-intel://hot/bundle", "vulnerability_intelligence", "vulnerability_intelligence", "gen-hot-1", "", false, "", true)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "cve-hot-npm", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7001", "advisory_id": "GHSA-hot1-0001-0001", "source": "ghsa", "cvss_score": 8.8, "severity": "HIGH",
	}, false)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "aff-hot-npm", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7001", "advisory_id": "GHSA-hot1-0001-0001", "source": "ghsa",
		"ecosystem": "npm", "package_name": "lodash", "package_id": "npm://registry.npmjs.org/lodash", "purl": "pkg:npm/lodash",
		"vulnerable_range": "< 4.17.21", "patched_version": "4.17.21",
	}, false)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "cve-hot-cpe", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7002", "advisory_id": "CVE-2026-7002", "source": "nvd", "cvss_score": 7.5, "severity": "HIGH",
	}, false)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "aff-hot-cpe", chain.VulnerabilityAffectedProductFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7002", "advisory_id": "CVE-2026-7002", "source": "nvd",
		"criteria": "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*", "vulnerable": true, "version_end_excluding": "2.0.0",
	}, false)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "cve-hot-alp", chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7003", "advisory_id": "ALPINE-CVE-2026-7003", "source": "alpine", "cvss_score": 8.6, "severity": "HIGH",
	}, false)
	seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", "aff-hot-alp", chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
		"cve_id": "CVE-2026-7003", "advisory_id": "ALPINE-CVE-2026-7003", "source": "alpine",
		"ecosystem": "os", "package_name": "openssl", "package_id": "pkg:apk/alpine/openssl", "purl": "pkg:apk/alpine/openssl?distro=alpine-3.19",
		"apk_affected_range": map[string]any{"fixed_version": "3.1.4-r2", "release": "3.19"},
	}, false)

	// Cold unrelated advisories in the same hot bundle to emulate realistic catalog width.
	for i := range coldAdvisoryCount {
		cve := fmt.Sprintf("CVE-2026-8%03d", i)
		adv := fmt.Sprintf("GHSA-cold-%04d-0001", i)
		pkg := fmt.Sprintf("cold-pkg-%03d", i)
		seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", fmt.Sprintf("cve-cold-%03d", i), chain.VulnerabilityCVEFactKind, "vulnerability_intelligence", map[string]any{
			"cve_id": cve, "advisory_id": adv, "source": "ghsa", "cvss_score": 5.5, "severity": "MEDIUM",
		}, false)
		seedFact(tb, ctx, db, "vuln-intel://hot/bundle", "gen-hot-1", fmt.Sprintf("aff-cold-%03d", i), chain.VulnerabilityAffectedPackageFactKind, "vulnerability_intelligence", map[string]any{
			"cve_id": cve, "advisory_id": adv, "source": "ghsa",
			"ecosystem": "npm", "package_name": pkg, "package_id": "npm://registry.npmjs.org/" + pkg, "purl": "pkg:npm/" + pkg,
			"vulnerable_range": "< 2.0.0", "patched_version": "2.0.0",
		}, false)
	}

	// Seed multi-repo git scopes (half referencing hot lodash, half unrelated noise).
	for i := range repoCount {
		sc := fmt.Sprintf("git-repository-scope:repository:bench-repo-%03d", i)
		gen := fmt.Sprintf("gen-br-%03d", i)
		repoID := fmt.Sprintf("repository:bench-repo-%03d", i)
		seedScopeGen(tb, ctx, db, sc, "repository", "git", gen, fmt.Sprintf("sha-%03d", i), false, "", true)
		seedFact(tb, ctx, db, sc, gen, fmt.Sprintf("repo-f-%03d", i), "repository", "git", map[string]any{
			"repo_id": repoID, "name": fmt.Sprintf("bench-repo-%03d", i),
		}, false)
		depName := "lodash"
		if i%2 == 1 {
			depName = fmt.Sprintf("unrelated-lib-%03d", i)
		}
		seedFact(tb, ctx, db, sc, gen, fmt.Sprintf("dep-f-%03d", i), factload.FactKindContentEntity, "git", map[string]any{
			"repo_id": repoID, "relative_path": "package-lock.json",
			"entity_type": "Variable", "entity_name": depName,
			"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "installed_version": "4.17.20", "lockfile": true},
		}, false)
		// Seed a work item so legacy fan-out reopens real fact_work_items rows.
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    visible_at, created_at, updated_at, payload
)
VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'succeeded', 1, NOW(), NOW(), NOW(), '{}'::jsonb)
ON CONFLICT (work_item_id) DO NOTHING`, fmt.Sprintf("wi-br-%03d", i), sc, gen); err != nil {
			tb.Fatalf("seed work item %s: %v", sc, err)
		}
	}

	// Seed SBOM scopes with CPE + PURL.
	for i := range sbomCount {
		sc := fmt.Sprintf("sbom://acme/bench-sbom-%03d", i)
		gen := fmt.Sprintf("gen-bs-%03d", i)
		seedScopeGen(tb, ctx, db, sc, "sbom", "sbom_attestation", gen, "", false, "", true)
		seedFact(tb, ctx, db, sc, gen, fmt.Sprintf("sbom-c-%03d", i), chain.SBOMComponentFactKind, "sbom_attestation", map[string]any{
			"document_id": fmt.Sprintf("doc-bs-%03d", i),
			"package_id":  "npm://registry.npmjs.org/lodash",
			"purl":        "pkg:npm/lodash@4.17.20",
			"cpe":         "cpe:2.3:a:acme:widget:1.5.0:*:*:*:*:*:*:*",
			"version":     "1.5.0",
		}, false)
	}

	// Seed non-derived OS image scopes.
	for i := range osCount {
		sc := fmt.Sprintf("image:alpine:bench-%03d", i)
		gen := fmt.Sprintf("gen-bo-%03d", i)
		seedScopeGen(tb, ctx, db, sc, "image", "scanner_worker", gen, "", false, "", true)
		seedFact(tb, ctx, db, sc, gen, fmt.Sprintf("os-f-%03d", i), chain.VulnerabilityOSPackageFactKind, "scanner_worker", map[string]any{
			"distro": "alpine", "distro_version": "3.19", "package_manager": "apk", "name": "openssl", "arch": "x86_64",
			"repository_class": "vendor", "vendor_advisory_source": "alpine", "installed_version_raw": "3.1.4-r1",
			"purl": "pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19",
		}, false)
	}

	if _, err := db.ExecContext(ctx, `ANALYZE`); err != nil {
		tb.Fatalf("ANALYZE after seed: %v", err)
	}
}

// TestStage2B1CutoverWorkAndExplainLive proves on live PG18:
//  1. every cutover pass takes the cutover path: no fan-out holder read or
//     reopen, no cross-scope authorized evidence load, no derived finding
//     (its retraction of legacy rows is expected and not counted);
//  2. every legacy vuln-intel:// pass does all three, so (1) is not vacuous;
//  3. EXPLAIN (ANALYZE, BUFFERS) confirms index usage on vuln_catalog_*_index,
//     asset_*_keys, supply_chain_impact_winners_cve_owner_idx (migration 431),
//     supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx (migration 432),
//     and fact_work_items_supply_chain_stage2b1_backfill_active_idx (migration 433).
//
// Wall time and the legacy/cutover ratio are logged, not gated: on a shared
// runner the ratio moves with host load while the work does not (#12562).
func TestStage2B1CutoverWorkAndExplainLive(t *testing.T) {
	ctx, database := openStage2B1LiveDB(t, "s2b1_bench")
	seedCutoverBenchmarkWorkload(t, ctx, database, 60, 15, 15, 25)

	sqldb := postgres.SQLDB{DB: database}
	legacyHandler, idxStore, rawFanOut := newImpactHandler(database, nil, false, false, false)
	legacyWork := instrumentImpactHandler(t, &legacyHandler, rawFanOut)

	// Seed initial legacy pass so supports & canonical winners are populated (realistic warm state).
	// The warm pass is read once to reset the counters.
	legacyWork(runImpactIntent(t, ctx, database, legacyHandler, "vuln-intel://hot/bundle", "gen-hot-1", nil))
	rebuildWinners(t, ctx, database)

	// Populate Stage 2B-1 indexes via BackfillRunner + owner_scope_fill_v2 + dirty-trigger drain and ANALYZE so PG18 planner sees real statistics.
	runStage2B1BackfillAndDrain(t, ctx, database, idxStore, 50)
	if ready, err := idxStore.IsCutoverReady(ctx); err != nil || !ready {
		t.Fatalf("IsCutoverReady = (%v, %v), want (true, nil)", ready, err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE vuln_catalog_package_index, vuln_catalog_cpe_index, asset_dependency_keys, asset_cpe_keys, supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("ANALYZE indexes: %v", err)
	}

	cutoverHandler, _, rawCutoverFanOut := newImpactHandler(database, nil, true, true, true)
	cutoverWork := instrumentImpactHandler(t, &cutoverHandler, rawCutoverFanOut)

	// Alternating A/B over 3 rounds (legacy vs cutover) on identical hot-advisory
	// scope. Each cutover pass retracts the legacy findings, so the next legacy
	// pass writes them again and has a change to fan out.
	const rounds = 3
	var legacyTotal, cutoverTotal time.Duration

	for r := range rounds {
		// Legacy A
		legID := fmt.Sprintf("bench-legacy-%d", r)
		legClaim := seedClaimedWorkItem(t, ctx, database, legID, "vuln-intel://hot/bundle", "gen-hot-1")
		start := time.Now()
		legRes, err := legacyHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     legID,
			Domain:       reducercontract.DomainSupplyChainImpact,
			ScopeID:      "vuln-intel://hot/bundle",
			GenerationID: "gen-hot-1",
			SourceSystem: "vulnerability_intelligence",
			ClaimedAt:    &legClaim,
		})
		if err != nil {
			t.Fatalf("legacy round %d: %v", r, err)
		}
		legacyElapsed := time.Since(start)
		legacyTotal += legacyElapsed

		// Cutover B
		cutID := fmt.Sprintf("bench-cutover-%d", r)
		cutClaim := seedClaimedWorkItem(t, ctx, database, cutID, "vuln-intel://hot/bundle", "gen-hot-1")
		start = time.Now()
		cutRes, err := cutoverHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     cutID,
			Domain:       reducercontract.DomainSupplyChainImpact,
			ScopeID:      "vuln-intel://hot/bundle",
			GenerationID: "gen-hot-1",
			SourceSystem: "vulnerability_intelligence",
			ClaimedAt:    &cutClaim,
		})
		if err != nil {
			t.Fatalf("cutover round %d: %v", r, err)
		}
		cutoverElapsed := time.Since(start)
		cutoverTotal += cutoverElapsed

		legacy, cutover := legacyWork(legRes), cutoverWork(cutRes)
		t.Logf("round %d:\n  legacy=%v %+v\n  cutover=%v %+v", r, legacyElapsed, legacy, cutoverElapsed, cutover)
		if legacy.fanOutCalls == 0 || legacy.evidenceLoads == 0 || legacy.derivedFindings == 0 || legacy.cutoverMode != 0 {
			t.Errorf("round %d: legacy control = %+v, want fan-out calls, evidence loads and derived findings > 0 and cutover mode 0", r, legacy)
		}
		if want := (passWork{cutoverMode: 1}); cutover != want {
			t.Errorf("round %d: cutover work = %+v, want %+v (no fan-out call, no authorized evidence load, no derived finding)", r, cutover, want)
		}
	}

	t.Logf("A/B cutover wall time (%d rounds, 60 repos + 15 SBOMs + 15 OS + 28 advisories, logged only): legacy=%v cutover=%v ratio=%.2fx",
		rounds, legacyTotal, cutoverTotal, float64(legacyTotal)/float64(cutoverTotal))

	// Seed 2000 catalog/winner noise rows + 5000 sbom.component + 500 attestation attachments + 5000 succeeded & 5000 active (pending/retrying) fact_work_items rows + 5000 advisory dirty-trigger rows
	// so the default PG18 planner exercises real production partial/btree indexes with zero enable_seqscan hacks.
	const hotDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		 SELECT format('git-repository-scope:repository:plan-noise-%04s', g), 'repository', 'git', format('git-repository-scope:repository:plan-noise-%04s', g), 'git', 'p0', NOW(), NOW(), 'active', NULL, '{}'::jsonb
		 FROM generate_series(0, 1999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO asset_dependency_keys (asset_scope_id, generation_id, key_kind, ecosystem, lookup_key)
		 SELECT format('git-repository-scope:repository:plan-noise-%04s', g), 'g-noise', 'manifest_name', 'npm', format('npm:noise-pkg-%04s', g)
		 FROM generate_series(0, 1999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO asset_cpe_keys (asset_scope_id, generation_id, cpe_product_key, cpe, version)
		 SELECT format('git-repository-scope:repository:plan-noise-%04s', g), 'g-noise', format('a:noise:prod-%04s', g), format('cpe:2.3:a:noise:prod-%04s:1.0.0:*:*:*:*:*:*:*', g), '1.0.0'
		 FROM generate_series(0, 1999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO vuln_catalog_package_index (scope_id, generation_id, fact_id, cve_id, advisory_id, key_kind, ecosystem, lookup_key, source)
		 SELECT 'vuln-intel://hot/bundle', 'gen-hot-1', format('f-noise-%04s', g), format('CVE-2025-%04s', g), format('CVE-2025-%04s', g), 'manifest_name', 'npm', format('npm:noise-pkg-%04s', g), 'ghsa'
		 FROM generate_series(0, 1999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO vuln_catalog_cpe_index (scope_id, generation_id, fact_id, cve_id, advisory_id, cpe_product_key, criteria, unbounded_wildcard)
		 SELECT 'vuln-intel://hot/bundle', 'gen-hot-1', format('fc-noise-%04s', g), format('CVE-2025-%04s', g), format('CVE-2025-%04s', g), format('a:noise:prod-%04s', g), format('cpe:2.3:a:noise:prod-%04s:*:*:*:*:*:*:*:*', g), FALSE
		 FROM generate_series(0, 1999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO supply_chain_impact_canonical_winners (
		     canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, source_count,
		     impact_status, ecosystem, severity_bucket, repository_id, cve_id, advisory_id, package_id,
		     subject_digest, image_ref, priority_bucket, detection_profile, observed_version, match_reason,
		     suppression_state, materialized_at, payload, source_confidence, owner_scope_id
		 )
		 SELECT format('ck-noise-%04s', g), format('ck-noise-%04s', g), format('git-repository-scope:repository:plan-noise-%04s', g),
		        format('ck-noise-%04s', g), 50, 1, 'affected_exact', 'npm', 'medium',
		        format('git-repository-scope:repository:plan-noise-%04s', g), format('CVE-2025-%04s', g), format('CVE-2025-%04s', g),
		        'npm://x', '', '', 'p2', 'manifest', '1.0', 'range', 'active', NOW(), '{}'::jsonb, '1.0',
		        format('git-repository-scope:repository:plan-noise-%04s', g)
		 FROM generate_series(0, 1999) AS g ON CONFLICT (canonical_key) DO NOTHING`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		 VALUES ('sbom://plan-hot', 'sbom', 'sbom_attestation', 'sbom://plan-hot', 'sbom_attestation', 'p0', NOW(), NOW(), 'active', 'gen-sbom-plan', '{}'::jsonb)
		 ON CONFLICT (scope_id) DO UPDATE SET status = 'active', active_generation_id = 'gen-sbom-plan'`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		 VALUES ('gen-sbom-plan', 'sbom://plan-hot', 'poll', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)
		 ON CONFLICT (generation_id) DO NOTHING`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, fencing_token)
		 SELECT 'sbom-comp-noise-' || lpad(g::text, 5, '0'), 'sbom://plan-hot', 'gen-sbom-plan', 'sbom.component', fact_domain_family('sbom.component'), 'sbom-comp-noise-' || lpad(g::text, 5, '0'), 'sbom_attestation', 'sbom-comp-noise-' || lpad(g::text, 5, '0'), NOW(), NOW(), FALSE,
		        jsonb_build_object('document_id', 'doc-noise-' || lpad((g%500)::text, 4, '0'), 'package_id', 'npm://registry.npmjs.org/n-' || g::text, 'purl', 'pkg:npm/n-' || g::text, 'cpe', 'cpe:2.3:a:noise:n' || (g%100)::text || ':1.0:*:*:*:*:*:*:*'), 0
		 FROM generate_series(0, 4999) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, fencing_token)
		 SELECT 'sbom-att-noise-' || lpad(g::text, 4, '0'), 'sbom://plan-hot', 'gen-sbom-plan', 'reducer_sbom_attestation_attachment', fact_domain_family('reducer_sbom_attestation_attachment'), 'sbom-att-noise-' || lpad(g::text, 4, '0'), 'reducer', 'sbom-att-noise-' || lpad(g::text, 4, '0'), NOW(), NOW(), FALSE,
		        jsonb_build_object('document_id', 'doc-noise-' || lpad(g::text, 4, '0'), 'subject_digest', CASE WHEN g = 0 THEN '` + hotDigest + `' ELSE 'sha256:' || lpad(to_hex(g), 64, '0') END, 'attachment_status', 'attached_verified'), 0
		 FROM generate_series(0, 499) AS g ON CONFLICT DO NOTHING`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		 SELECT format('g-wi-noise-%05s', g), 'sbom://plan-hot', 'poll', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb
		 FROM generate_series(0, 4999) AS g ON CONFLICT (generation_id) DO NOTHING`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, created_at, updated_at, payload)
		 SELECT format('wi-plan-noise-%05s', g), 'sbom://plan-hot', format('g-wi-noise-%05s', g), 'reducer', 'supply_chain_impact', 'succeeded', 1, NOW(), NOW(), NOW(), '{}'::jsonb
		 FROM generate_series(0, 4999) AS g ON CONFLICT (work_item_id) DO NOTHING`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		 SELECT format('g-wi-active-noise-%05s', g), 'sbom://plan-hot', 'poll', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb
		 FROM generate_series(0, 4999) AS g ON CONFLICT (generation_id) DO NOTHING`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, created_at, updated_at, payload)
		 SELECT format('wi-active-noise-%05s', g), 'sbom://plan-hot', format('g-wi-active-noise-%05s', g), 'reducer', 'supply_chain_impact',
		        CASE WHEN g % 2 = 0 THEN 'pending' ELSE 'retrying' END, 1, NOW(), NOW(), NOW(), '{}'::jsonb
		 FROM generate_series(0, 4999) AS g ON CONFLICT (work_item_id) DO NOTHING`,
		`INSERT INTO supply_chain_impact_asset_dirty_triggers (asset_scope_id, dirty_version, trigger_reason, source_scope_id)
		 SELECT format('git-repository-scope:repository:dt-noise-%05s', g), 1, 'advisory', 'vuln-intel://nvd/cve'
		 FROM generate_series(0, 4999) AS g ON CONFLICT (asset_scope_id) DO NOTHING`,
		`INSERT INTO supply_chain_impact_finding_supports (fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id, priority_score, source_confidence, suppression_state, cve_id, payload)
		 SELECT format('sup-noise-%04s', g), format('ck-noise-%04s', g), 'sbom://plan-hot', 'gen-sbom-plan', format('ck-noise-%04s', g), 1, 50, '1.0', 'active', format('CVE-2025-%04s', g), '{}'::jsonb
		 FROM generate_series(0, 1999) AS g ON CONFLICT (fact_id) DO NOTHING`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed plan noise: %v", err)
		}
	}
	if _, err := database.ExecContext(ctx, `VACUUM ANALYZE vuln_catalog_package_index, vuln_catalog_cpe_index, asset_dependency_keys, asset_cpe_keys, supply_chain_impact_canonical_winners, supply_chain_impact_finding_supports, fact_records, fact_work_items, ingestion_scopes, supply_chain_impact_asset_dirty_triggers, supply_chain_impact_finding_supports_backfill`); err != nil {
		t.Fatalf("VACUUM ANALYZE: %v", err)
	}

	plans := []struct {
		name                        string
		wantIndexes                 []string
		forbidAnySeqScan            bool
		allowEmptySiblingFactLeaves bool
		forbidSeqScanFrags          []string
		sql                         string
		args                        []any
	}{
		{
			name:             "vuln_catalog_package_index lookup",
			wantIndexes:      []string{"vuln_catalog_package_index_lookup_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.MatchVulnCatalogPackageIndexSQLForTest,
			args:             []any{array.Of([]string{"manifest_name"}), array.Of([]string{"npm"}), array.Of([]string{"npm:lodash"})},
		},
		{
			name:             "vuln_catalog_cpe_index product lookup",
			wantIndexes:      []string{"vuln_catalog_cpe_index_product_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.MatchVulnCatalogCPEIndexSQLForTest,
			args:             []any{array.Of([]string{"a:acme:widget"})},
		},
		{
			name:             "asset_dependency_keys invalidation join",
			wantIndexes:      []string{"asset_dependency_keys_lookup_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.InvalidateAssetsByPackageKeysSQLForTest,
			args:             []any{array.Of([]string{"manifest_name"}), array.Of([]string{"npm"}), array.Of([]string{"npm:lodash"})},
		},
		{
			name:             "asset_cpe_keys invalidation join",
			wantIndexes:      []string{"asset_cpe_keys_product_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.InvalidateAssetsByCPEKeysSQLForTest,
			args:             []any{array.Of([]string{"a:acme:widget"})},
		},
		{
			name:             "winners cve_owner_idx invalidation",
			wantIndexes:      []string{"supply_chain_impact_winners_cve_owner_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.InvalidateAssetsByWinnersCVESQLForTest,
			args:             []any{array.Of([]string{"CVE-2026-7001"})},
		},
		{
			name:             "supports cve_scope_gen_idx invalidation",
			wantIndexes:      []string{"supply_chain_impact_finding_supports_cve_scope_gen_idx"},
			forbidAnySeqScan: true,
			sql:              supplychainindex.InvalidateAssetsBySupportsCVESQLForTest,
			args:             []any{array.Of([]string{"CVE-2026-7001"})},
		},
		{
			// Post-522 the served rows live on one leaf only; the query
			// carries no domain_family predicate, so the planner still
			// probes the other (empty) leaves with zero-row sequential
			// scans. The contract is that the populated leaf is
			// index-served: reducer_derived holds the attestation rows.
			name:                        "oci attached document ids partial index",
			wantIndexes:                 []string{"fact_records_sbom_attestation_attachments_subject_idx"},
			forbidAnySeqScan:            true,
			allowEmptySiblingFactLeaves: true,
			forbidSeqScanFrags: []string{
				"Seq Scan on fact_records_reducer_derived",
			},
			sql:  supplychainindex.LoadAttachedDocumentIDsByDigestSQLForTest,
			args: []any{array.Of([]string{hotDigest})},
		},
		{
			// Same partitioned shape: supply_chain holds the sbom rows.
			name:                        "sbom components by document partial index",
			wantIndexes:                 []string{"fact_records_sbom_component_document_id_idx"},
			forbidAnySeqScan:            true,
			allowEmptySiblingFactLeaves: true,
			forbidSeqScanFrags: []string{
				"Seq Scan on fact_records_supply_chain",
			},
			sql:  supplychainindex.LoadActiveSBOMComponentsByDocSQLForTest,
			args: []any{array.Of([]string{"doc-noise-0000"})},
		},
		{
			name: "cutover readiness partial indexes (432 & 433)",
			wantIndexes: []string{
				"supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx",
				"fact_work_items_supply_chain_stage2b1_backfill_active_idx",
			},
			forbidSeqScanFrags: []string{
				"Seq Scan on supply_chain_impact_asset_dirty_triggers",
				"Seq Scan on fact_work_items",
			},
			sql:  supplychainindex.CutoverPrereqsReadySQLForTest,
			args: nil,
		},
		{
			name: "pending stage2b1 backfill partial indexes (432 & 433)",
			wantIndexes: []string{
				"supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx",
				"fact_work_items_supply_chain_stage2b1_backfill_active_idx",
			},
			forbidSeqScanFrags: []string{
				"Seq Scan on supply_chain_impact_asset_dirty_triggers",
				"Seq Scan on fact_work_items",
			},
			sql:  supplychainindex.HasPendingStage2B1BackfillWorkSQLForTest,
			args: nil,
		},
	}
	// Post-522, queries without a domain_family predicate still probe empty
	// sibling fact_records_* leaves with zero-row Seq Scans. Non-fact_records
	// tables and the owning fact_records_<family> leaf remain strictly
	// forbidden from any Seq Scan.
	for _, p := range plans {
		plan := explainAnalyze(t, ctx, database, p.sql, p.args...)
		t.Logf("EXPLAIN (%s):\n%s", p.name, plan)
		for _, wantIdx := range p.wantIndexes {
			if !strings.Contains(plan, wantIdx) {
				t.Errorf("EXPLAIN (%s) did not use %s:\n%s", p.name, wantIdx, plan)
			}
		}
		if p.forbidAnySeqScan {
			for line := range strings.Lines(plan) {
				if !strings.Contains(line, "Seq Scan on ") || strings.Contains(line, "never executed") {
					continue
				}
				if p.allowEmptySiblingFactLeaves && strings.Contains(line, "Seq Scan on fact_records_") && strings.Contains(line, "rows=0 loops=") {
					continue
				}
				if p.allowEmptySiblingFactLeaves && strings.Contains(line, "Seq Scan on fact_records_") && strings.Contains(line, "rows=0.00 loops=") {
					continue
				}
				t.Errorf("EXPLAIN (%s) unexpectedly fell back to Seq Scan (%s):\n%s", p.name, strings.TrimSpace(line), plan)
			}
		}
		for _, frag := range p.forbidSeqScanFrags {
			if strings.Contains(plan, frag) {
				t.Errorf("EXPLAIN (%s) unexpectedly fell back to %s:\n%s", p.name, frag, plan)
			}
		}
	}
	_ = sqldb
}

func BenchmarkStage2B1CutoverVsLegacyLive(b *testing.B) {
	ctx, database := openStage2B1LiveDB(b, "s2b1_bmark")
	seedCutoverBenchmarkWorkload(b, ctx, database, 40, 10, 10, 20)

	legacyHandler, idxStore, _ := newImpactHandler(database, nil, false, false, false)
	runImpactIntent(b, ctx, database, legacyHandler, "vuln-intel://hot/bundle", "gen-hot-1", nil)
	rebuildWinners(b, ctx, database)

	runStage2B1BackfillAndDrain(b, ctx, database, idxStore, 50)
	cutoverHandler, _, _ := newImpactHandler(database, nil, true, true, true)

	b.Run("LegacyVulnIntelPass", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			id := fmt.Sprintf("b-leg-%d", i)
			cl := seedClaimedWorkItem(b, ctx, database, id, "vuln-intel://hot/bundle", "gen-hot-1")
			b.StartTimer()
			if _, err := legacyHandler.Handle(ctx, reducercontract.Intent{
				IntentID: id, Domain: reducercontract.DomainSupplyChainImpact,
				ScopeID: "vuln-intel://hot/bundle", GenerationID: "gen-hot-1", SourceSystem: "vulnerability_intelligence",
				ClaimedAt: &cl,
			}); err != nil {
				b.Fatalf("legacy: %v", err)
			}
		}
	})
	b.Run("Stage2BCutoverPass", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			id := fmt.Sprintf("b-cut-%d", i)
			cl := seedClaimedWorkItem(b, ctx, database, id, "vuln-intel://hot/bundle", "gen-hot-1")
			b.StartTimer()
			if _, err := cutoverHandler.Handle(ctx, reducercontract.Intent{
				IntentID: id, Domain: reducercontract.DomainSupplyChainImpact,
				ScopeID: "vuln-intel://hot/bundle", GenerationID: "gen-hot-1", SourceSystem: "vulnerability_intelligence",
				ClaimedAt: &cl,
			}); err != nil {
				b.Fatalf("cutover: %v", err)
			}
		}
	})
}

var _ = facts.Envelope{}
