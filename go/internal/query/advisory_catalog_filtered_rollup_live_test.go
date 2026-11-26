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
// provably a pure performance bound, not a semantic change.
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

	matrix := []struct {
		name           string
		severity       string
		ecosystem      string
		query          string
		kevOnly        bool
		afterCVSS      float64
		afterKey       string
		singlePageOnly bool
	}{
		{name: "empty"},
		{name: "severity high", severity: "HIGH"},
		{name: "severity critical", severity: "CRITICAL"},
		{name: "severity medium", severity: "MEDIUM"},
		{name: "ecosystem npm", ecosystem: "npm"},
		{name: "ecosystem pypi", ecosystem: "pypi"},
		{name: "query cve", query: "CVE-2026-950"},
		{name: "query ghsa", query: "GHSA-diff-aaaa"},
		{name: "query package", query: "pkg:npm/dup"},
		{name: "query purl", query: "pkg:npm/dup@2"},
		{name: "kev", kevOnly: true},
		{name: "severity plus ecosystem", severity: "HIGH", ecosystem: "npm"},
		{name: "severity plus query", severity: "CRITICAL", query: "CVE-2026-9504"},
		{name: "ecosystem plus kev", ecosystem: "npm", kevOnly: true},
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
}
