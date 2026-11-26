// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11492 disposable PostgreSQL proof that the filtered catalog query returns byte-identical pages to the unfiltered-shape query across the filter matrix and a full keyset walk, including GHSA newest-copy, tombstone, retraction, packageless-winner, KEV, and NULL-cvss edges
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// seedCatalogScope creates one active write-once vulnerability-intelligence
// scope with its active generation for differential catalog seeding.
func seedCatalogScope(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, scope, generation string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes
        (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
        VALUES ($1, 'vulnerability_intelligence', 'vulnerability_intelligence', $1,
                'vulnerability_intelligence', $1, $2, $2, 'active', $3)`,
		scope, now, generation); err != nil {
		t.Fatalf("seed catalog scope %s: %v", scope, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations
        (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
        VALUES ($1, $2, 'schedule', $3, $3, 'active')`, scope, generation, now); err != nil {
		t.Fatalf("seed catalog generation %s: %v", scope, err)
	}
}

// seedCatalogFact stores one vulnerability fact in an already-seeded
// catalog scope. payload is marshaled from fields so edge shapes (missing
// cvss_score, withdrawn status, tombstones) stay explicit at call sites.
func seedCatalogFact(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, scope, generation, factID, kind string, tombstone bool, fields map[string]any) {
	t.Helper()
	payload, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal catalog fact %s: %v", factID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records
        (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
         source_fact_key, observed_at, ingested_at, is_tombstone, payload)
        VALUES ($1, $2, $3, $4, $1, 'vulnerability_intelligence', $1, $5, $5, $6, $7)`,
		factID, scope, generation, kind, now, tombstone, payload); err != nil {
		t.Fatalf("seed catalog fact %s: %v", factID, err)
	}
}

// runCatalogQueryText runs one catalog SQL text with the seven page
// parameters and renders every output column deterministically: arrays keep
// their element order so the comparison is byte-level, not set-level.
func runCatalogQueryText(t *testing.T, ctx context.Context, db *sql.DB, query, severity, ecosystem, q string, kevOnly bool, afterCVSS float64, afterKey string, limit int) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, severity, ecosystem, q, kevOnly, afterCVSS, afterKey, limit)
	if err != nil {
		t.Fatalf("catalog query text: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var (
			key     string
			cvss    float64
			sev     sql.NullString
			cve     sql.NullString
			ghsa    sql.NullString
			pub     sql.NullString
			sources array.StringArray
			ecos    array.StringArray
			pkgs    array.StringArray
			kev     bool
		)
		if err := rows.Scan(&key, &cvss, &sev, &cve, &ghsa, &pub, &sources, &ecos, &pkgs, &kev); err != nil {
			t.Fatalf("scan catalog row: %v", err)
		}
		out = append(out, strings.Join([]string{
			key, fmt.Sprintf("%.10f", cvss), sev.String, cve.String, ghsa.String, pub.String,
			fmt.Sprintf("%v", []string(sources)), fmt.Sprintf("%v", []string(ecos)),
			fmt.Sprintf("%v", []string(pkgs)), fmt.Sprintf("%v", kev),
		}, "\x1f"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("catalog rows: %v", err)
	}
	return out
}

// walkCatalogQueryText pages one catalog SQL text to exhaustion through the
// keyset cursor with a small page limit so multi-page walks are exercised.
func walkCatalogQueryText(t *testing.T, ctx context.Context, db *sql.DB, query, severity, ecosystem, q string, kevOnly bool) []string {
	t.Helper()
	var all []string
	afterCVSS, afterKey := 0.0, ""
	for {
		page := runCatalogQueryText(t, ctx, db, query, severity, ecosystem, q, kevOnly, afterCVSS, afterKey, 4)
		if len(page) == 0 {
			return all
		}
		all = append(all, page...)
		if len(page) < 4 {
			return all
		}
		last := strings.Split(page[len(page)-1], "\x1f")
		if _, err := fmt.Sscanf(last[1], "%f", &afterCVSS); err != nil {
			t.Fatalf("parse cursor cvss %q: %v", last[1], err)
		}
		afterKey = last[0]
	}
}

// TestSupplyChainAdvisoryCatalogFilteredRollupMatchesLive is the #11492
// byte-identical-output cell: the filtered query walks the same pages as
// the unfiltered-shape query across the filter matrix, so the prefilter is
// provably a pure performance bound, not a semantic change. The matrix pins
// case-variant, miss, and LIKE-metachar filters, a two-kept-cve-row group
// whose matching severity sits on the non-top-cvss row, and a filtered
// multi-page keyset walk.
func TestSupplyChainAdvisoryCatalogFilteredRollupMatchesLive(t *testing.T) {
	ctx, db, now := readinessScopeLiveDatabase(t)

	// Newest-copy edge: two GHSA window copies, older 9.8 plus newer 5.0.
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767225600000000-1767312000000000", "generation:ghsa-d1",
		"diff-older", "CVE-2026-9501", "GHSA-diff-aaaa-bbbb", "2026-10-01T00:00:00Z", 9.8, "pkg:old/a")
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767312000000000-1767398400000000", "generation:ghsa-d2",
		"diff-newer", "CVE-2026-9501", "GHSA-diff-aaaa-bbbb", "2026-11-01T00:00:00Z", 5.0, "pkg:new/a")
	// Packageless-winner edge: the winning copy names no package.
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767480000000000-1767566400000000", "generation:ghsa-d3",
		"diff-pl-old", "CVE-2026-9502", "GHSA-diff-cccc-dddd", "2026-10-01T00:00:00Z", 9.8, "pkg:old/b")
	seedGHSACatalogCopyCVEOnly(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767566400000000-1767652800000000", "generation:ghsa-d4",
		"diff-pl-new", "CVE-2026-9502", "GHSA-diff-cccc-dddd", "2026-11-01T00:00:00Z", 5.0)
	// Package-only edge: tombstoned CVE copy beside a live winner copy.
	seedGHSACatalogPackageOnly(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767739200000000-1767825600000000", "generation:ghsa-d5",
		"diff-po", "CVE-2026-9503", "GHSA-diff-eeee-ffff", "pkg:orphan/c")
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767825600000000-1767912000000000", "generation:ghsa-d6",
		"diff-po-win", "CVE-2026-9503", "GHSA-diff-eeee-ffff", "2026-11-01T00:00:00Z", 5.0, "pkg:winner/c")

	// NVD advisory with KEV and duplicate package ids across two facts.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-diff-d", "generation:proof-nvd-d")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-d", "generation:proof-nvd-d",
		"diff-d-cve", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "severity_label": "CRITICAL",
			"cvss_score": 9.8, "published_at": "2024-01-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-d", "generation:proof-nvd-d",
		"diff-d-pkg1", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "package_id": "pkg:npm/dup",
			"ecosystem": "npm", "purl": "pkg:npm/dup@1.0.0",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-d", "generation:proof-nvd-d",
		"diff-d-pkg2", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "package_id": "pkg:npm/dup",
			"ecosystem": "npm", "purl": "pkg:npm/dup@2.0.0",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-d", "generation:proof-nvd-d",
		"diff-d-kev", "vulnerability.known_exploited", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "cisa",
		})

	// NULL-cvss edge: no cvss_score and no severity_label sort last.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-diff-e", "generation:proof-nvd-e")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-e", "generation:proof-nvd-e",
		"diff-e-cve", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9505", "source": "nvd", "published_at": "2024-02-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-e", "generation:proof-nvd-e",
		"diff-e-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9505", "source": "nvd", "package_id": "pkg:pypi/solo",
			"ecosystem": "pypi",
		})

	// Pure-tombstone edge: the only CVE copy is tombstoned, so the advisory
	// never appears.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-diff-f", "generation:proof-nvd-f")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-f", "generation:proof-nvd-f",
		"diff-f-cve", "vulnerability.cve", true, map[string]any{
			"cve_id": "CVE-2026-9506", "source": "nvd", "severity_label": "HIGH", "cvss_score": 7.5,
		})

	// Retraction edge: the newer copy is withdrawn, so the older live copy wins.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/diff-g1", "generation:ghsa-d7")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/diff-g1", "generation:ghsa-d7",
		"diff-g-old", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-diff-gggg-hhhh", "ghsa_id": "GHSA-diff-gggg-hhhh",
			"source": "ghsa", "modified_at": "2026-10-01T00:00:00Z",
			"severity_label": "HIGH", "cvss_score": 7.5,
		})
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/diff-g2", "generation:ghsa-d8")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/diff-g2", "generation:ghsa-d8",
		"diff-g-new", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-diff-gggg-hhhh", "ghsa_id": "GHSA-diff-gggg-hhhh",
			"source": "ghsa", "modified_at": "2026-11-01T00:00:00Z", "status": "withdrawn",
			"severity_label": "CRITICAL", "cvss_score": 9.8,
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/diff-g2", "generation:ghsa-d8",
		"diff-g-new-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-diff-gggg-hhhh",
			"source": "ghsa", "package_id": "pkg:npm/retracted", "ecosystem": "npm",
		})

	// Two-kept-cve edge: one group with two live CVE rows whose labels
	// differ across cvss ranks. The severity discovery branch matches any
	// row, so a MEDIUM filter vouches this key while the outer filter
	// reads the top-cvss row's CRITICAL label and drops it in both texts.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-diff-h", "generation:proof-nvd-h")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-h", "generation:proof-nvd-h",
		"diff-h-cve-top", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "severity_label": "CRITICAL",
			"cvss_score": 9.8, "published_at": "2024-03-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-h", "generation:proof-nvd-h",
		"diff-h-cve-low", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "severity_label": "MEDIUM",
			"cvss_score": 4.3, "published_at": "2024-03-02T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-diff-h", "generation:proof-nvd-h",
		"diff-h-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "package_id": "pkg:go/example",
			"ecosystem": "go",
		})

	matrix := []struct {
		name           string
		severity       string
		ecosystem      string
		query          string
		kevOnly        bool
		afterCVSS      float64
		afterKey       string
		singlePageOnly bool
		// wantEmpty pins miss cells non-vacuous: the baseline itself must
		// return zero rows, not merely agree with the filtered text.
		wantEmpty bool
		// wantNonEmpty pins match cells non-vacuous: the baseline must
		// return at least one row.
		wantNonEmpty bool
		// wantKeys pins the exact advisory keys in page order when set.
		wantKeys []string
	}{
		{name: "empty"},
		{name: "severity high", severity: "HIGH", wantNonEmpty: true},
		{name: "severity critical", severity: "CRITICAL", wantNonEmpty: true},
		{name: "severity medium", severity: "MEDIUM", wantKeys: []string{"CVE-2026-9502"}},
		{name: "severity lowercase", severity: "high", wantNonEmpty: true},
		{name: "severity mixed case", severity: "cRiTiCaL", wantNonEmpty: true},
		{name: "severity medium on non-top row", severity: "MEDIUM", wantKeys: []string{"CVE-2026-9502"}},
		{name: "severity medium lowercase", severity: "medium", wantKeys: []string{"CVE-2026-9502"}},
		{name: "severity miss", severity: "LOW", wantEmpty: true},
		{name: "ecosystem npm", ecosystem: "npm", wantNonEmpty: true},
		{name: "ecosystem pypi", ecosystem: "pypi", wantNonEmpty: true},
		{name: "ecosystem uppercase", ecosystem: "NPM", wantNonEmpty: true},
		{name: "ecosystem mixed case", ecosystem: "Go", wantKeys: []string{"CVE-2026-9508"}},
		{name: "ecosystem miss", ecosystem: "cobol", wantEmpty: true},
		{name: "query cve", query: "CVE-2026-950", wantNonEmpty: true},
		{name: "query ghsa", query: "GHSA-diff-aaaa", wantNonEmpty: true},
		{name: "query package", query: "pkg:npm/dup", wantNonEmpty: true},
		{name: "query purl", query: "pkg:npm/dup@2", wantNonEmpty: true},
		{name: "query lowercase cve prefix", query: "cve-2026-950", wantNonEmpty: true},
		{name: "query lowercase ghsa", query: "ghsa-diff-aaaa", wantNonEmpty: true},
		{name: "query like-metachar underscore", query: "CVE-2026-950_", wantNonEmpty: true},
		{name: "query like-metachar percent", query: "CVE-2026-9504%", wantKeys: []string{"CVE-2026-9504"}},
		{name: "query miss", query: "CVE-9999-nope", wantEmpty: true},
		{name: "kev", kevOnly: true, wantNonEmpty: true},
		{name: "severity plus ecosystem", severity: "HIGH", ecosystem: "npm", wantNonEmpty: true},
		{name: "severity plus query", severity: "CRITICAL", query: "CVE-2026-9504", wantNonEmpty: true},
		{name: "ecosystem plus kev", ecosystem: "npm", kevOnly: true, wantNonEmpty: true},
		{name: "all filters", severity: "HIGH", ecosystem: "npm", query: "CVE-2026", kevOnly: true},
		{name: "cursor mid", afterCVSS: 9.8, afterKey: "CVE-2026-9501", singlePageOnly: true},
		{name: "cursor tail", afterCVSS: 5.0, afterKey: "CVE-2026-9505", singlePageOnly: true},
	}
	for _, tc := range matrix {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var oldRows, newRows []string
			if tc.singlePageOnly {
				oldRows = runCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly, tc.afterCVSS, tc.afterKey, 4)
				newRows = runCatalogQueryText(t, ctx, db, advisory.ListCatalogFilteredQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly, tc.afterCVSS, tc.afterKey, 4)
			} else {
				oldRows = walkCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly)
				newRows = walkCatalogQueryText(t, ctx, db, advisory.ListCatalogFilteredQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly)
			}
			if tc.wantEmpty && len(oldRows) != 0 {
				t.Fatalf("miss cell %q returns %d baseline rows, want 0", tc.name, len(oldRows))
			}
			if tc.wantNonEmpty && len(oldRows) == 0 {
				t.Fatalf("match cell %q returns 0 baseline rows, the seed does not exercise it", tc.name)
			}
			if len(tc.wantKeys) > 0 {
				keys := make([]string, 0, len(oldRows))
				for _, row := range oldRows {
					keys = append(keys, strings.Split(row, "\x1f")[0])
				}
				if !slices.Equal(keys, tc.wantKeys) {
					t.Fatalf("match cell %q baseline keys = %v, want %v", tc.name, keys, tc.wantKeys)
				}
			}
			if len(oldRows) != len(newRows) {
				t.Fatalf("row count = %d (filtered) vs %d (baseline)", len(newRows), len(oldRows))
			}
			for i := range oldRows {
				if oldRows[i] != newRows[i] {
					t.Fatalf("row %d bytes differ:\n old %q\n new %q", i, oldRows[i], newRows[i])
				}
			}
		})
	}

	// Filtered multi-page walk: ecosystem npm matches five groups
	// (CVE-2026-9501/9502/9503/9504/9507), so a limit-2 walk spans three
	// pages on both texts. The page-count assertion keeps this cell from
	// passing vacuously on a single page.
	{
		walkPages := func(query, severity, ecosystem, q string, kevOnly bool, limit int) [][]string {
			var pages [][]string
			afterCVSS, afterKey := 0.0, ""
			for {
				page := runCatalogQueryText(t, ctx, db, query, severity, ecosystem, q, kevOnly, afterCVSS, afterKey, limit)
				if len(page) == 0 {
					return pages
				}
				pages = append(pages, page)
				if len(page) < limit {
					return pages
				}
				last := strings.Split(page[len(page)-1], "\x1f")
				if _, err := fmt.Sscanf(last[1], "%f", &afterCVSS); err != nil {
					t.Fatalf("parse multi-page cursor cvss %q: %v", last[1], err)
				}
				afterKey = last[0]
			}
		}
		oldPages := walkPages(advisory.ListCatalogQuery, "", "npm", "", false, 2)
		newPages := walkPages(advisory.ListCatalogFilteredQuery, "", "npm", "", false, 2)
		if len(oldPages) < 2 {
			t.Fatalf("filtered multi-page walk spans %d page(s), want >= 2", len(oldPages))
		}
		if len(oldPages) != len(newPages) {
			t.Fatalf("multi-page walk page count = %d (filtered) vs %d (baseline)", len(newPages), len(oldPages))
		}
		for i := range oldPages {
			if len(oldPages[i]) != len(newPages[i]) {
				t.Fatalf("multi-page walk page %d row count = %d (filtered) vs %d (baseline)",
					i, len(newPages[i]), len(oldPages[i]))
			}
			for j := range oldPages[i] {
				if oldPages[i][j] != newPages[i][j] {
					t.Fatalf("multi-page walk page %d row %d bytes differ:\n old %q\n new %q",
						i, j, oldPages[i][j], newPages[i][j])
				}
			}
		}
	}
}
