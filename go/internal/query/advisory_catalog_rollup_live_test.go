// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11492 disposable PostgreSQL proof of advisory_catalog_rollup parity with ListCatalogQuery, capture triggers, 1-hop GHSA key flips, scope deletion via reverse scope index, concurrent dirty drain safety, and EXPLAIN (ANALYZE, BUFFERS) index engagement
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func seedRollupParityCorpus(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767225600000000-1767312000000000", "generation:ghsa-r1",
		"roll-older", "CVE-2026-9501", "GHSA-roll-aaaa-bbbb", "2026-10-01T00:00:00Z", 9.8, "pkg:old/a")
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767312000000000-1767398400000000", "generation:ghsa-r2",
		"roll-newer", "CVE-2026-9501", "GHSA-roll-aaaa-bbbb", "2026-11-01T00:00:00Z", 5.0, "pkg:new/a")

	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767480000000000-1767566400000000", "generation:ghsa-r3",
		"roll-pl-old", "CVE-2026-9502", "GHSA-roll-cccc-dddd", "2026-10-01T00:00:00Z", 9.8, "pkg:old/b")
	seedGHSACatalogCopyCVEOnly(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767566400000000-1767652800000000", "generation:ghsa-r4",
		"roll-pl-new", "CVE-2026-9502", "GHSA-roll-cccc-dddd", "2026-11-01T00:00:00Z", 5.0)

	seedGHSACatalogPackageOnly(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767739200000000-1767825600000000", "generation:ghsa-r5",
		"roll-po", "CVE-2026-9503", "GHSA-roll-eeee-ffff", "pkg:orphan/c")
	seedGHSACatalogCopy(t, ctx, db, now,
		"vuln-intel://ghsa/reviewed/_window/1767825600000000-1767912000000000", "generation:ghsa-r6",
		"roll-po-win", "CVE-2026-9503", "GHSA-roll-eeee-ffff", "2026-11-01T00:00:00Z", 5.0, "pkg:winner/c")

	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-roll-d", "generation:proof-nvd-roll-d")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-d", "generation:proof-nvd-roll-d",
		"roll-d-cve", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "severity_label": "CRITICAL",
			"cvss_score": 9.8, "published_at": "2024-01-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-d", "generation:proof-nvd-roll-d",
		"roll-d-pkg1", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "package_id": "pkg:npm/dup",
			"ecosystem": "npm", "purl": "pkg:npm/dup@1.0.0",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-d", "generation:proof-nvd-roll-d",
		"roll-d-pkg2", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "nvd", "package_id": "pkg:npm/dup",
			"ecosystem": "npm", "purl": "pkg:npm/dup@2.0.0",
		})
	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/kev-roll-d", "generation:proof-kev-roll-d")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/kev-roll-d", "generation:proof-kev-roll-d",
		"roll-d-kev", "vulnerability.known_exploited", false, map[string]any{
			"cve_id": "CVE-2026-9504", "source": "cisa",
		})

	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-roll-e", "generation:proof-nvd-roll-e")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-e", "generation:proof-nvd-roll-e",
		"roll-e-cve", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9505", "source": "nvd", "published_at": "2024-02-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-e", "generation:proof-nvd-roll-e",
		"roll-e-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9505", "source": "nvd", "package_id": "pkg:pypi/solo",
			"ecosystem": "pypi",
		})

	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-roll-f", "generation:proof-nvd-roll-f")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-f", "generation:proof-nvd-roll-f",
		"roll-f-cve", "vulnerability.cve", true, map[string]any{
			"cve_id": "CVE-2026-9506", "source": "nvd", "severity_label": "HIGH", "cvss_score": 7.5,
		})

	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/roll-g1", "generation:ghsa-r7")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/roll-g1", "generation:ghsa-r7",
		"roll-g-old", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-roll-gggg-hhhh", "ghsa_id": "GHSA-roll-gggg-hhhh",
			"source": "ghsa", "modified_at": "2026-10-01T00:00:00Z",
			"severity_label": "HIGH", "cvss_score": 7.5,
		})
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/roll-g2", "generation:ghsa-r8")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/roll-g2", "generation:ghsa-r8",
		"roll-g-new", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-roll-gggg-hhhh", "ghsa_id": "GHSA-roll-gggg-hhhh",
			"source": "ghsa", "modified_at": "2026-11-01T00:00:00Z", "status": "withdrawn",
			"severity_label": "CRITICAL", "cvss_score": 9.8,
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/roll-g2", "generation:ghsa-r8",
		"roll-g-new-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9507", "advisory_id": "GHSA-roll-gggg-hhhh",
			"source": "ghsa", "package_id": "pkg:npm/retracted", "ecosystem": "npm",
		})

	seedCatalogScope(t, ctx, db, now, "vuln-intel://proof/nvd-roll-h", "generation:proof-nvd-roll-h")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-h", "generation:proof-nvd-roll-h",
		"roll-h-cve-top", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "severity_label": "CRITICAL",
			"cvss_score": 9.8, "published_at": "2024-03-01T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-h", "generation:proof-nvd-roll-h",
		"roll-h-cve-low", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "severity_label": "MEDIUM",
			"cvss_score": 4.3, "published_at": "2024-03-02T00:00:00Z",
		})
	seedCatalogFact(t, ctx, db, now, "vuln-intel://proof/nvd-roll-h", "generation:proof-nvd-roll-h",
		"roll-h-pkg", "vulnerability.affected_package", false, map[string]any{
			"cve_id": "CVE-2026-9508", "source": "nvd", "package_id": "pkg:go/example",
			"ecosystem": "go",
		})
}

func runRollupFilterQuery(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	filter advisory.CatalogFilter,
) []string {
	t.Helper()
	sqlText, args := advisory.BuildCatalogRollupQuery(filter)
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		t.Fatalf("query rollup catalog (%+v): %v\nSQL:\n%s", filter, err, sqlText)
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
			t.Fatalf("scan rollup catalog row: %v", err)
		}
		out = append(out, strings.Join([]string{
			key, fmt.Sprintf("%.10f", cvss), sev.String, cve.String, ghsa.String, pub.String,
			fmt.Sprintf("%v", []string(sources)), fmt.Sprintf("%v", []string(ecos)),
			fmt.Sprintf("%v", []string(pkgs)), fmt.Sprintf("%v", kev),
		}, "\x1f"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rollup catalog rows: %v", err)
	}
	return out
}

func walkRollupFilterQuery(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	severity, ecosystem, query string,
	kevOnly bool,
) []string {
	t.Helper()
	var all []string
	afterCVSS, afterKey := 0.0, ""
	for {
		page := runRollupFilterQuery(t, ctx, db, advisory.CatalogFilter{
			Severity:  severity,
			Ecosystem: ecosystem,
			Query:     query,
			KEVOnly:   kevOnly,
			AfterCVSS: afterCVSS,
			AfterKey:  afterKey,
			Limit:     4,
		})
		if len(page) == 0 {
			return all
		}
		all = append(all, page...)
		if len(page) < 4 {
			return all
		}
		last := strings.Split(page[len(page)-1], "\x1f")
		if _, err := fmt.Sscanf(last[1], "%f", &afterCVSS); err != nil {
			t.Fatalf("parse rollup cursor cvss %q: %v", last[1], err)
		}
		afterKey = last[0]
	}
}

func assertRollupMatchesLiveFullWalk(t *testing.T, ctx context.Context, db *sql.DB, label string) {
	t.Helper()
	liveRows := walkCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery, "", "", "", false)
	rollupRows := walkRollupFilterQuery(t, ctx, db, "", "", "", false)
	if !slices.Equal(liveRows, rollupRows) {
		t.Fatalf("%s: rollup mismatch\n live   (%d): %v\n rollup (%d): %v", label, len(liveRows), liveRows, len(rollupRows), rollupRows)
	}
}

func TestAdvisoryCatalogRollupParityLive(t *testing.T) {
	ctx, db, now := readinessScopeLiveDatabase(t)
	seedRollupParityCorpus(t, ctx, db, now)

	// Before backfill completes, auto-switch must fall back cleanly to live.
	catalogStore := advisory.NewPostgresCatalogStoreWithReadModel(storagepostgres.SQLDB{DB: db}, true)
	prePage, err := catalogStore.ListAdvisoryCatalog(ctx, advisory.CatalogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("pre-backfill ListAdvisoryCatalog: %v", err)
	}
	if prePage.ReadRoute != advisory.CatalogReadRouteLiveFallback {
		t.Fatalf("pre-backfill ReadRoute = %q, want %q", prePage.ReadRoute, advisory.CatalogReadRouteLiveFallback)
	}

	// Run bounded multi-batch full backfill (BatchSize=2 forces multiple batches + cursor advances).
	store := rollup.NewStore(db)
	store.BatchSize = 2
	sweepRes, err := store.RunFullSweep(ctx)
	if err != nil {
		t.Fatalf("RunFullSweep: %v", err)
	}
	if !sweepRes.Completed || sweepRes.BatchesCommitted < 3 {
		t.Fatalf("sweepRes = %+v, want Completed=true and >=3 batches", sweepRes)
	}

	// After backfill, auto-switch must serve from rollup.
	postPage, err := catalogStore.ListAdvisoryCatalog(ctx, advisory.CatalogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("post-backfill ListAdvisoryCatalog: %v", err)
	}
	if postPage.ReadRoute != advisory.CatalogReadRouteRollup {
		t.Fatalf("post-backfill ReadRoute = %q, want %q", postPage.ReadRoute, advisory.CatalogReadRouteRollup)
	}

	// Compare rollup query vs ListCatalogQuery across the complete filter matrix.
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
		{name: "severity lowercase", severity: "high"},
		{name: "severity mixed case", severity: "cRiTiCaL"},
		{name: "severity miss", severity: "LOW"},
		{name: "ecosystem npm", ecosystem: "npm"},
		{name: "ecosystem pypi", ecosystem: "pypi"},
		{name: "ecosystem uppercase", ecosystem: "NPM"},
		{name: "ecosystem mixed case", ecosystem: "Go"},
		{name: "ecosystem miss", ecosystem: "cobol"},
		{name: "query cve", query: "CVE-2026-950"},
		{name: "query ghsa", query: "GHSA-roll-aaaa"},
		{name: "query package", query: "pkg:npm/dup"},
		{name: "query purl", query: "pkg:npm/dup@2"},
		{name: "query lowercase cve", query: "cve-2026-950"},
		{name: "query lowercase ghsa", query: "ghsa-roll-aaaa"},
		{name: "query like underscore", query: "CVE-2026-950_"},
		{name: "query like percent", query: "CVE-2026-9504%"},
		{name: "query miss", query: "CVE-9999-nope"},
		{name: "kev", kevOnly: true},
		{name: "severity plus ecosystem", severity: "HIGH", ecosystem: "npm"},
		{name: "severity plus query", severity: "CRITICAL", query: "CVE-2026-9504"},
		{name: "ecosystem plus kev", ecosystem: "npm", kevOnly: true},
		{name: "all filters", severity: "HIGH", ecosystem: "npm", query: "CVE-2026", kevOnly: true},
		{name: "cursor mid", afterCVSS: 9.8, afterKey: "CVE-2026-9501", singlePageOnly: true},
		{name: "cursor tail", afterCVSS: 5.0, afterKey: "CVE-2026-9505", singlePageOnly: true},
	}
	for _, tc := range matrix {
		t.Run(tc.name, func(t *testing.T) {
			var liveRows, rollRows []string
			if tc.singlePageOnly {
				liveRows = runCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly, tc.afterCVSS, tc.afterKey, 4)
				rollRows = runRollupFilterQuery(t, ctx, db, advisory.CatalogFilter{
					Severity:  tc.severity,
					Ecosystem: tc.ecosystem,
					Query:     tc.query,
					KEVOnly:   tc.kevOnly,
					AfterCVSS: tc.afterCVSS,
					AfterKey:  tc.afterKey,
					Limit:     4,
				})
			} else {
				liveRows = walkCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly)
				rollRows = walkRollupFilterQuery(t, ctx, db,
					tc.severity, tc.ecosystem, tc.query, tc.kevOnly)
			}
			if !slices.Equal(liveRows, rollRows) {
				t.Fatalf("parity mismatch for %s:\n live   (%d): %v\n rollup (%d): %v",
					tc.name, len(liveRows), liveRows, len(rollRows), rollRows)
			}
		})
	}
}

func TestAdvisoryCatalogRollupTriggersAndDirtyDrainLive(t *testing.T) {
	ctx, db, now := readinessScopeLiveDatabase(t)
	store := rollup.NewStore(db)
	store.BatchSize = 2

	// 1. Non-vulnerability scope must NOT fire dirty trigger.
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ('repo://non-vuln', 'repository', 'git', 'repo://non-vuln', 'git', 'repo://non-vuln', $1, $1, 'active', 'gen:repo-1')`, now); err != nil {
		t.Fatalf("insert non-vuln scope: %v", err)
	}
	if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth != 0 {
		t.Fatalf("non-vuln scope dirty depth = (%d, %v), want (0, nil)", depth, err)
	}

	// 2. Seed initial corpus + GHSA advisory without CVE id yet.
	seedRollupParityCorpus(t, ctx, db, now)
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/flip-1", "generation:ghsa-flip-1")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/flip-1", "generation:ghsa-flip-1",
		"flip-1-cve", "vulnerability.cve", false, map[string]any{
			"advisory_id": "GHSA-flip-1111-2222", "ghsa_id": "GHSA-flip-1111-2222",
			"source": "ghsa", "modified_at": "2026-10-01T00:00:00Z",
			"severity_label": "HIGH", "cvss_score": 7.2,
		})

	if _, err := store.RunFullSweep(ctx); err != nil {
		t.Fatalf("initial RunFullSweep: %v", err)
	}
	// Drain initial dirty marks captured during seeding.
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("drain initial dirty marks: %v", err)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after initial backfill")

	// 3. 1-hop GHSA key flip: newer GHSA copy assigns CVE-2026-8888 to GHSA-flip-1111-2222.
	seedCatalogScope(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/flip-2", "generation:ghsa-flip-2")
	seedCatalogFact(t, ctx, db, now, "vuln-intel://ghsa/reviewed/_window/flip-2", "generation:ghsa-flip-2",
		"flip-2-cve", "vulnerability.cve", false, map[string]any{
			"cve_id": "CVE-2026-8888", "advisory_id": "GHSA-flip-1111-2222", "ghsa_id": "GHSA-flip-1111-2222",
			"source": "ghsa", "modified_at": "2026-11-01T00:00:00Z",
			"severity_label": "CRITICAL", "cvss_score": 9.1,
		})
	drainRes, err := store.DrainDirtyScopes(ctx)
	if err != nil {
		t.Fatalf("DrainDirtyScopes after GHSA flip: %v", err)
	}
	if drainRes.KeysRecomputed < 2 || drainRes.Deleted < 1 {
		t.Fatalf("expected 1-hop GHSA flip to recompute both keys and delete old key, got %+v", drainRes)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after 1-hop GHSA key flip")

	// 4. Deleting the newer GHSA scope must remove CVE-2026-8888 and restore GHSA-FLIP-1111-2222 via scope_keys + 1-hop expansion!
	if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = 'vuln-intel://ghsa/reviewed/_window/flip-2'`); err != nil {
		t.Fatalf("delete flip-2 scope: %v", err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("DrainDirtyScopes after flip-2 delete: %v", err)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after deleting newer GHSA scope")

	// 5. Deleting the KEV scope must flip kev from TRUE to FALSE via scope_keys.
	if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = 'vuln-intel://proof/kev-roll-d'`); err != nil {
		t.Fatalf("delete kev scope: %v", err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("DrainDirtyScopes after kev delete: %v", err)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after deleting KEV scope")

	// 6. Generation status transition active -> superseded triggers dirty mark and removes advisory.
	if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = 'vuln-intel://proof/nvd-roll-e'`); err != nil {
		t.Fatalf("supersede nvd-roll-e generation: %v", err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("DrainDirtyScopes after status supersede: %v", err)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after superseding generation status")

	// 6b. Direct INSERT of an already-active scope_generations row fires the INSERT trigger.
	if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE scope_id = 'vuln-intel://proof/nvd-roll-e'`); err != nil {
		t.Fatalf("delete superseded nvd-roll-e generation: %v", err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("drain after delete superseded gen: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations
		(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('vuln-intel://proof/nvd-roll-e', 'generation:proof-nvd-roll-e', 'schedule', $1, $1, 'active')`, now); err != nil {
		t.Fatalf("insert active scope_generations row: %v", err)
	}
	if _, depth, err := store.DirtyQueueDepth(ctx); err != nil || depth == 0 {
		t.Fatalf("dirty depth after direct active scope_generations INSERT = (%d, %v), want > 0", depth, err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("DrainDirtyScopes after direct active INSERT: %v", err)
	}
	assertRollupMatchesLiveFullWalk(t, ctx, db, "after direct active scope_generations INSERT")

	// 7. IS DISTINCT FROM zero-churn idempotency check.
	recomp, err := store.RecomputeKeys(ctx, []string{"CVE-2026-9504"})
	if err != nil {
		t.Fatalf("RecomputeKeys idempotency: %v", err)
	}
	if recomp.Upserted != 0 {
		t.Fatalf("expected 0 upserted rows on unchanged recompute (IS DISTINCT FROM), got %d", recomp.Upserted)
	}

	// 8. Higher contract_version causes reader fallback and maintainer stand-down.
	if _, err := db.ExecContext(ctx, `UPDATE advisory_catalog_rollup_state SET contract_version = $1 WHERE singleton = 1`, rollup.ContractVersion+1); err != nil {
		t.Fatalf("bump contract_version: %v", err)
	}
	ready, err := rollup.IsReady(ctx, storagepostgres.SQLDB{DB: db})
	if err != nil || ready {
		t.Fatalf("IsReady(higher contract) = (%v, %v), want (false, nil)", ready, err)
	}
	standDownRes, err := store.RunFullSweep(ctx)
	if err != nil || !standDownRes.StoodDown {
		t.Fatalf("RunFullSweep(higher contract) = (%+v, %v), want StoodDown=true", standDownRes, err)
	}
}
