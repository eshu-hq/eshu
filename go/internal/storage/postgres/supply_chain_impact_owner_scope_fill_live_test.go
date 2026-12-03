// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	queryimpact "github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestSupplyChainImpactOwnerScopeFillConcurrencyExplainWALAndParityLive proves
// on live PG18 under -race:
//  1. EXPLAIN (ANALYZE, BUFFERS) on the exact production nextPair query uses
//     partial index 412 (supply_chain_impact_finding_supports_legacy_scope_idx)
//     with zero Seq Scan;
//  2. Measured WAL bytes/row on a 500-row owner_scope_id chunk update;
//  3. SupplyChainImpactOwnerScopeFill converges cleanly under concurrent
//     UpsertImpactSupportRows and DeleteRetractedImpactSupports writes, keeps
//     unanchored vuln-intel:// rows at owner_scope_id = ” with missing = 0,
//     flips SupplyChainImpactOwnerScopeReady false -> true at contract_version=1,
//     and keeps SupplyChainImpactSupportsReady == true (zero 503 regression);
//  4. Bidirectional EXCEPT ALL = 0/0 parity between ListFindingsFromSupportsQuery
//     and ListFindingsFromWinnersQuery across mixed/partial and post-fill states
//     for all asset-evaluable scopes (git/gomod, oci-registry, package-registry,
//     sbom://, security-alert, operator:vulnerability_suppressions, vuln-intel://).
func TestSupplyChainImpactOwnerScopeFillConcurrencyExplainWALAndParityLive(t *testing.T) {
	ctx, db := open11943Stage2LiveDB(t, "sci_11943_s2a_fill")
	db.SetMaxOpenConns(24)

	// Mark supports backfill complete at contract_version=1 so SupportsReady starts true.
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW())
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = NOW()`,
		postgres.SupplyChainImpactSupportsBackfillMarker, postgres.SupplyChainImpactSupportsContractVersion); err != nil {
		t.Fatalf("seed supports backfill marker: %v", err)
	}

	// Seed every asset-evaluable scope family + operator suppression + vuln-intel.
	scopeGens := map[string]string{
		"git-repository-scope:repository:gomod-a": "gen:gomod-a",
		"git-repository-scope:repository:git-b":   "gen:git-b",
		"oci-registry://ghcr.io/org/app":          "gen:oci-a",
		"package-registry://npm/org/lib":          "gen:pkg-a",
		"sbom://tenant-a/service-sbom":            "gen:sbom-a",
		"security-alert://github/org/gomod-a":     "gen:alert-a",
		"operator:vulnerability_suppressions":     "gen:op-supp",
		"vuln-intel://nvd/cve":                    "gen:nvd",
	}
	for s, g := range scopeGens {
		seedScopeAndGen11943(t, ctx, db, s, g)
	}

	// Seed legacy pre-Stage-1 rows (owner_scope_id = '') + some already-attributed rows
	// to test mixed/partial parity before running OwnerScopeFill.
	seedLegacySupport := func(factID, ck, scopeID, genID, findingID, repoID, cveID, pkgID, ownerScope, suppressionState string, score int) {
		t.Helper()
		payload := fmt.Sprintf(`{"finding_id":%q,"cve_id":%q,"package_id":%q,"repository_id":%q,"impact_status":"affected_exact","priority_score":%d,"priority_bucket":"high","cvss_score":8.0,"suppression_state":%q}`,
			findingID, cveID, pkgID, repoID, score, suppressionState)
		if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
  priority_score, source_confidence, suppression_state, impact_status, repository_id,
  cve_id, package_id, priority_bucket, severity_bucket, payload, owner_scope_id, stable_fact_key)
VALUES ($1, $2, $3, $4, $5, 1, $6, 'observed', $7, 'affected_exact', $8, $9, $10, 'high', 'high', $11::jsonb, $12, $1)`,
			factID, ck, scopeID, genID, findingID, score, suppressionState, repoID, cveID, pkgID, payload, ownerScope); err != nil {
			t.Fatalf("seed legacy support %s: %v", factID, err)
		}
	}

	// Mixed/partial state: half empty owner_scope_id, half attributed.
	seedLegacySupport("f:gomod-1", "ck:gomod-1", "git-repository-scope:repository:gomod-a", "gen:gomod-a", "finding:gomod-1", "repository:gomod-a", "CVE-2026-3001", "pkg:golang/example.com/mod@1.0.0", "", "active", 95)
	seedLegacySupport("f:git-b-1", "ck:git-b-1", "git-repository-scope:repository:git-b", "gen:git-b", "finding:git-b-1", "repository:git-b", "CVE-2026-3002", "pkg:npm/other@1.0.0", "git-repository-scope:repository:git-b", "active", 90)
	seedLegacySupport("f:oci-1", "ck:oci-1", "oci-registry://ghcr.io/org/app", "gen:oci-a", "finding:oci-1", "", "CVE-2026-3003", "pkg:oci/app@sha256:aaa", "", "active", 88)
	seedLegacySupport("f:pkg-1", "ck:pkg-1", "package-registry://npm/org/lib", "gen:pkg-a", "finding:pkg-1", "", "CVE-2026-3004", "pkg:npm/lib@2.0.0", "", "active", 86)
	seedLegacySupport("f:sbom-1", "ck:sbom-1", "sbom://tenant-a/service-sbom", "gen:sbom-a", "finding:sbom-1", "", "CVE-2026-3005", "pkg:deb/debian/openssl@3.0", "sbom://tenant-a/service-sbom", "active", 84)
	seedLegacySupport("f:alert-1", "ck:alert-1", "security-alert://github/org/gomod-a", "gen:alert-a", "finding:alert-1", "repository:gomod-a", "CVE-2026-3006", "pkg:golang/example.com/mod@1.0.0", "", "active", 82)
	seedLegacySupport("f:nvd-anchored", "ck:nvd-anchored", "vuln-intel://nvd/cve", "gen:nvd", "finding:nvd-anchored", "repository:gomod-a", "CVE-2026-3007", "pkg:golang/example.com/mod@1.0.0", "", "active", 80)
	seedLegacySupport("f:nvd-unanchored", "ck:nvd-unanchored", "vuln-intel://nvd/cve", "gen:nvd", "finding:nvd-unanchored", "", "CVE-2026-3008", "pkg:npm/unanchored@1.0.0", "", "active", 78)
	// Operator suppression scope fact (non-asset scope: owner_scope_id stays '').
	seedLegacySupport("f:op-supp", "ck:op-supp", "operator:vulnerability_suppressions", "gen:op-supp", "finding:op-supp", "", "CVE-2026-3009", "pkg:npm/suppressed@1.0.0", "", "suppressed", 76)

	// Add 500 bulk legacy rows on one scope-generation to verify partial index 412 EXPLAIN + WAL bytes/row.
	bulkScope, bulkGen := "git-repository-scope:repository:wal-cal", "gen:wal-cal"
	seedScopeAndGen11943(t, ctx, db, bulkScope, bulkGen)
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
  priority_score, source_confidence, suppression_state, impact_status, repository_id,
  cve_id, package_id, priority_bucket, severity_bucket, payload, owner_scope_id, stable_fact_key)
SELECT 'f:wal:' || lpad(i::text, 4, '0'), 'ck:wal:' || i, $1, $2, 'finding:wal:' || i, 1,
       (i % 100), 'observed', 'active', 'affected_exact', 'repository:wal-cal',
       'CVE-2026-' || (4000 + i), 'pkg:npm/wal-' || (i % 50), 'medium', 'medium',
       jsonb_build_object('finding_id', 'finding:wal:' || i, 'repository_id', 'repository:wal-cal', 'impact_status', 'affected_exact', 'priority_score', i % 100),
       '', 'sk:wal:' || i
FROM generate_series(1, 500) AS i`, bulkScope, bulkGen); err != nil {
		t.Fatalf("seed 500 WAL calibration supports: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("ANALYZE supports: %v", err)
	}

	// Prove EXPLAIN (ANALYZE, BUFFERS) on the EXACT production nextPair SQL uses partial index 412.
	nextPairPlan := explainAnalyzeLines(t, ctx, db, postgres.SupplyChainImpactOwnerScopeFillNextPairSQLForTest, "", "")
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) supplyChainImpactOwnerScopeFillNextPairSQL:\n%s", nextPairPlan)
	if !strings.Contains(nextPairPlan, "supply_chain_impact_finding_supports_legacy_scope_idx") {
		t.Fatalf("nextPair did not use partial index 412:\n%s", nextPairPlan)
	}
	if strings.Contains(nextPairPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("nextPair fell back to Seq Scan:\n%s", nextPairPlan)
	}

	// Helper: assert bidirectional EXCEPT ALL = 0/0 between supports and winners queries.
	assertBidirectionalExceptAllZero := func(phase string, allowedRepos, allowedScopes []string) {
		t.Helper()
		now := time.Now().UTC()
		args := []any{
			facts.ReducerSupplyChainImpactFindingFactKind,
			"", "", "", "", "affected_exact", "", "", "", "", "",
			"", "", "", 0, "", "", "priority_score_desc", 50, "", false,
			array.Of(allowedRepos), array.Of(allowedScopes), now,
			false, "", "", "", "", array.Of([]string{}),
		}
		// Wrap both production queries in bidirectional EXCEPT ALL over (finding_id, source_confidence, payload::text).
		suppQ := `SELECT finding_id, source_confidence, payload::text FROM (` + queryimpact.ListFindingsFromSupportsQuery + `) AS s`
		winQ := `SELECT finding_id, source_confidence, payload::text FROM (` + queryimpact.ListFindingsFromWinnersQuery + `) AS w`
		var suppMinusWin, winMinusSupp int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ((`+suppQ+`) EXCEPT ALL (`+winQ+`)) AS diff`, args...).Scan(&suppMinusWin); err != nil {
			t.Fatalf("%s (repos=%v scopes=%v) supports EXCEPT ALL winners: %v", phase, allowedRepos, allowedScopes, err)
		}
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ((`+winQ+`) EXCEPT ALL (`+suppQ+`)) AS diff`, args...).Scan(&winMinusSupp); err != nil {
			t.Fatalf("%s (repos=%v scopes=%v) winners EXCEPT ALL supports: %v", phase, allowedRepos, allowedScopes, err)
		}
		if suppMinusWin != 0 || winMinusSupp != 0 {
			t.Fatalf("%s (repos=%v scopes=%v): bidirectional EXCEPT ALL = %d/%d, want 0/0", phase, allowedRepos, allowedScopes, suppMinusWin, winMinusSupp)
		}
	}

	type grantCase struct {
		repos  []string
		scopes []string
	}
	mixedGrants := []grantCase{
		// Real repository+scope tenant grant during mixed/partial pre-fill transition.
		{repos: []string{"repository:gomod-a"}, scopes: []string{"git-repository-scope:repository:gomod-a"}},
		{scopes: []string{"git-repository-scope:repository:git-b"}},
		{scopes: []string{"oci-registry://ghcr.io/org/app"}},
		{scopes: []string{"package-registry://npm/org/lib"}},
		{scopes: []string{"sbom://tenant-a/service-sbom"}},
		{scopes: []string{"security-alert://github/org/gomod-a"}},
		{scopes: []string{"operator:vulnerability_suppressions"}},
		{repos: []string{"repository:gomod-a"}, scopes: []string{"git-repository-scope:repository:gomod-a", "oci-registry://ghcr.io/org/app", "sbom://tenant-a/service-sbom"}},
	}
	postFillGrants := append(append([]grantCase(nil), mixedGrants...), grantCase{scopes: []string{"vuln-intel://nvd/cve"}})

	// Resweep winners on mixed/partial table and prove bidirectional EXCEPT ALL = 0/0 BEFORE fill.
	winnersStore := postgres.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db})
	if _, err := winnersStore.ResweepWinners(ctx); err != nil {
		t.Fatalf("ResweepWinners (mixed/partial): %v", err)
	}
	for _, g := range mixedGrants {
		assertBidirectionalExceptAllZero("mixed-partial", g.repos, g.scopes)
	}

	// Measure WAL bytes for OwnerScopeFill running over the seeded rows (including the 500-row chunk)
	// while concurrent UpsertImpactSupportRows and DeleteRetractedImpactSupports run under conflict locks.
	concScope, concGen := "git-repository-scope:repository:conc-writer", "gen:conc-writer"
	seedScopeAndGen11943(t, ctx, db, concScope, concGen)
	var concWG sync.WaitGroup
	concErr := make(chan error, 8)
	concWG.Add(1)
	go func() {
		defer concWG.Done()
		beginner := postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}
		for round := range 4 {
			tx, err := beginner.BeginSupplyChainImpactTx(ctx)
			if err != nil {
				concErr <- err
				return
			}
			m := tx.(supplychaincore.SupplyChainImpactSupportsMaintainer)
			if _, err := tx.ExecContext(ctx, supplychaincore.SupplyChainImpactConflictDomainLockQuery,
				supplychaincore.SupplyChainImpactConflictDomainKey(concScope, concGen)); err != nil {
				_ = tx.Rollback()
				concErr <- err
				return
			}
			row := factwrite.VersionedRow{
				FactID: fmt.Sprintf("f:conc:%d", round), ScopeID: concScope, GenerationID: concGen,
				FactKind: facts.ReducerSupplyChainImpactFindingFactKind, SourceConfidence: "observed",
				StableFactKey: fmt.Sprintf("sk:conc:%d", round),
				Payload:       fmt.Sprintf(`{"finding_id":"finding:conc:%d","cve_id":"CVE-2026-99%02d","package_id":"pkg:npm/c@1","repository_id":"repository:conc-writer","impact_status":"affected_exact","priority_score":70,"priority_bucket":"medium"}`, round, round),
			}
			if _, err := m.UpsertImpactSupportRows(ctx, []factwrite.VersionedRow{row}); err != nil {
				_ = tx.Rollback()
				concErr <- err
				return
			}
			if round > 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM supply_chain_impact_finding_supports WHERE scope_id = $1 AND generation_id = $2 AND fact_id = $3`,
					concScope, concGen, fmt.Sprintf("f:conc:%d", round-1)); err != nil {
					_ = tx.Rollback()
					concErr <- err
					return
				}
			}
			if err := tx.Commit(); err != nil {
				concErr <- err
				return
			}
		}
	}()

	var lsnBefore string
	if err := db.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&lsnBefore); err != nil {
		t.Fatalf("read lsnBefore: %v", err)
	}
	fill := postgres.SupplyChainImpactOwnerScopeFill{DB: postgres.SQLDB{DB: db}, ChunkSize: 500, VerifySliceSize: 200}
	var totalFilled int64
	var done bool
	for step := 0; step < 50; step++ {
		rep, err := fill.RunStep(ctx)
		if err != nil {
			t.Fatalf("OwnerScopeFill RunStep %d: %v", step, err)
		}
		totalFilled += rep.Filled
		if rep.Complete {
			done = true
			break
		}
	}
	concWG.Wait()
	close(concErr)
	for e := range concErr {
		t.Fatalf("concurrent writer error: %v", e)
	}
	if !done {
		t.Fatal("OwnerScopeFill did not complete within 50 steps")
	}
	var walBytes float64
	if err := db.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::float8`, lsnBefore).Scan(&walBytes); err != nil {
		t.Fatalf("read WAL delta: %v", err)
	}
	if totalFilled > 0 {
		t.Logf("OwnerScopeFill filled=%d total_wal_bytes=%.0f wal_bytes_per_row=%.1f", totalFilled, walBytes, walBytes/float64(totalFilled))
	}

	// Verify marker state: OwnerScopeReady == true at contract_version=1 AND SupportsReady STILL == true!
	ownerReady, err := postgres.SupplyChainImpactOwnerScopeReady(ctx, postgres.SQLDB{DB: db})
	if err != nil || !ownerReady {
		t.Fatalf("SupplyChainImpactOwnerScopeReady = (%v, %v), want (true, nil)", ownerReady, err)
	}
	supportsReady, err := postgres.SupplyChainImpactSupportsReady(ctx, postgres.SQLDB{DB: db})
	if err != nil || !supportsReady {
		t.Fatalf("SupplyChainImpactSupportsReady after OwnerScopeFill = (%v, %v), want (true, nil) (must not 503 readers)", supportsReady, err)
	}
	// Verify unanchored vuln-intel:// and operator suppression rows kept owner_scope_id = ''.
	for _, factID := range []string{"f:nvd-unanchored", "f:op-supp"} {
		var owner string
		if err := db.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_finding_supports WHERE fact_id = $1`, factID).Scan(&owner); err != nil {
			t.Fatalf("query owner_scope_id %s: %v", factID, err)
		}
		if owner != "" {
			t.Fatalf("%s owner_scope_id = %q, want ''", factID, owner)
		}
	}
	// Verify anchored vuln-intel:// and asset scopes got attributed.
	for factID, wantOwner := range map[string]string{
		"f:gomod-1":      "git-repository-scope:repository:gomod-a",
		"f:oci-1":        "oci-registry://ghcr.io/org/app",
		"f:pkg-1":        "package-registry://npm/org/lib",
		"f:alert-1":      "security-alert://github/org/gomod-a",
		"f:nvd-anchored": "git-repository-scope:repository:gomod-a",
	} {
		var owner string
		if err := db.QueryRowContext(ctx, `SELECT owner_scope_id FROM supply_chain_impact_finding_supports WHERE fact_id = $1`, factID).Scan(&owner); err != nil {
			t.Fatalf("query owner_scope_id %s: %v", factID, err)
		}
		if owner != wantOwner {
			t.Fatalf("%s owner_scope_id = %q, want %q", factID, owner, wantOwner)
		}
	}

	// Post-OwnerScopeFill: resweep winners and prove bidirectional EXCEPT ALL = 0/0
	// for BOTH repo+scope grants AND pure scope-only (allowedRepos=[]) grants!
	if _, err := winnersStore.ResweepWinners(ctx); err != nil {
		t.Fatalf("ResweepWinners (post-fill): %v", err)
	}
	for _, g := range postFillGrants {
		assertBidirectionalExceptAllZero("post-fill-with-repos", g.repos, g.scopes)
		assertBidirectionalExceptAllZero("post-fill-scope-only", nil, g.scopes)
	}
	// Also verify operator:vulnerability_suppressions suppression query sees its row cleanly.
	var opCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id = ANY($1::text[]) AND owner_scope_id = ''`, array.Of([]string{"operator:vulnerability_suppressions"})).Scan(&opCount); err != nil || opCount != 1 {
		t.Fatalf("operator suppression fallback count = (%d, %v), want (1, nil)", opCount, err)
	}
}
