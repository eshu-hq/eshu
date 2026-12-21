// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11103/#11116 disposable PostgreSQL 18 proof that advisory_id/ghsa_id/osv_id filters (all folded into AdvisoryID by the handlers) return a canonical-CVE winner whose provenance.advisory_group_members carries the source GHSA id across the winners list, the legacy fact list, winners aggregates, and grouped inventory, that a non-member id returns zero rows, that granted supports reads, the ProfilePrecise supplement branch B, and legacy fact aggregates widen the same way, that a NULL-payload or missing-provenance row still matches its exact advisory_id, that the parenthesized OR never leaks across repository or grant filters, and that the exact shipped winners OR query keeps its baseline plans over a 20k-row corpus (repository-scoped index scan; unscoped sequential scan, since winners has no advisory_id B-tree); reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/testutil/supportssync"
)

const (
	sourceAdvisoryGHSA = "GHSA-xxxx-yyyy-zzzz"
	sourceAdvisoryCVE  = "CVE-2026-33750"
)

// TestSourceAdvisoryFilterWideningLive seeds one CVE-keyed finding whose
// advisory_group_members carry the source GHSA id plus one unrelated
// sibling, then proves the source id finds the canonical winner on every
// read surface the handlers fold ghsa_id/osv_id into.
func TestSourceAdvisoryFilterWideningLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)

	groupedLiveScope(t, ctx, database, "git-repository-scope:repository:srcadv", "gen:srcadv")
	target := groupedLiveFindingPayload("srcadv1", "srcadv", 80, 9.0)
	target["cve_id"] = sourceAdvisoryCVE
	target["advisory_id"] = sourceAdvisoryCVE
	target["service_ids"] = []string{"service:srcadv"}
	target["provenance"] = map[string]any{
		"advisory_group_members": []string{sourceAdvisoryGHSA, sourceAdvisoryCVE},
	}
	groupedLiveFact(t, ctx, database, "finding:srcadv1", "git-repository-scope:repository:srcadv", "gen:srcadv", FindingFactKind, target)

	sibling := groupedLiveFindingPayload("srcadv2", "srcadv", 70, 8.0)
	sibling["cve_id"] = "CVE-2026-99999"
	sibling["advisory_id"] = "CVE-2026-99999"
	sibling["service_ids"] = []string{"service:srcadv"}
	sibling["provenance"] = map[string]any{
		"advisory_group_members": []string{"GHSA-other-0000", "CVE-2026-99999"},
	}
	groupedLiveFact(t, ctx, database, "finding:srcadv2", "git-repository-scope:repository:srcadv", "gen:srcadv", FindingFactKind, sibling)

	groupedLiveScope(t, ctx, database, "git-repository-scope:repository:srcadvb", "gen:srcadvb")
	const branchBGHSA = "GHSA-bbbb-cccc-dddd"
	preciseSupport := groupedLiveFindingPayload("srcadv3", "srcadv", 20, 5.0)
	preciseSupport["cve_id"] = "CVE-2026-33751"
	preciseSupport["advisory_id"] = "CVE-2026-33751"
	preciseSupport["provenance"] = map[string]any{"advisory_group_members": []string{branchBGHSA, "CVE-2026-33751"}}
	groupedLiveFact(t, ctx, database, "finding:srcadv3:a", "git-repository-scope:repository:srcadv", "gen:srcadv", FindingFactKind, preciseSupport)
	loudWinner := groupedLiveFindingPayload("srcadv3", "srcadv", 90, 5.0)
	loudWinner["cve_id"] = "CVE-2026-33751"
	loudWinner["advisory_id"] = "CVE-2026-33751"
	loudWinner["detection_profile"] = ProfileComprehensive
	loudWinner["match_reason"] = "dpkg_affected_range"
	loudWinner["provenance"] = map[string]any{"advisory_group_members": []string{branchBGHSA, "CVE-2026-33751"}}
	groupedLiveFact(t, ctx, database, "finding:srcadv3:b", "git-repository-scope:repository:srcadvb", "gen:srcadvb", FindingFactKind, loudWinner)
	// Missing-provenance row: exact advisory_id must still match.
	noProv := groupedLiveFindingPayload("srcadv4", "srcadv", 60, 7.0)
	noProv["cve_id"] = "CVE-2026-33753"
	noProv["advisory_id"] = "CVE-2026-33753"
	groupedLiveFact(t, ctx, database, "finding:srcadv4", "git-repository-scope:repository:srcadv", "gen:srcadv", FindingFactKind, noProv)
	supportssync.SyncSupportsFromFacts(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	winners := PostgresFindingStore{DB: database, ReadFromWinners: true}
	legacy := PostgresFindingStore{DB: database, ReadFromWinners: false}
	assertList := func(t *testing.T, store PostgresFindingStore, advisory string, want int) {
		t.Helper()
		rows, err := store.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, AdvisoryID: advisory})
		if err != nil {
			t.Fatalf("list advisory=%s: %v", advisory, err)
		}
		if len(rows) != want {
			t.Fatalf("list advisory=%s rows = %d, want %d", advisory, len(rows), want)
		}
	}
	for _, store := range []PostgresFindingStore{winners, legacy} {
		assertList(t, store, sourceAdvisoryGHSA, 1)
		assertList(t, store, sourceAdvisoryCVE, 1)
		assertList(t, store, "GHSA-nope-nope-nope", 0)
		assertList(t, store, "GHSA-other-0000", 1)
	}

	aggWinners := PostgresAggregateStore{DB: database, ReadFromWinners: true}
	for _, tc := range []struct {
		advisory string
		want     int
	}{{sourceAdvisoryGHSA, 1}, {sourceAdvisoryCVE, 1}, {"GHSA-nope-nope-nope", 0}} {
		count, err := aggWinners.CountSupplyChainImpactFindings(ctx, AggregateFilter{AdvisoryID: tc.advisory})
		if err != nil {
			t.Fatalf("aggregate count advisory=%s: %v", tc.advisory, err)
		}
		if count.TotalFindings != tc.want {
			t.Fatalf("aggregate count advisory=%s = %d, want %d", tc.advisory, count.TotalFindings, tc.want)
		}
	}

	grouped := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	page, err := grouped.SupplyChainImpactGroupedInventory(ctx, AggregateFilter{AdvisoryID: sourceAdvisoryGHSA}, GroupedInventoryByService, 50, 0)
	if err != nil {
		t.Fatalf("grouped inventory: %v", err)
	}
	if page.DistinctFindings != 1 {
		t.Fatalf("grouped DistinctFindings = %d, want 1", page.DistinctFindings)
	}
	// Service attribution comes from runtime mapping facts this seed does
	// not plant, so the one widened finding lands in the unattributed
	// bucket; the bucket value is not what this test proves.
	if len(page.Rows) != 1 || page.Rows[0].Count != 1 {
		t.Fatalf("grouped rows %+v, want exactly one bucket counting 1", page.Rows)
	}
	// Legacy fact aggregates (aggregates_queries.go) widen the same way.
	aggLegacy := PostgresAggregateStore{DB: database, ReadFromWinners: false}
	if count, err := aggLegacy.CountSupplyChainImpactFindings(ctx, AggregateFilter{AdvisoryID: sourceAdvisoryGHSA}); err != nil || count.TotalFindings != 1 {
		t.Fatalf("legacy aggregate GHSA = %d, %v; want 1", count.TotalFindings, err)
	}
	// Granted supports reads (findings_supports_queries.go): a scope grant
	// routes the list and the count to the per-support table.
	grantedList, err := winners.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, AdvisoryID: sourceAdvisoryGHSA, AllowedScopeIDs: []string{"git-repository-scope:repository:srcadv"}})
	if err != nil || len(grantedList) != 1 {
		t.Fatalf("granted supports list GHSA = %d rows, %v; want 1", len(grantedList), err)
	}
	if count, err := aggWinners.CountSupplyChainImpactFindings(ctx, AggregateFilter{AdvisoryID: sourceAdvisoryGHSA, AllowedScopeIDs: []string{"git-repository-scope:repository:srcadv"}}); err != nil || count.TotalFindings != 1 {
		t.Fatalf("granted supports count GHSA = %d, %v; want 1", count.TotalFindings, err)
	}
	// Cross-scope / cross-repository isolation: the parenthesized OR must
	// never leak a member match past the AND-ed grant or repository filter.
	if rows, err := winners.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, AdvisoryID: sourceAdvisoryGHSA, RepositoryID: "repository:other"}); err != nil || len(rows) != 0 {
		t.Fatalf("cross-repo list GHSA = %d rows, %v; want 0", len(rows), err)
	}
	if rows, err := winners.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, AdvisoryID: sourceAdvisoryGHSA, AllowedScopeIDs: []string{"git-repository-scope:repository:other"}}); err != nil || len(rows) != 0 {
		t.Fatalf("cross-grant list GHSA = %d rows, %v; want 0", len(rows), err)
	}

	// Supplement branch B (supplement_sql.go): the winner (comprehensive,
	// score 90, scope B) fails the precise filter, so only branch B can
	// return the key, and branch B selects candidates by the widened
	// advisory predicate on the winner row.
	if rows, err := winners.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, AdvisoryID: branchBGHSA, Status: "affected_exact", DetectionProfile: ProfilePrecise}); err != nil || len(rows) != 1 {
		t.Fatalf("supplement branch B list GHSA = %d rows, %v; want 1", len(rows), err)
	}
	assertList(t, legacy, "CVE-2026-33753", 1)
	// JSON-null payload winners row (the column is NOT NULL): the ? arm is
	// NULL, the exact arm still wins. A SQL NULL payload behaves the same.
	if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_canonical_winners (canonical_key, winner_fact_id, finding_id, advisory_id, cve_id, payload, materialized_at) VALUES ('ck:srcadv-null', 'fact:srcadv-null', 'finding:srcadv-null', 'CVE-2026-33754', 'CVE-2026-33754', 'null'::jsonb, NOW())`); err != nil {
		t.Fatalf("insert NULL-payload winner: %v", err)
	}
	var sqlNullCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM (VALUES ('CVE-2026-33754', NULL::jsonb)) AS w(advisory_id, payload) WHERE (w.advisory_id = $1 OR (w.payload #> '{provenance,advisory_group_members}') ? $1)`, "CVE-2026-33754").Scan(&sqlNullCount); err != nil || sqlNullCount != 1 {
		t.Fatalf("SQL NULL-payload exact match = %d, %v; want 1", sqlNullCount, err)
	}
	var nullCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners AS w WHERE (w.advisory_id = $1 OR (w.payload #> '{provenance,advisory_group_members}') ? $1)`, "CVE-2026-33754").Scan(&nullCount); err != nil || nullCount != 1 {
		t.Fatalf("NULL-payload exact match = %d, %v; want 1", nullCount, err)
	}
}

// TestSourceAdvisoryShippedQueryPlanLive runs EXPLAIN (ANALYZE, BUFFERS)
// on the exact shipped winners OR predicate over a 20k-row corpus and
// records the honest baseline: winners has no advisory_id-leading
// B-tree, so PostgreSQL cannot plan a BitmapOr and the unscoped query
// sequential-scans exactly as the pre-widening exact-only predicate did;
// the repository-scoped query keeps using its repository index. No
// winners members GIN is added (the table already carries 16 indexes and
// such a GIN would be unreachable); supports reads already have
// migration 341's members GIN plus advisory_id index arms.
func TestSourceAdvisoryShippedQueryPlanLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners
  (canonical_key, winner_fact_id, finding_id, advisory_id, cve_id, repository_id, payload, materialized_at)
SELECT 'ck:' || g, 'fact:' || g, 'finding:' || g,
       'CVE-2026-' || g, 'CVE-2026-' || g, 'repository:r' || (g % 100),
       jsonb_build_object('provenance', jsonb_build_object('advisory_group_members',
         CASE WHEN g = 42 THEN '["`+sourceAdvisoryGHSA+`","CVE-2026-33750"]'::jsonb
              ELSE jsonb_build_array('GHSA-pad-' || g, 'CVE-2026-' || g) END)),
       NOW()
FROM generate_series(1, 20000) AS g`); err != nil {
		t.Fatalf("seed winners corpus: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("analyze winners: %v", err)
	}
	explain := func(query string, args ...any) string {
		t.Helper()
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			plan.WriteString(line + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("plan rows: %v", err)
		}
		return plan.String()
	}
	const shipped = `SELECT canonical_key FROM supply_chain_impact_canonical_winners AS w WHERE (w.advisory_id = $1 OR (w.payload #> '{provenance,advisory_group_members}') ? $1)`
	unscoped := explain(shipped, sourceAdvisoryGHSA)
	t.Logf("unscoped shipped OR plan:\n%s", unscoped)
	if strings.Contains(unscoped, "supply_chain_impact_canonical_winners_members_idx") {
		t.Fatalf("plan uses a winners members index that must not exist:\n%s", unscoped)
	}
	scoped := explain(`SELECT canonical_key FROM supply_chain_impact_canonical_winners AS w WHERE w.repository_id = $2 AND (w.advisory_id = $1 OR (w.payload #> '{provenance,advisory_group_members}') ? $1)`, sourceAdvisoryGHSA, "repository:r42")
	t.Logf("repo-scoped shipped OR plan:\n%s", scoped)
	if strings.Contains(scoped, "Seq Scan on supply_chain_impact_canonical_winners") {
		t.Fatalf("repo-scoped shipped query regressed to a sequential scan:\n%s", scoped)
	}
	if !strings.Contains(scoped, "Index Scan") && !strings.Contains(scoped, "Bitmap") {
		t.Fatalf("repo-scoped shipped query uses no index:\n%s", scoped)
	}
	var widenedCount int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners AS w WHERE (w.advisory_id = $1 OR (w.payload #> '{provenance,advisory_group_members}') ? $1)`, sourceAdvisoryGHSA).Scan(&widenedCount); err != nil || widenedCount != 1 {
		t.Fatalf("widened predicate = %d, %v; want 1", widenedCount, err)
	}
}
