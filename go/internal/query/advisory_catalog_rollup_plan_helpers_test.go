// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// proveRollupRecomputeUnanalyzedIndexProbePlans guards #11857:
//
//  1. RecomputeKeysQuery and ExpandNormsFromActiveFactsSQL handle CVE, GHSA
//     multi-copy, KEV, superseded-generation, duplicate, blank, empty, and NULL
//     inputs identically to the active catalog contract.
//  2. On a populated multi-scope database whose expression indexes were just
//     built without a subsequent ANALYZE (the exact state after migrations 376
//     and 377 run CREATE INDEX CONCURRENTLY), both custom and generic plans for
//     full 1,000-key batches and small batches probe
//     fact_records_vuln_advisory_key_active_idx and
//     fact_records_vuln_ghsa_norm_active_idx directly and never fall back to
//     fact_records_scope_generation_keyset_idx, per-kind active-scan indexes,
//     or Seq Scan on fact_records.
func proveRollupRecomputeUnanalyzedIndexProbePlans(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now time.Time,
) {
	t.Helper()

	seedRollupPlanRegressionFixtures(t, ctx, db, now)
	verifyRollupQueryEdgeCaseParity(t, ctx, db)
	rebuildRollupExpressionIndexesUnanalyzed(t, ctx, db)

	batchKeys := make(array.StringArray, 0, rollup.DefaultBatchSize)
	for i := 1; i <= 800; i++ {
		batchKeys = append(batchKeys, fmt.Sprintf("CVE-2026-%05d", i))
	}
	for i := 1; i <= 199; i++ {
		batchKeys = append(batchKeys, fmt.Sprintf("GHSA-BBBB-%04d-%04d", i/100, i%100))
	}
	batchKeys = append(batchKeys, "GHSA-CCCC-0000-0001")

	batchNorms := make(array.StringArray, 0, 100)
	for i := 1; i <= 99; i++ {
		batchNorms = append(batchNorms, fmt.Sprintf("GHSA-BBBB-%04d-%04d", i/100, i%100))
	}
	batchNorms = append(batchNorms, "GHSA-CCCC-0000-0001")

	recomputeForbidden := []string{
		"Seq Scan on fact_records",
		"fact_records_scope_generation_idx",
		"fact_records_scope_generation_keyset_idx",
		"fact_records_vulnerability_cve_active_scan_idx",
		"fact_records_vulnerability_affected_package_active_scan_idx",
		"fact_records_vulnerability_known_exploited_active_scan_idx",
	}
	expandForbidden := []string{
		"Seq Scan on fact_records",
		"fact_records_scope_generation_idx",
		"fact_records_scope_generation_keyset_idx",
		"fact_records_vulnerability_cve_active_scan_idx",
		"fact_records_vulnerability_affected_package_active_scan_idx",
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, tc := range []struct {
			label string
			keys  array.StringArray
		}{
			{label: "3-key unanalyzed", keys: array.StringArray{"CVE-2026-00001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001"}},
			{label: "1000-key unanalyzed", keys: batchKeys},
		} {
			plan := explainPreparedPlan(
				t, ctx, db, fmt.Sprintf("RecomputeKeysQuery %s (%s)", tc.label, mode), mode,
				rollup.RecomputeKeysQuery, tc.keys,
			)
			if !strings.Contains(plan, "fact_records_vuln_advisory_key_active_idx") {
				t.Fatalf("RecomputeKeysQuery %s (%s) did not engage fact_records_vuln_advisory_key_active_idx:\n%s", tc.label, mode, plan)
			}
			if !strings.Contains(plan, "fact_records_vuln_ghsa_norm_active_idx") {
				t.Fatalf("RecomputeKeysQuery %s (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", tc.label, mode, plan)
			}
			for _, bad := range recomputeForbidden {
				if strings.Contains(plan, bad) {
					t.Fatalf("RecomputeKeysQuery %s (%s) fell back to %q:\n%s", tc.label, mode, bad, plan)
				}
			}
		}

		for _, tc := range []struct {
			label string
			norms array.StringArray
		}{
			{label: "1-norm unanalyzed", norms: array.StringArray{"GHSA-BBBB-0000-0001"}},
			{label: "100-norm unanalyzed", norms: batchNorms},
		} {
			plan := explainPreparedPlan(
				t, ctx, db, fmt.Sprintf("ExpandNormsFromActiveFactsSQL %s (%s)", tc.label, mode), mode,
				rollup.ExpandNormsFromActiveFactsSQL, tc.norms,
			)
			if !strings.Contains(plan, "fact_records_vuln_ghsa_norm_active_idx") {
				t.Fatalf("ExpandNormsFromActiveFactsSQL %s (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", tc.label, mode, plan)
			}
			for _, bad := range expandForbidden {
				if strings.Contains(plan, bad) {
					t.Fatalf("ExpandNormsFromActiveFactsSQL %s (%s) fell back to %q:\n%s", tc.label, mode, bad, plan)
				}
			}
		}
	}
}

func seedRollupPlanRegressionFixtures(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	// Seed a superseded-generation CVE + GHSA pair so parity checks prove both
	// queries exclude inactive generations even after the single-table fact probe.
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ('vuln-intel://proof/superseded-11857', 'vulnerability_intelligence', 'vulnerability_intelligence',
		        'vuln-intel://proof/superseded-11857', 'vulnerability_intelligence', 'vuln-intel://proof/superseded-11857',
		        $1, $1, 'active', 'generation:superseded-11857-old')`, now); err != nil {
		t.Fatalf("insert superseded scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations
		(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old', 'schedule', $1, $1, 'superseded')`, now); err != nil {
		t.Fatalf("insert superseded generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
		('superseded-11857-cve', 'vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old',
		 'vulnerability.cve', 'superseded-11857-cve', 'vulnerability_intelligence', 'superseded-11857-cve',
		 $1, $1, FALSE,
		 jsonb_build_object('cve_id', 'CVE-2026-99901', 'advisory_id', 'GHSA-dead-0000-0001', 'ghsa_id', 'GHSA-dead-0000-0001',
		                    'source', 'ghsa', 'modified_at', '2026-10-01T00:00:00Z', 'severity_label', 'CRITICAL', 'cvss_score', 9.9)),
		('superseded-11857-pkg', 'vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old',
		 'vulnerability.affected_package', 'superseded-11857-pkg', 'vulnerability_intelligence', 'superseded-11857-pkg',
		 $1, $1, FALSE,
		 jsonb_build_object('cve_id', 'CVE-2026-99901', 'advisory_id', 'GHSA-dead-0000-0001', 'ghsa_id', 'GHSA-dead-0000-0001',
		                    'source', 'ghsa', 'ecosystem', 'npm', 'package_id', 'pkg:npm/dead-pkg'))`, now); err != nil {
		t.Fatalf("insert superseded facts: %v", err)
	}

	// Seed 30 active non-vulnerability scopes with 15,000 non-vulnerability facts
	// so fact_records mirrors a real multi-scope deployment where scanning all
	// active scopes via fact_records_scope_generation_keyset_idx is expensive.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT
			'repo://plan-11857-' || s, 'repository', 'git', 'repo://plan-11857-' || s,
			'git', 'repo://plan-11857-' || s, $1, $1, 'active', 'gen:plan-11857-' || s
		FROM generate_series(1, 30) AS s
	`, now); err != nil {
		t.Fatalf("seed non-vuln scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations
			(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		SELECT
			'repo://plan-11857-' || s, 'gen:plan-11857-' || s, 'schedule', $1, $1, 'active'
		FROM generate_series(1, 30) AS s
	`, now); err != nil {
		t.Fatalf("seed non-vuln generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
			'plan-11857-file-' || g,
			'repo://plan-11857-' || ((g % 30) + 1),
			'gen:plan-11857-' || ((g % 30) + 1),
			'code.file',
			'plan-11857-file-' || g,
			'git',
			'plan-11857-file-' || g,
			$1, $1, FALSE,
			jsonb_build_object('path', 'src/file_' || g || '.go')
		FROM generate_series(1, 15000) AS g
	`, now); err != nil {
		t.Fatalf("seed 15000 non-vuln facts: %v", err)
	}
}

func verifyRollupQueryEdgeCaseParity(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	queryRecomputeKeys := func(arg any) []string {
		rows, err := db.QueryContext(ctx, rollup.RecomputeKeysQuery, arg)
		if err != nil {
			t.Fatalf("RecomputeKeysQuery(%v): %v", arg, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var (
				key, cvss                                string
				sev, cve, ghsa, pub                      sql.NullString
				sources, ecos, pkgs, pkgTokens, scopeIDs array.StringArray
				kev                                      bool
			)
			if err := rows.Scan(&key, &cvss, &sev, &cve, &ghsa, &pub, &sources, &ecos, &pkgs, &kev, &pkgTokens, &scopeIDs); err != nil {
				t.Fatalf("scan RecomputeKeysQuery row: %v", err)
			}
			out = append(out, fmt.Sprintf("%s|%s|%s|%v|%v", key, cvss, sev.String, []string(pkgs), kev))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate RecomputeKeysQuery: %v", err)
		}
		return out
	}

	// Empty, blank-only, and SQL NULL array inputs must return 0 rows cleanly.
	for _, tc := range []struct {
		name string
		arg  any
	}{
		{name: "empty array", arg: array.StringArray{}},
		{name: "blank elements", arg: array.StringArray{"", "   "}},
		{name: "sql null array", arg: nil},
		{name: "superseded generation key", arg: array.StringArray{"CVE-2026-99901"}},
	} {
		if got := queryRecomputeKeys(tc.arg); len(got) != 0 {
			t.Fatalf("RecomputeKeysQuery(%s) = %v, want 0 rows", tc.name, got)
		}
	}

	// CVE + KEV, GHSA multi-copy winner election, duplicates, and blank elements
	// mixed in the same batch must return exact winning active rows.
	got := queryRecomputeKeys(array.StringArray{
		"", "CVE-2026-00001", "CVE-2026-00001", "GHSA-CCCC-0000-0001", "CVE-2026-99901",
	})
	want := []string{
		"CVE-2026-00001|0.1|MEDIUM|[pkg:npm/lib-00001]|true",
		"GHSA-CCCC-0000-0001|8.2|HIGH|[pkg:npm/ghsa-sup-new]|false",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("RecomputeKeysQuery parity mismatch:\n got  %v\n want %v", got, want)
	}

	// ExpandNormsFromActiveFactsSQL parity: empty, superseded, and active norms.
	queryExpandNorms := func(arg any) []string {
		rows, err := db.QueryContext(ctx, rollup.ExpandNormsFromActiveFactsSQL, arg)
		if err != nil {
			t.Fatalf("ExpandNormsFromActiveFactsSQL(%v): %v", arg, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				t.Fatalf("scan ExpandNormsFromActiveFactsSQL row: %v", err)
			}
			out = append(out, key)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate ExpandNormsFromActiveFactsSQL: %v", err)
		}
		slices.Sort(out)
		return out
	}

	for _, tc := range []struct {
		name string
		arg  any
	}{
		{name: "empty array", arg: array.StringArray{}},
		{name: "blank elements", arg: array.StringArray{"", "   "}},
		{name: "sql null array", arg: nil},
		{name: "superseded generation norm", arg: array.StringArray{"GHSA-DEAD-0000-0001"}},
	} {
		if got := queryExpandNorms(tc.arg); len(got) != 0 {
			t.Fatalf("ExpandNormsFromActiveFactsSQL(%s) = %v, want 0 rows", tc.name, got)
		}
	}
	gotExpanded := queryExpandNorms(array.StringArray{
		"", "   ", "GHSA-BBBB-0000-0001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001", "GHSA-DEAD-0000-0001",
	})
	wantExpanded := []string{"GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001"}
	if !slices.Equal(gotExpanded, wantExpanded) {
		t.Fatalf("ExpandNormsFromActiveFactsSQL parity = %v, want %v", gotExpanded, wantExpanded)
	}
}

func rebuildRollupExpressionIndexesUnanalyzed(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	if _, err := db.ExecContext(ctx, `
		ANALYZE fact_records;
		ANALYZE ingestion_scopes;
		ANALYZE scope_generations;
	`); err != nil {
		t.Fatalf("ANALYZE before recreating expression indexes: %v", err)
	}

	// Recreate both partial expression indexes WITHOUT running ANALYZE afterward,
	// reproducing the exact state immediately after migrations 376/377 run
	// CREATE INDEX CONCURRENTLY on a populated deployment.
	if _, err := db.ExecContext(ctx, `
		DROP INDEX fact_records_vuln_advisory_key_active_idx;
		CREATE INDEX fact_records_vuln_advisory_key_active_idx
		    ON fact_records (
		        (UPPER(BTRIM(COALESCE(
		            NULLIF(BTRIM(payload->>'cve_id'), ''),
		            NULLIF(BTRIM(payload->>'advisory_id'), ''),
		            NULLIF(BTRIM(payload->>'ghsa_id'), '')
		        )))),
		        fact_kind,
		        scope_id,
		        generation_id
		    )
		    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
		      AND is_tombstone = FALSE;

		DROP INDEX fact_records_vuln_ghsa_norm_active_idx;
		CREATE INDEX fact_records_vuln_ghsa_norm_active_idx
		    ON fact_records (
		        (UPPER(BTRIM(COALESCE(
		            NULLIF(BTRIM(payload->>'advisory_id'), ''),
		            NULLIF(BTRIM(payload->>'ghsa_id'), ''),
		            NULLIF(BTRIM(payload->>'cve_id'), '')
		        )))),
		        fact_kind,
		        scope_id,
		        generation_id
		    )
		    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
		      AND is_tombstone = FALSE
		      AND LOWER(BTRIM(payload->>'source')) = 'ghsa';
	`); err != nil {
		t.Fatalf("recreate expression indexes without ANALYZE: %v", err)
	}

	var statRows int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM pg_stats
		WHERE schemaname = current_schema()
		  AND tablename IN ('fact_records_vuln_advisory_key_active_idx', 'fact_records_vuln_ghsa_norm_active_idx')
	`).Scan(&statRows); err != nil {
		t.Fatalf("check expression index stats: %v", err)
	}
	if statRows != 0 {
		t.Fatalf("expected 0 pg_stats rows for freshly created expression indexes, got %d", statRows)
	}
}
