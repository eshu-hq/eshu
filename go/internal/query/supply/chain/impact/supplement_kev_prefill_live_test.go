// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12366 disposable PostgreSQL 18 proof that the Route-V supplement probe picks the KEV copy of a score-tied KEV-mixed key from the payload expression while the typed known_exploited column is still FALSE (pre-fill), with EXPLAIN (ANALYZE, BUFFERS) in auto mode and a wire-level EXPLAIN (GENERIC_PLAN) of the shipped supplement list read reporting Sort / Incremental Sort presence over migration 343; reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestSupplementProbeKEVPreFillPickLive is the supplement half of the
// #12366 pre-fill misrank regression: the typed column is FALSE on every
// support (the fill has not run), yet the probe picks the KEV copy because
// it ranks by the payload expression (Option C reader matrix).
func TestSupplementProbeKEVPreFillPickLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	seedKEVMixedTieKey(t, ctx, database)
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}
	// Pre-fill state: the typed column has not been backfilled anywhere.
	if _, err := database.ExecContext(ctx, `UPDATE supply_chain_impact_finding_supports SET known_exploited = FALSE`); err != nil {
		t.Fatalf("plant pre-fill typed values: %v", err)
	}

	probeQuery := `
WITH c AS (
  SELECT canonical_key FROM supply_chain_impact_canonical_winners WHERE cve_id = 'CVE-2026-kev_tie'
)
SELECT source.fact_id, source.known_exploited FROM c
` + supplementProbe
	var factID string
	var kev bool
	if err := database.QueryRowContext(ctx, probeQuery).Scan(&factID, &kev); err != nil {
		t.Fatalf("supplement probe: %v", err)
	}
	if factID != "finding:kev_z_winner" || !kev {
		t.Fatalf("supplement probe picked %s kev=%v, want the KEV copy finding:kev_z_winner kev=true (typed column is FALSE: the pick must come from the payload)", factID, kev)
	}

	// Plan evidence, auto mode: report whether a Sort or Incremental Sort
	// node appears over migration 343's precise index.
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+probeQuery)
	if err != nil {
		t.Fatalf("explain supplement probe: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("explain scan: %v", err)
		}
		lines = append(lines, line)
	}
	_ = rows.Close()
	plan := strings.Join(lines, "\n")
	t.Logf("supplement probe auto plan (sort=%v incremental_sort=%v precise_idx=%v):\n%s",
		strings.Contains(plan, "Sort"), strings.Contains(plan, "Incremental Sort"),
		strings.Contains(plan, "supply_chain_impact_finding_supports_precise_key_ordered_idx"), plan)

	// Generic-plan shape of the shipped supplement list read, over the wire
	// (EXPLAIN (GENERIC_PLAN) on the simple protocol): the read must plan
	// without error and reach the supports table through an index cond.
	accesses, err := explainGenericAccesses(ctx, database, ListFindingsFromWinnersSupplementQuery, nil, nil)
	if err != nil {
		t.Fatalf("generic plan of supplement list read: %v", err)
	}
	t.Logf("supplement list generic-plan supports accesses: %v", accesses)
	if len(accesses) == 0 {
		t.Fatal("generic plan parsed no supports accesses")
	}
}

// TestGroupedInventoryNullAndOmittedKEVSortLastLive proves on live PostgreSQL
// 18 that groupedSupportsCanonicalFactsCTE (groupedInventorySupportsQuery) and
// groupedImageCanonicalFactsCTE (groupedInventoryImageQuery) coalesce missing
// and JSON-null known_exploited to FALSE so NULL never sorts ahead of TRUE
// under known_exploited DESC (#12366).
func TestGroupedInventoryNullAndOmittedKEVSortLastLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_null_a", "gen:r_null_a")
	groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_null_b", "gen:r_null_b")
	groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_null_c", "gen:r_null_c")

	const testImageRef = "ghcr.io/eshu/null-tie:1.0"
	omitted := groupedLiveFindingPayload("kev_null_tie", "r_null", 100, 9.8)
	omitted["finding_id"] = "finding:null_omitted"
	omitted["image_ref"] = testImageRef
	delete(omitted, "known_exploited")
	groupedLiveFact(t, ctx, database, "finding:null_a_omitted", "git-repository-scope:repository:r_null_a", "gen:r_null_a", FindingFactKind, omitted)

	nullVal := groupedLiveFindingPayload("kev_null_tie", "r_null", 100, 9.8)
	nullVal["finding_id"] = "finding:null_explicit"
	nullVal["image_ref"] = testImageRef
	nullVal["known_exploited"] = nil
	groupedLiveFact(t, ctx, database, "finding:null_b_explicit", "git-repository-scope:repository:r_null_b", "gen:r_null_b", FindingFactKind, nullVal)

	kevWin := groupedLiveFindingPayload("kev_null_tie", "r_null", 100, 2.0)
	delete(kevWin, "finding_id")
	kevWin["image_ref"] = testImageRef
	kevWin["known_exploited"] = true
	groupedLiveFact(t, ctx, database, "finding:null_z_kev", "git-repository-scope:repository:r_null_c", "gen:r_null_c", FindingFactKind, kevWin)

	runSupportsBackfillToCompletion(t, ctx, database)

	// Build 20 binds matching groupedSupportsBinds / groupedImageBinds ($1..$20;
	// $16 is include_suppressed, $17 image_ref, $18/$19 grants, $20 readAt).
	now := time.Now().UTC()
	for _, tc := range []struct {
		name     string
		cte      string
		imageRef string
	}{
		{"grouped supports CTE", groupedSupportsCanonicalFactsCTE, ""},
		{"grouped image CTE", groupedImageCanonicalFactsCTE, testImageRef},
	} {
		args := []any{
			"CVE-2026-kev_null_tie", "", "", "", "", "", "", "", "", "",
			"", "", "", 0, "", false, tc.imageRef,
			array.Of([]string{"repository:r_null"}), array.Of([]string(nil)), now,
		}
		var factID, severity string
		var kev bool
		if err := database.QueryRowContext(ctx, tc.cte+` SELECT fact_id, known_exploited, severity_bucket FROM source_winners`, args...).Scan(&factID, &kev, &severity); err != nil {
			t.Fatalf("%s source_winners query: %v", tc.name, err)
		}
		if factID != "finding:null_z_kev" || !kev || severity != "low" {
			t.Fatalf("%s source_winners picked (fact_id=%q, kev=%v, severity=%q), want (finding:null_z_kev, true, low)", tc.name, factID, kev, severity)
		}
		if err := database.QueryRowContext(ctx, tc.cte+` SELECT known_exploited, severity_bucket FROM canonical_facts`, args...).Scan(&kev, &severity); err != nil {
			t.Fatalf("%s canonical_facts query: %v", tc.name, err)
		}
		if !kev || severity != "low" {
			t.Fatalf("%s canonical_facts picked (kev=%v, severity=%q), want (true, low)", tc.name, kev, severity)
		}
	}
}
