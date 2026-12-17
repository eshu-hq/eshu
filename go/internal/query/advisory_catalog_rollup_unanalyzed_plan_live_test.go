// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestAdvisoryCatalogRollupUnanalyzedPlanAndParityLive proves #11857 on a
// disposable PostgreSQL database bootstrapped from the live migrations:
// RecomputeKeysQuery and ExpandNormsFromActiveFactsSQL preserve exact row-for-row
// parity with the pre-change flat-join SQL while probing the un-analyzed partial
// expression indexes directly under custom and generic plans at 1,000-key and
// 100-norm batch sizes.
func TestAdvisoryCatalogRollupUnanalyzedPlanAndParityLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"),
		4*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	seedRollupScaleCatalogFacts(t, ctx, db, now)
	proveRollupRecomputeUnanalyzedIndexProbePlans(t, ctx, db, now)
}

// proveRollupRecomputeUnanalyzedIndexProbePlans guards #11857:
//
//  1. RecomputeKeysQuery and ExpandNormsFromActiveFactsSQL match the pre-change
//     flat-join SQL row for row across CVE, GHSA multi-copy, KEV, superseded,
//     duplicate, blank, empty, and SQL NULL inputs.
//  2. On a populated multi-scope database whose expression indexes have 0 rows
//     in pg_stats (the exact state right after CREATE INDEX CONCURRENTLY),
//     custom and generic plans for 1,000-key and small batches probe
//     fact_records_vuln_advisory_key_active_idx and
//     fact_records_vuln_ghsa_norm_active_idx directly and never fall back to
//     active-scope, per-kind active-scan, or Seq Scan on fact_records.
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

	// Post-522 the parent-attached globals render only through their auto
	// children (fact_records_<family>_scope_id_generation_id_...), so the
	// child stem rides beside the parent names; the parent names still pin
	// the intent and match pre-cutover plans. firstPlanMatch only counts
	// a stem probe returning rows: PostgreSQL drops the family infix
	// when the derived name overflows (fact_records_scope_id_
	// generation_id_fact__idx7), so the stem cannot be scoped to the
	// owning leaf, but a zero-row sibling probe through it is a
	// legitimate unpruned shape while a row-returning one reads the
	// owning leaf down the fallback path.
	recomputeForbidden := []string{
		"Seq Scan on fact_records",
		"fact_records_scope_generation_idx",
		"fact_records_scope_generation_keyset_idx",
		"_scope_id_generation_id_",
		"fact_records_vulnerability_cve_active_scan_idx",
		"fact_records_vulnerability_affected_package_active_scan_idx",
		"fact_records_vulnerability_known_exploited_active_scan_idx",
	}
	expandForbidden := []string{
		"Seq Scan on fact_records",
		"fact_records_scope_generation_idx",
		"fact_records_scope_generation_keyset_idx",
		"_scope_id_generation_id_",
		"fact_records_vulnerability_cve_active_scan_idx",
		"fact_records_vulnerability_affected_package_active_scan_idx",
	}
	legacyRecomputeSQL := legacyFlatRecomputeKeysSQL(t)
	legacyExpandSQL := legacyFlatExpandNormsSQL()
	beforeRecomputeFellBack := false
	beforeSmallRecompStrictWin := false

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, tc := range []struct {
			label string
			keys  array.StringArray
			small bool
		}{
			{label: "3-key unanalyzed", keys: array.StringArray{"CVE-2026-00001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001"}, small: true},
			{label: "1000-key unanalyzed", keys: batchKeys},
		} {
			beforePlan := explainPreparedPlan(
				t, ctx, db, fmt.Sprintf("BEFORE legacy flat RecomputeKeysQuery %s (%s)", tc.label, mode),
				mode, legacyRecomputeSQL, tc.keys,
			)
			beforeStats := parseExplainStats(t, "BEFORE RecomputeKeysQuery "+tc.label+" "+mode, beforePlan)
			beforeBad := firstPlanMatch(beforePlan, recomputeForbidden)
			if beforeBad != "" {
				beforeRecomputeFellBack = true
			}

			plan := explainPreparedPlan(
				t, ctx, db, fmt.Sprintf("AFTER RecomputeKeysQuery %s (%s)", tc.label, mode),
				mode, rollup.RecomputeKeysQuery, tc.keys,
			)
			afterStats := parseExplainStats(t, "AFTER RecomputeKeysQuery "+tc.label+" "+mode, plan)
			if afterStats.execMS >= 5000 {
				t.Fatalf("AFTER RecomputeKeysQuery %s (%s) exceeded 5s bound: %.2f ms", tc.label, mode, afterStats.execMS)
			}
			if !strings.Contains(plan, "fact_records_vuln_advisory_key_active_idx") {
				t.Fatalf("RecomputeKeysQuery %s (%s) did not engage fact_records_vuln_advisory_key_active_idx:\n%s", tc.label, mode, plan)
			}
			if !strings.Contains(plan, "fact_records_vuln_ghsa_norm_active_idx") {
				t.Fatalf("RecomputeKeysQuery %s (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", tc.label, mode, plan)
			}
			if bad := firstPlanMatch(plan, recomputeForbidden); bad != "" {
				t.Fatalf("RecomputeKeysQuery %s (%s) fell back to %q:\n%s", tc.label, mode, bad, plan)
			}
			t.Logf(
				"BEFORE vs AFTER RecomputeKeysQuery %s (%s): BEFORE %.2f ms / %d shared buffers (hit=%d read=%d fallback=%q) vs AFTER %.2f ms / %d shared buffers (hit=%d read=%d)",
				tc.label, mode, beforeStats.execMS, beforeStats.totalSharedBuffers(),
				beforeStats.sharedHits, beforeStats.sharedReads, beforeBad,
				afterStats.execMS, afterStats.totalSharedBuffers(), afterStats.sharedHits, afterStats.sharedReads,
			)
			if tc.small && beforeBad != "" {
				if afterStats.totalSharedBuffers() >= beforeStats.totalSharedBuffers() {
					t.Fatalf("AFTER RecomputeKeysQuery %s (%s) shared buffers=%d not strictly below BEFORE=%d",
						tc.label, mode, afterStats.totalSharedBuffers(), beforeStats.totalSharedBuffers())
				}
				beforeSmallRecompStrictWin = true
			}
		}

		for _, tc := range []struct {
			label string
			norms array.StringArray
			full  bool
		}{
			{label: "1-norm unanalyzed", norms: array.StringArray{"GHSA-BBBB-0000-0001"}},
			{label: "100-norm unanalyzed", norms: batchNorms, full: true},
		} {
			var beforeStats explainStats
			var beforeBad string
			if tc.full {
				beforePlan := explainPreparedPlan(
					t, ctx, db, fmt.Sprintf("BEFORE legacy flat ExpandNormsFromActiveFactsSQL %s (%s)", tc.label, mode),
					mode, legacyExpandSQL, tc.norms,
				)
				beforeStats = parseExplainStats(t, "BEFORE ExpandNormsFromActiveFactsSQL "+tc.label+" "+mode, beforePlan)
				beforeBad = firstPlanMatch(beforePlan, expandForbidden)
			}
			plan := explainPreparedPlan(
				t, ctx, db, fmt.Sprintf("AFTER ExpandNormsFromActiveFactsSQL %s (%s)", tc.label, mode),
				mode, rollup.ExpandNormsFromActiveFactsSQL, tc.norms,
			)
			afterStats := parseExplainStats(t, "AFTER ExpandNormsFromActiveFactsSQL "+tc.label+" "+mode, plan)
			if afterStats.execMS >= 5000 {
				t.Fatalf("AFTER ExpandNormsFromActiveFactsSQL %s (%s) exceeded 5s bound: %.2f ms", tc.label, mode, afterStats.execMS)
			}
			if !strings.Contains(plan, "fact_records_vuln_ghsa_norm_active_idx") {
				t.Fatalf("ExpandNormsFromActiveFactsSQL %s (%s) did not engage fact_records_vuln_ghsa_norm_active_idx:\n%s", tc.label, mode, plan)
			}
			if bad := firstPlanMatch(plan, expandForbidden); bad != "" {
				t.Fatalf("ExpandNormsFromActiveFactsSQL %s (%s) fell back to %q:\n%s", tc.label, mode, bad, plan)
			}
			if tc.full {
				t.Logf(
					"BEFORE vs AFTER ExpandNormsFromActiveFactsSQL %s (%s): BEFORE %.2f ms / %d shared buffers (hit=%d read=%d fallback=%q) vs AFTER %.2f ms / %d shared buffers (hit=%d read=%d)",
					tc.label, mode, beforeStats.execMS, beforeStats.totalSharedBuffers(),
					beforeStats.sharedHits, beforeStats.sharedReads, beforeBad,
					afterStats.execMS, afterStats.totalSharedBuffers(), afterStats.sharedHits, afterStats.sharedReads,
				)
			}
		}
	}
	if !beforeRecomputeFellBack {
		t.Fatal("expected legacy flat RecomputeKeysQuery to trigger a forbidden fallback scan on un-analyzed expression indexes")
	}
	if !beforeSmallRecompStrictWin {
		t.Fatal("expected 3-key unanalyzed RecomputeKeysQuery BEFORE fallback to demonstrate strictly fewer shared buffers AFTER")
	}
}

// planActualRowsPattern extracts the actual per-loop row count from one
// EXPLAIN (ANALYZE) plan line, anchored on the trailing loops= so the
// cost estimate's rows= earlier on the line never matches.
var planActualRowsPattern = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)

// unanalyzedPlanRowsRemovedPattern extracts a node's Rows Removed by
// Filter count from its EXPLAIN detail lines; absence means zero
// (PostgreSQL omits the line when nothing is removed).
var unanalyzedPlanRowsRemovedPattern = regexp.MustCompile(`Rows Removed by Filter: (\d+)`)

// unanalyzedPlanSharedHitPattern and unanalyzedPlanSharedReadPattern
// extract a node's shared buffer hits and reads from its EXPLAIN
// (ANALYZE, BUFFERS) detail lines; absence means zero (PostgreSQL omits
// zero counters). The read pattern anchors on the shared segment so
// temp/local reads never match.
var unanalyzedPlanSharedHitPattern = regexp.MustCompile(`shared hit=(\d+)`)

var unanalyzedPlanSharedReadPattern = regexp.MustCompile(`shared (?:hit=\d+ )?read=(\d+)`)

// unanalyzedPlanLeadingSpaces counts a plan line's leading spaces for
// node/detail grouping: detail lines indent deeper than their node line.
func unanalyzedPlanLeadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// unanalyzedPlanNodeDetail gathers the EXPLAIN detail lines belonging to
// the node on lines[nodeIdx]: following lines indented deeper than the
// node, stopping at the first line at or above the node's indent.
func unanalyzedPlanNodeDetail(lines []string, nodeIdx int) string {
	indent := unanalyzedPlanLeadingSpaces(lines[nodeIdx])
	var sb strings.Builder
	for _, line := range lines[nodeIdx+1:] {
		if strings.TrimSpace(line) == "" || unanalyzedPlanLeadingSpaces(line) <= indent {
			break
		}
		sb.WriteString(line)
		sb.WriteString("\n")
	}
	return sb.String()
}

// unanalyzedPlanSeqScanExcused reports whether a fact_records sequential
// scan line is an empty unpruned sibling-leaf probe: never executed, or
// zero actual rows AND zero Rows Removed by Filter AND zero shared buffer
// hits/reads in the node's detail lines.
func unanalyzedPlanSeqScanExcused(lines []string, nodeIdx int) bool {
	line := lines[nodeIdx]
	if strings.Contains(line, "never executed") {
		return true
	}
	match := planActualRowsPattern.FindStringSubmatch(line)
	if len(match) != 2 {
		return false
	}
	rows, err := strconv.ParseFloat(match[1], 64)
	if err != nil || rows > 0 {
		return false
	}
	detail := unanalyzedPlanNodeDetail(lines, nodeIdx)
	if removed := unanalyzedPlanRowsRemovedPattern.FindStringSubmatch(detail); len(removed) == 2 && removed[1] != "0" {
		return false
	}
	if hit := unanalyzedPlanSharedHitPattern.FindStringSubmatch(detail); len(hit) == 2 && hit[1] != "0" {
		return false
	}
	if read := unanalyzedPlanSharedReadPattern.FindStringSubmatch(detail); len(read) == 2 && read[1] != "0" {
		return false
	}
	return true
}

// planAutoChildStem is the post-522 auto-child index stem for the
// parent-attached scope-generation globals. It matches legitimate
// zero-row probes of leaves the query cannot prune, so unlike the other
// index needles it only counts when the probe returns rows.
const planAutoChildStem = "_scope_id_generation_id_"

func firstPlanMatch(plan string, needles []string) string {
	lines := strings.Split(plan, "\n")
	for _, needle := range needles {
		for i, line := range lines {
			if !strings.Contains(line, needle) {
				continue
			}
			// A forbidden index name on any executed node is a fallback,
			// regardless of row count — except the auto-child stem, whose
			// zero-row sibling probes are legitimate unpruned shapes:
			// only a row-returning stem probe reads the owning leaf down
			// the fallback path. Only fact_records sequential scans get
			// the empty-sibling-probe excuse, and only with zero rows,
			// zero filter removals, and zero buffers.
			if strings.Contains(line, "Seq Scan on fact_records") {
				if unanalyzedPlanSeqScanExcused(lines, i) {
					continue
				}
				return needle
			}
			if strings.Contains(line, "never executed") {
				continue
			}
			if needle == planAutoChildStem {
				if match := planActualRowsPattern.FindStringSubmatch(line); len(match) == 2 {
					if rows, err := strconv.ParseFloat(match[1], 64); err == nil && rows == 0 {
						continue
					}
				}
			}
			return needle
		}
	}
	return ""
}

func seedRollupPlanRegressionFixtures(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	for _, stmt := range []struct {
		label, sql string
	}{
		{"superseded scope", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
			VALUES ('vuln-intel://proof/superseded-11857', 'vulnerability_intelligence', 'vulnerability_intelligence', 'vuln-intel://proof/superseded-11857', 'vulnerability_intelligence', 'vuln-intel://proof/superseded-11857', $1, $1, 'active', 'generation:superseded-11857-old')`},
		{"superseded generation", `INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
			VALUES ('vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old', 'schedule', $1, $1, 'superseded')`},
		{"superseded facts", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES
			('superseded-11857-cve', 'vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old', 'vulnerability.cve', 'superseded-11857-cve', 'vulnerability_intelligence', 'superseded-11857-cve', $1, $1, FALSE,
			 jsonb_build_object('cve_id', 'CVE-2026-99901', 'advisory_id', 'GHSA-dead-0000-0001', 'ghsa_id', 'GHSA-dead-0000-0001', 'source', 'ghsa', 'modified_at', '2026-10-01T00:00:00Z', 'severity_label', 'CRITICAL', 'cvss_score', 9.9), fact_domain_family('vulnerability.cve')),
			('superseded-11857-pkg', 'vuln-intel://proof/superseded-11857', 'generation:superseded-11857-old', 'vulnerability.affected_package', 'superseded-11857-pkg', 'vulnerability_intelligence', 'superseded-11857-pkg', $1, $1, FALSE,
			 jsonb_build_object('cve_id', 'CVE-2026-99901', 'advisory_id', 'GHSA-dead-0000-0001', 'ghsa_id', 'GHSA-dead-0000-0001', 'source', 'ghsa', 'ecosystem', 'npm', 'package_id', 'pkg:npm/dead-pkg'), fact_domain_family('vulnerability.affected_package'))`},
		// Seed 30 active non-vulnerability scopes with 15,000 non-vulnerability facts
		// so scanning all active scopes mirrors a real multi-scope deployment.
		{"non-vuln scopes", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
			SELECT 'repo://plan-11857-' || s, 'repository', 'git', 'repo://plan-11857-' || s, 'git', 'repo://plan-11857-' || s, $1, $1, 'active', 'gen:plan-11857-' || s FROM generate_series(1, 30) AS s`},
		{"non-vuln generations", `INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
			SELECT 'repo://plan-11857-' || s, 'gen:plan-11857-' || s, 'schedule', $1, $1, 'active' FROM generate_series(1, 30) AS s`},
		{"15000 non-vuln facts", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			SELECT 'plan-11857-file-' || g, 'repo://plan-11857-' || ((g % 30) + 1), 'gen:plan-11857-' || ((g % 30) + 1), 'file', 'plan-11857-file-' || g, 'git', 'plan-11857-file-' || g, $1, $1, FALSE, jsonb_build_object('path', 'src/file_' || g || '.go'), fact_domain_family('file') FROM generate_series(1, 15000) AS g`},
	} {
		if _, err := db.ExecContext(ctx, stmt.sql, now); err != nil {
			t.Fatalf("seed %s: %v", stmt.label, err)
		}
	}
}

func verifyRollupQueryEdgeCaseParity(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	legacyRecomputeSQL := legacyFlatRecomputeKeysSQL(t)
	legacyExpandSQL := legacyFlatExpandNormsSQL()

	queryRecomputeKeys := func(querySQL string, arg any) []string {
		rows, err := db.QueryContext(ctx, querySQL, arg)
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
			out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%v|%v|%v|%v|%v|%v",
				key, cvss, sev.String, cve.String, ghsa.String, pub.String,
				[]string(sources), []string(ecos), []string(pkgs), kev, []string(pkgTokens), []string(scopeIDs)))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate RecomputeKeysQuery: %v", err)
		}
		return out
	}

	mixedKeys := array.StringArray{"", "CVE-2026-00001", "CVE-2026-00001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001", "CVE-2026-99901"}
	for _, tc := range []struct {
		name      string
		arg       any
		wantCount int
	}{
		{name: "empty array", arg: array.StringArray{}, wantCount: 0},
		{name: "blank elements", arg: array.StringArray{"", "   "}, wantCount: 0},
		{name: "sql null array", arg: nil, wantCount: 0},
		{name: "superseded generation key", arg: array.StringArray{"CVE-2026-99901"}, wantCount: 0},
		{name: "mixed active+kev+ghsa-multicopy+superseded+dup", arg: mixedKeys, wantCount: 3},
	} {
		got := queryRecomputeKeys(rollup.RecomputeKeysQuery, tc.arg)
		legacy := queryRecomputeKeys(legacyRecomputeSQL, tc.arg)
		if len(got) != tc.wantCount {
			t.Fatalf("RecomputeKeysQuery(%s) returned %d rows, want %d: %v", tc.name, len(got), tc.wantCount, got)
		}
		if !slices.Equal(got, legacy) {
			t.Fatalf("RecomputeKeysQuery(%s) row-for-row parity mismatch:\n got    %v\n legacy %v", tc.name, got, legacy)
		}
		if tc.wantCount == 3 {
			if !strings.Contains(got[0], "CVE-2026-00001|0.1|MEDIUM|") || !strings.Contains(got[0], "|[pkg:npm/lib-00001]|true|") {
				t.Fatalf("unexpected CVE+KEV winner row: %s", got[0])
			}
			if !strings.Contains(got[2], "GHSA-CCCC-0000-0001|8.2|HIGH|") || !strings.Contains(got[2], "|[pkg:npm/ghsa-sup-new]|false|") {
				t.Fatalf("unexpected GHSA multi-copy winner row: %s", got[2])
			}
		}
	}

	queryExpandNorms := func(querySQL string, arg any) []string {
		rows, err := db.QueryContext(ctx, querySQL, arg)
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

	mixedNorms := array.StringArray{"", "   ", "GHSA-BBBB-0000-0001", "GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001", "GHSA-DEAD-0000-0001"}
	for _, tc := range []struct {
		name string
		arg  any
		want []string
	}{
		{name: "empty array", arg: array.StringArray{}, want: nil},
		{name: "blank elements", arg: array.StringArray{"", "   "}, want: nil},
		{name: "sql null array", arg: nil, want: nil},
		{name: "superseded generation norm", arg: array.StringArray{"GHSA-DEAD-0000-0001"}, want: nil},
		{name: "mixed active+dup+superseded norms", arg: mixedNorms, want: []string{"GHSA-BBBB-0000-0001", "GHSA-CCCC-0000-0001"}},
	} {
		got := queryExpandNorms(rollup.ExpandNormsFromActiveFactsSQL, tc.arg)
		legacy := queryExpandNorms(legacyExpandSQL, tc.arg)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("ExpandNormsFromActiveFactsSQL(%s) = %v, want %v", tc.name, got, tc.want)
		}
		if !slices.Equal(got, legacy) {
			t.Fatalf("ExpandNormsFromActiveFactsSQL(%s) parity mismatch:\n got    %v\n legacy %v", tc.name, got, legacy)
		}
	}
}

func rebuildRollupExpressionIndexesUnanalyzed(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	if _, err := db.ExecContext(ctx, `ANALYZE fact_records; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("ANALYZE before recreating expression indexes: %v", err)
	}
	const exprIndexStatsSQL = `
		SELECT COUNT(*) FROM pg_stats
		WHERE schemaname = current_schema()
		  AND tablename IN ('fact_records_vuln_advisory_key_active_idx', 'fact_records_vuln_ghsa_norm_active_idx')
	`
	var preDropStatRows int
	if err := db.QueryRowContext(ctx, exprIndexStatsSQL).Scan(&preDropStatRows); err != nil {
		t.Fatalf("check analyzed expression index stats before drop: %v", err)
	}
	if preDropStatRows < 2 {
		t.Fatalf("expected >= 2 pg_stats rows for analyzed expression indexes before drop (proving guard non-vacuity), got %d", preDropStatRows)
	}
	for _, indexName := range []string{
		"fact_records_vuln_advisory_key_active_idx",
		"fact_records_vuln_ghsa_norm_active_idx",
	} {
		var indexDef string
		if err := db.QueryRowContext(ctx, `SELECT pg_get_indexdef($1::regclass)`, indexName).Scan(&indexDef); err != nil {
			t.Fatalf("read pg_get_indexdef(%s): %v", indexName, err)
		}
		if _, err := db.ExecContext(ctx, "DROP INDEX "+indexName); err != nil {
			t.Fatalf("drop %s: %v", indexName, err)
		}
		if _, err := db.ExecContext(ctx, indexDef); err != nil {
			t.Fatalf("recreate %s without ANALYZE: %v", indexName, err)
		}
	}

	var statRows int
	if err := db.QueryRowContext(ctx, exprIndexStatsSQL).Scan(&statRows); err != nil {
		t.Fatalf("check expression index stats: %v", err)
	}
	if statRows != 0 {
		t.Fatalf("expected 0 pg_stats rows for freshly created expression indexes, got %d", statRows)
	}
}

// legacyFlatRecomputeKeysSQL derives the pre-#11857 flat-join RecomputeKeysQuery
// by pairing the pre-change target_active_facts / target_ghsa_cves / ghsa_newest_copy
// CTEs with the unchanged vuln_facts..ORDER BY tail from rollup.RecomputeKeysQuery.
func legacyFlatRecomputeKeysSQL(t *testing.T) string {
	t.Helper()
	_, tail, ok := strings.Cut(rollup.RecomputeKeysQuery, "\nvuln_facts AS (")
	if !ok {
		t.Fatal("rollup.RecomputeKeysQuery missing vuln_facts CTE boundary")
	}
	return `WITH target_keys AS MATERIALIZED (
    SELECT DISTINCT advisory_key
    FROM unnest($1::text[]) AS t(advisory_key)
    WHERE advisory_key IS NOT NULL AND advisory_key <> ''
),
target_active_facts AS MATERIALIZED (
    SELECT fact.fact_kind, fact.scope_id, fact.generation_id, fact.payload
    FROM target_keys AS tk
    JOIN fact_records AS fact ON ` + rollup.AdvisoryKeyExprSQL + ` = tk.advisory_key
    JOIN ingestion_scopes AS scope ON fact.scope_id = scope.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
      AND fact.is_tombstone = FALSE AND generation.status = 'active'
),
target_ghsa_norms AS MATERIALIZED (
    SELECT DISTINCT ` + rollup.GHSACopyNormExprSQL + ` AS advisory_norm
    FROM target_active_facts AS fact
    WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa' AND ` + rollup.GHSACopyNormExprSQL + ` IS NOT NULL
),
target_ghsa_cves AS MATERIALIZED (
    SELECT fact.scope_id, fact.generation_id, fact.fact_id,
           fact.payload->>'source' AS raw_source, fact.payload->>'advisory_id' AS raw_advisory_id,
           ` + rollup.GHSACopyNormExprSQL + ` AS advisory_norm, ` + rollup.GHSACopyModifiedExprSQL + ` AS modified_ts,
           ` + rollup.GHSACopyRetractedExprSQL + ` AS retracted
    FROM target_ghsa_norms AS tn
    JOIN fact_records AS fact ON ` + rollup.GHSACopyNormExprSQL + ` = tn.advisory_norm
    JOIN ingestion_scopes AS scope ON fact.scope_id = scope.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.cve' AND fact.is_tombstone = FALSE
      AND generation.status = 'active' AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
),
ghsa_newest_copy AS (
    SELECT DISTINCT ON (ranked.advisory_norm) ranked.advisory_norm, ranked.scope_id, ranked.generation_id,
        EXISTS (
            SELECT 1 FROM fact_records AS pkg
            JOIN ingestion_scopes AS pscope ON pkg.scope_id = pscope.scope_id AND pscope.active_generation_id = pkg.generation_id
            JOIN scope_generations AS pgeneration ON pgeneration.scope_id = pkg.scope_id AND pgeneration.generation_id = pkg.generation_id
            WHERE pkg.fact_kind = 'vulnerability.affected_package' AND pkg.is_tombstone = FALSE
              AND pgeneration.status = 'active' AND LOWER(TRIM(pkg.payload->>'source')) = 'ghsa'
              AND UPPER(TRIM(COALESCE(NULLIF(TRIM(pkg.payload->>'advisory_id'), ''), NULLIF(TRIM(pkg.payload->>'ghsa_id'), ''), NULLIF(TRIM(pkg.payload->>'cve_id'), '')))) = ranked.advisory_norm
              AND pkg.scope_id = ranked.scope_id AND pkg.generation_id = ranked.generation_id
        ) AS winner_has_package
    FROM target_ghsa_cves AS ranked
    WHERE ranked.advisory_norm IS NOT NULL
    ORDER BY ranked.advisory_norm, ranked.modified_ts DESC NULLS LAST, ranked.retracted ASC, ranked.fact_id DESC
),
vuln_facts AS (` + tail
}

func legacyFlatExpandNormsSQL() string {
	return `SELECT DISTINCT advisory_key
FROM (
    SELECT ` + rollup.AdvisoryKeyExprSQL + ` AS advisory_key
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope ON fact.scope_id = scope.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.cve' AND fact.is_tombstone = FALSE AND generation.status = 'active'
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa' AND ` + rollup.GHSACopyNormExprSQL + ` = ANY($1)
    UNION ALL
    SELECT ` + rollup.AdvisoryKeyExprSQL + ` AS advisory_key
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope ON fact.scope_id = scope.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.affected_package' AND fact.is_tombstone = FALSE AND generation.status = 'active'
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa' AND ` + rollup.GHSACopyNormExprSQL + ` = ANY($1)
) AS expanded
WHERE advisory_key IS NOT NULL`
}
