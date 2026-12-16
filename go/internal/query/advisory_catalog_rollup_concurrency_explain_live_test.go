// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11492 disposable PostgreSQL proof of concurrent dirty-scope trigger/drain contention safety and EXPLAIN (ANALYZE, BUFFERS) index engagement on advisory_catalog_rollup and advisory_catalog_rollup_packages
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func TestAdvisoryCatalogRollupConcurrencyAndExplainLive(t *testing.T) {
	ctx, db, now := readinessScopeLiveDatabase(t)
	store := rollup.NewStore(db)
	store.BatchSize = 500

	seedRollupScaleCatalogFacts(t, ctx, db, now)

	if _, err := store.RunFullSweep(ctx); err != nil {
		t.Fatalf("scale RunFullSweep: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		ANALYZE fact_records;
		ANALYZE ingestion_scopes;
		ANALYZE scope_generations;
		ANALYZE advisory_catalog_rollup;
		ANALYZE advisory_catalog_rollup_packages;
	`); err != nil {
		t.Fatalf("ANALYZE tables: %v", err)
	}

	// 0. Same-corpus BEFORE baseline (ListCatalogQuery on the exact same 5,201-advisory seed)
	// and FullSweepStreamQuery batch 1 / cursor continuation EXPLAIN (ANALYZE, BUFFERS).
	for _, base := range []struct {
		name string
		args []any
	}{
		{name: "BEFORE ListCatalogQuery unfiltered first page", args: []any{"", "", "", false, 0.0, "", 21}},
		{name: "BEFORE ListCatalogQuery selective ecosystem erlang", args: []any{"", "erlang", "", false, 0.0, "", 21}},
		{name: "BEFORE ListCatalogQuery cve prefix CVE-2026-0001", args: []any{"", "", "CVE-2026-0001", false, 0.0, "", 21}},
	} {
		explainPreparedPlan(t, ctx, db, base.name+" (force_custom_plan)", "force_custom_plan", advisory.ListCatalogQuery, base.args...)
	}
	for _, sw := range []struct {
		name   string
		cursor string
	}{
		{name: "FullSweepStreamQuery initial batch", cursor: ""},
		{name: "FullSweepStreamQuery cursor continuation", cursor: "CVE-2026-02500"},
	} {
		explainPreparedPlan(t, ctx, db, sw.name+" (force_custom_plan)", "force_custom_plan", rollup.FullSweepStreamQuery, sw.cursor)
	}

	// 1. Rollup read EXPLAIN (ANALYZE, BUFFERS) under BOTH custom and force_generic_plan.
	readCases := []struct {
		name      string
		filter    advisory.CatalogFilter
		wantIdxs  []string
		forbidSub []string
	}{
		{
			name:     "unfiltered first page",
			filter:   advisory.CatalogFilter{Limit: 21},
			wantIdxs: []string{"advisory_catalog_rollup_order_idx"},
		},
		{
			name:     "cursor continuation",
			filter:   advisory.CatalogFilter{AfterCVSS: 7.5, AfterKey: "CVE-2026-01000", Limit: 21},
			wantIdxs: []string{"advisory_catalog_rollup_order_idx"},
		},
		{
			name:     "kev only",
			filter:   advisory.CatalogFilter{KEVOnly: true, Limit: 21},
			wantIdxs: []string{"advisory_catalog_rollup_kev_order_idx"},
		},
		{
			name:     "severity critical",
			filter:   advisory.CatalogFilter{Severity: "CRITICAL", Limit: 21},
			wantIdxs: []string{"advisory_catalog_rollup_severity_order_idx"},
		},
		{
			name:      "ecosystem selective erlang",
			filter:    advisory.CatalogFilter{Ecosystem: "erlang", Limit: 21},
			wantIdxs:  []string{"advisory_catalog_rollup_ecosystems_gin_idx"},
			forbidSub: []string{"advisory_catalog_rollup_order_idx"},
		},
		{
			name:   "package prefix",
			filter: advisory.CatalogFilter{Query: "pkg:npm/lib-0001", Limit: 21},
			wantIdxs: []string{
				"advisory_catalog_rollup_key_prefix_idx",
				"advisory_catalog_rollup_cve_prefix_idx",
				"advisory_catalog_rollup_ghsa_prefix_idx",
				"advisory_catalog_rollup_packages_token_idx",
			},
			forbidSub: []string{
				"advisory_catalog_rollup_order_idx",
				"Seq Scan on advisory_catalog_rollup k",
				"Seq Scan on advisory_catalog_rollup_packages",
			},
		},
		{
			name:   "cve prefix",
			filter: advisory.CatalogFilter{Query: "CVE-2026-0001", Limit: 21},
			wantIdxs: []string{
				"advisory_catalog_rollup_key_prefix_idx",
				"advisory_catalog_rollup_cve_prefix_idx",
				"advisory_catalog_rollup_ghsa_prefix_idx",
				"advisory_catalog_rollup_packages_token_idx",
			},
			forbidSub: []string{
				"advisory_catalog_rollup_order_idx",
				"Seq Scan on advisory_catalog_rollup k",
				"Seq Scan on advisory_catalog_rollup_packages",
			},
		},
	}
	for _, tc := range readCases {
		sqlText, args := advisory.BuildCatalogRollupQuery(tc.filter)
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := explainPreparedPlan(t, ctx, db, tc.name+" ("+mode+")", mode, sqlText, args...)
			if mode == "force_generic_plan" && len(args) > 1 && !strings.Contains(plan, "$1") {
				t.Fatalf("%s (%s) did not produce a generic plan ($1 absent):\n%s", tc.name, mode, plan)
			}
			for _, wantIdx := range tc.wantIdxs {
				if !strings.Contains(plan, wantIdx) {
					t.Fatalf("%s (%s) did not use %s:\n%s", tc.name, mode, wantIdx, plan)
				}
			}
			for _, bad := range tc.forbidSub {
				if strings.Contains(plan, bad) {
					t.Fatalf("%s (%s) unexpectedly contained %q:\n%s", tc.name, mode, bad, plan)
				}
			}
		}
	}

	// 2. Incremental fact_records recompute & GHSA 1-hop expansion EXPLAIN (P1-1 proof).
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		recompPlan := explainPreparedPlan(
			t, ctx, db, "RecomputeKeysQuery ("+mode+")", mode,
			rollup.RecomputeKeysQuery,
			array.StringArray{"CVE-2026-00001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001"},
		)
		if !strings.Contains(recompPlan, "fact_records_vuln_advisory_key_active_idx") {
			t.Fatalf("RecomputeKeysQuery (%s) did not engage fact_records_vuln_advisory_key_active_idx:\n%s", mode, recompPlan)
		}
		if !strings.Contains(recompPlan, "fact_records_vuln_ghsa_norm_active_idx") {
			t.Fatalf("RecomputeKeysQuery (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", mode, recompPlan)
		}
		// The auto-child stem only counts row-returning probes (see
		// firstPlanMatch): zero-row sibling probes through it are
		// legitimate unpruned shapes.
		if bad := firstPlanMatch(recompPlan, []string{
			"Seq Scan on fact_records",
			"fact_records_scope_generation_idx",
			"fact_records_scope_generation_keyset_idx",
			"_scope_id_generation_id_",
			"fact_records_vulnerability_cve_active_scan_idx",
			"fact_records_vulnerability_affected_package_active_scan_idx",
			"fact_records_vulnerability_known_exploited_active_scan_idx",
		}); bad != "" {
			t.Fatalf("RecomputeKeysQuery (%s) fell back to %q:\n%s", mode, bad, recompPlan)
		}

		expandPlan := explainPreparedPlan(
			t, ctx, db, "ExpandNormsFromActiveFactsSQL ("+mode+")", mode,
			rollup.ExpandNormsFromActiveFactsSQL,
			array.StringArray{"GHSA-BBBB-0000-0001"},
		)
		if !strings.Contains(expandPlan, "fact_records_vuln_ghsa_norm_active_idx") {
			t.Fatalf("ExpandNormsFromActiveFactsSQL (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", mode, expandPlan)
		}
		if bad := firstPlanMatch(expandPlan, []string{
			"Seq Scan on fact_records",
			"fact_records_scope_generation_idx",
			"fact_records_scope_generation_keyset_idx",
			"_scope_id_generation_id_",
			"fact_records_vulnerability_cve_active_scan_idx",
			"fact_records_vulnerability_affected_package_active_scan_idx",
		}); bad != "" {
			t.Fatalf("ExpandNormsFromActiveFactsSQL (%s) fell back to %q:\n%s", mode, bad, expandPlan)
		}
	}

	// 3. P1-1/P1-2 proof: sweep-flight lock refusal, sweep_id fencing, mid-sweep convergence,
	// lock backend termination fence + keep-alive lockCtx cancellation, and external drain
	// sweep_id fencing of a zombie sweep inside the 30s keep-alive window.
	proveSweepFlightLockAndMidSweepConvergence(t, ctx, db, now, store)
	proveSweepLockTerminationFenceAndKeepAliveCancel(t, ctx, db, now)
	proveZombieSweepFencedByExternalDrain(t, ctx, db, now)

	// 4. Concurrent dirty-scope trigger + drain contention proof.
	proveConcurrentDirtyTriggersAndDrain(t, ctx, db, now, store)

	// 5. P1-3 proof: multi-replica Maintainer + real SharedIntentStore lease contention/takeover,
	// 60-scope concurrent producer-consumer drain, and end-to-end HTTP SupplyChainHandler read.
	proveMaintainerLeaseContentionAndProducerConsumerHTTP(t, ctx, db, now)

	// 6. #11857 proof: edge-case parity and un-analyzed expression index EXPLAIN
	// regression guard for 1,000-key batches under custom and generic plans.
	proveRollupRecomputeUnanalyzedIndexProbePlans(t, ctx, db, now)
}

func seedRollupScaleCatalogFacts(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	// Seed 5,000 NVD advisories + 200 GHSA advisories (with lowercase bodies)
	// to exercise realistic planner index selection across rollup and fact_records.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/scale-main", "generation:scale-1")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT
			'scale-cve-' || g,
			'vuln-intel://proof/scale-main',
			'generation:scale-1',
			'vulnerability.cve',
			'scale-cve-' || g,
			'vulnerability_intelligence',
			'scale-cve-' || g,
			$1, $1, FALSE,
			jsonb_build_object(
				'cve_id', 'CVE-2026-' || lpad(g::text, 5, '0'),
				'ghsa_id', 'GHSA-aaaa-' || lpad((g / 100)::text, 4, '0') || '-' || lpad((g % 100)::text, 4, '0'),
				'source', 'nvd',
				'severity_label', CASE WHEN g % 10 = 0 THEN 'CRITICAL' WHEN g % 3 = 0 THEN 'HIGH' ELSE 'MEDIUM' END,
				'cvss_score', round(((g % 100)::numeric / 10.0), 1),
				'published_at', '2026-01-01T00:00:00Z'
			), fact_domain_family('vulnerability.cve')
		FROM generate_series(1, 5000) AS g
	`, now); err != nil {
		t.Fatalf("seed 5000 scale cves: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT
			'scale-pkg-' || g,
			'vuln-intel://proof/scale-main',
			'generation:scale-1',
			'vulnerability.affected_package',
			'scale-pkg-' || g,
			'vulnerability_intelligence',
			'scale-pkg-' || g,
			$1, $1, FALSE,
			jsonb_build_object(
				'cve_id', 'CVE-2026-' || lpad(g::text, 5, '0'),
				'source', 'nvd',
				'ecosystem', CASE WHEN g <= 5 THEN 'erlang' WHEN g % 2 = 0 THEN 'npm' ELSE 'pypi' END,
				'package_id', 'pkg:npm/lib-' || lpad(g::text, 5, '0'),
				'purl', 'pkg:npm/lib-' || lpad(g::text, 5, '0') || '@1.0.0'
			), fact_domain_family('vulnerability.affected_package')
		FROM generate_series(1, 5000) AS g
	`, now); err != nil {
		t.Fatalf("seed 5000 scale pkgs: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT
			'scale-kev-' || g,
			'vuln-intel://proof/scale-main',
			'generation:scale-1',
			'vulnerability.known_exploited',
			'scale-kev-' || g,
			'vulnerability_intelligence',
			'scale-kev-' || g,
			$1, $1, FALSE,
			jsonb_build_object('cve_id', 'CVE-2026-' || lpad(g::text, 5, '0'), 'source', 'cisa'), fact_domain_family('vulnerability.known_exploited')
		FROM generate_series(1, 50) AS g
	`, now); err != nil {
		t.Fatalf("seed 50 scale kevs: %v", err)
	}

	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/scale-ghsa", "generation:scale-ghsa-1")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT
			'scale-ghsa-cve-' || g,
			'vuln-intel://ghsa/reviewed/_window/scale-ghsa',
			'generation:scale-ghsa-1',
			'vulnerability.cve',
			'scale-ghsa-cve-' || g,
			'vulnerability_intelligence',
			'scale-ghsa-cve-' || g,
			$1, $1, FALSE,
			jsonb_build_object(
				'advisory_id', 'GHSA-bbbb-' || lpad((g / 100)::text, 4, '0') || '-' || lpad((g % 100)::text, 4, '0'),
				'ghsa_id', 'GHSA-bbbb-' || lpad((g / 100)::text, 4, '0') || '-' || lpad((g % 100)::text, 4, '0'),
				'source', 'ghsa',
				'modified_at', '2026-10-01T00:00:00Z',
				'severity_label', 'HIGH',
				'cvss_score', 7.4
			), fact_domain_family('vulnerability.cve')
		FROM generate_series(1, 200) AS g
	`, now); err != nil {
		t.Fatalf("seed 200 scale ghsa cves: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT
			'scale-ghsa-pkg-' || g,
			'vuln-intel://ghsa/reviewed/_window/scale-ghsa',
			'generation:scale-ghsa-1',
			'vulnerability.affected_package',
			'scale-ghsa-pkg-' || g,
			'vulnerability_intelligence',
			'scale-ghsa-pkg-' || g,
			$1, $1, FALSE,
			jsonb_build_object(
				'advisory_id', 'GHSA-bbbb-' || lpad((g / 100)::text, 4, '0') || '-' || lpad((g % 100)::text, 4, '0'),
				'ghsa_id', 'GHSA-bbbb-' || lpad((g / 100)::text, 4, '0') || '-' || lpad((g % 100)::text, 4, '0'),
				'source', 'ghsa',
				'ecosystem', 'npm',
				'package_id', 'pkg:npm/ghsa-lib-' || lpad(g::text, 4, '0')
			), fact_domain_family('vulnerability.affected_package')
		FROM generate_series(1, 200) AS g
	`, now); err != nil {
		t.Fatalf("seed 200 scale ghsa pkgs: %v", err)
	}

	// Seed a superseded GHSA copy across two active scopes for the same GHSA id
	// (both copies carry vulnerability.cve and vulnerability.affected_package) so
	// RecomputeKeysQuery exercises every GHSA newest-copy keep branch during EXPLAIN.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/scale-ghsa-old", "generation:scale-ghsa-old-1")
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/scale-ghsa-new", "generation:scale-ghsa-new-1")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		VALUES
			('scale-ghsa-sup-cve-old', 'vuln-intel://ghsa/reviewed/_window/scale-ghsa-old', 'generation:scale-ghsa-old-1',
			 'vulnerability.cve', 'scale-ghsa-sup-cve-old', 'vulnerability_intelligence', 'scale-ghsa-sup-cve-old',
			 $1, $1, FALSE,
			 jsonb_build_object('advisory_id', 'GHSA-cccc-0000-0001', 'ghsa_id', 'GHSA-cccc-0000-0001', 'source', 'ghsa',
			                    'modified_at', '2026-09-01T00:00:00Z', 'severity_label', 'MEDIUM', 'cvss_score', 5.5), fact_domain_family('vulnerability.cve')),
			('scale-ghsa-sup-pkg-old', 'vuln-intel://ghsa/reviewed/_window/scale-ghsa-old', 'generation:scale-ghsa-old-1',
			 'vulnerability.affected_package', 'scale-ghsa-sup-pkg-old', 'vulnerability_intelligence', 'scale-ghsa-sup-pkg-old',
			 $1, $1, FALSE,
			 jsonb_build_object('advisory_id', 'GHSA-cccc-0000-0001', 'ghsa_id', 'GHSA-cccc-0000-0001', 'source', 'ghsa',
			                    'ecosystem', 'npm', 'package_id', 'pkg:npm/ghsa-sup-old'), fact_domain_family('vulnerability.affected_package')),
			('scale-ghsa-sup-cve-new', 'vuln-intel://ghsa/reviewed/_window/scale-ghsa-new', 'generation:scale-ghsa-new-1',
			 'vulnerability.cve', 'scale-ghsa-sup-cve-new', 'vulnerability_intelligence', 'scale-ghsa-sup-cve-new',
			 $1, $1, FALSE,
			 jsonb_build_object('advisory_id', 'GHSA-cccc-0000-0001', 'ghsa_id', 'GHSA-cccc-0000-0001', 'source', 'ghsa',
			                    'modified_at', '2026-10-15T00:00:00Z', 'severity_label', 'HIGH', 'cvss_score', 8.2), fact_domain_family('vulnerability.cve')),
			('scale-ghsa-sup-pkg-new', 'vuln-intel://ghsa/reviewed/_window/scale-ghsa-new', 'generation:scale-ghsa-new-1',
			 'vulnerability.affected_package', 'scale-ghsa-sup-pkg-new', 'vulnerability_intelligence', 'scale-ghsa-sup-pkg-new',
			 $1, $1, FALSE,
			 jsonb_build_object('advisory_id', 'GHSA-cccc-0000-0001', 'ghsa_id', 'GHSA-cccc-0000-0001', 'source', 'ghsa',
			                    'ecosystem', 'npm', 'package_id', 'pkg:npm/ghsa-sup-new'), fact_domain_family('vulnerability.affected_package'))
	`, now); err != nil {
		t.Fatalf("seed superseded GHSA copy: %v", err)
	}
}
