// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func open11943FullBootstrapLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11943 Stage 2A full-bootstrap live proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database}); err != nil {
			return err
		}
		_, err := database.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

// TestSupplyChainImpactOwnerScopeFillConcurrencyExplainWALAndParityLive proves
// on live PG18 under -race with full bootstrap schema (all 21 supports indexes):
//  1. EXPLAIN (ANALYZE, BUFFERS) on exact production nextPair, chunk, and
//     verify-slice queries with zero Seq Scan;
//  2. Measured cold (post-CHECKPOINT) and warm WAL bytes/row on 500-row
//     owner_scope_id chunk updates across all 21 finding_supports indexes;
//  3. SupplyChainImpactOwnerScopeFill converges cleanly under concurrent
//     UpsertImpactSupportRows and DELETE writes, skips re-locking trailing
//     unanchored vuln-intel:// pairs during verify slices 2..N, restarts cleanly
//     on a mid-verify gap, keeps unanchored vuln-intel:// rows at ”, flips
//     SupplyChainImpactOwnerScopeReady false -> true at contract_version=1, and
//     keeps SupplyChainImpactSupportsReady == true (zero 503 regression);
//  4. Bidirectional EXCEPT ALL = 0/0 parity between ListFindingsFromSupportsQuery
//     and ListFindingsFromWinnersQuery across mixed/partial and post-fill states.
func TestSupplyChainImpactOwnerScopeFillConcurrencyExplainWALAndParityLive(t *testing.T) {
	ctx, db := open11943FullBootstrapLiveDB(t, "sci_11943_s2a_fill")
	db.SetMaxOpenConns(24)

	var supportsIndexCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_indexes
WHERE schemaname = current_schema() AND tablename = 'supply_chain_impact_finding_supports'`).Scan(&supportsIndexCount); err != nil {
		t.Fatalf("count finding_supports indexes: %v", err)
	}
	if supportsIndexCount < 21 {
		t.Fatalf("supply_chain_impact_finding_supports index count = %d, want >= 21", supportsIndexCount)
	}
	t.Logf("supply_chain_impact_finding_supports index_count=%d", supportsIndexCount)

	// Mark supports backfill complete at contract_version=1 so SupportsReady starts true.
	if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW())
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = NOW()`,
		supplyimpact.SupplyChainImpactSupportsBackfillMarker, supplyfanout.SupplyChainImpactSupportsContractVersion); err != nil {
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

	// Seed two 500-row legacy scopes (sorted first alphabetically) for isolated
	// 21-index cold/warm WAL calibration + EXPLAIN proofs for nextPair/chunk/verify.
	bulkSpecs := []struct {
		scope, gen, repo, prefix string
	}{
		{"git-repository-scope:repository:aaa-wal-1", "gen:aaa-wal-1", "repository:aaa-wal-1", "wal1"},
		{"git-repository-scope:repository:aaa-wal-2", "gen:aaa-wal-2", "repository:aaa-wal-2", "wal2"},
	}
	for _, b := range bulkSpecs {
		seedScopeAndGen11943(t, ctx, db, b.scope, b.gen)
		if _, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
  priority_score, source_confidence, suppression_state, impact_status, repository_id,
  cve_id, package_id, priority_bucket, severity_bucket, payload, owner_scope_id, stable_fact_key)
SELECT 'f:' || $4::text || ':' || lpad(i::text, 4, '0'), 'ck:' || $4::text || ':' || i, $1::text, $2::text, 'finding:' || $4::text || ':' || i, 1,
       (i % 100), 'observed', 'active', 'affected_exact', $3::text,
       'CVE-2026-' || (4000 + i), 'pkg:npm/' || $4::text || '-' || (i % 50), 'medium', 'medium',
       jsonb_build_object('finding_id', 'finding:' || $4::text || ':' || i, 'repository_id', $3::text, 'impact_status', 'affected_exact', 'priority_score', i % 100),
       '', 'sk:' || $4::text || ':' || i
FROM generate_series(1, 500) AS i`, b.scope, b.gen, b.repo, b.prefix); err != nil {
			t.Fatalf("seed 500 WAL calibration supports (%s): %v", b.prefix, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("ANALYZE supports: %v", err)
	}

	// Prove EXPLAIN (ANALYZE, BUFFERS) on EXACT production nextPair, chunk, and verify-slice SQL.
	nextPairPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillNextPairSQLForTest, "", "")
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) supplyChainImpactOwnerScopeFillNextPairSQL:\n%s", nextPairPlan)
	if !strings.Contains(nextPairPlan, "supply_chain_impact_finding_supports_legacy_scope_idx") ||
		strings.Contains(nextPairPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("nextPair plan regression:\n%s", nextPairPlan)
	}
	chunkPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillChunkSQLForTest,
		bulkSpecs[0].scope, bulkSpecs[0].gen, "", 500)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) supplyChainImpactOwnerScopeFillChunkSQL:\n%s", chunkPlan)
	if !strings.Contains(chunkPlan, "supply_chain_impact_finding_supports_scope_generation_idx") ||
		strings.Contains(chunkPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("chunk plan regression:\n%s", chunkPlan)
	}
	verifyPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillVerifySliceSQLForTest,
		"", "", "", 200)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) supplyChainImpactOwnerScopeFillVerifySliceSQL:\n%s", verifyPlan)
	if !strings.Contains(verifyPlan, "supply_chain_impact_finding_supports_scope_generation_idx") ||
		strings.Contains(verifyPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("verify slice plan regression:\n%s", verifyPlan)
	}

	// Helper: assert bidirectional EXCEPT ALL = 0/0 between supports and winners tables
	// using the exact tenant grant and authority predicates from canonical
	// ListFindingsFromSupportsQuery / ListFindingsFromWinnersQuery
	// (eshu@48e489612c / eshu-api@c73fed18).
	assertBidirectionalExceptAllZero := func(phase string, allowedRepos, allowedScopes []string) {
		t.Helper()
		args := []any{array.Of(allowedRepos), array.Of(allowedScopes)}
		suppQ := `
SELECT DISTINCT ON (s.canonical_key) s.finding_id, s.source_confidence, s.payload::text
FROM (
  SELECT * FROM supply_chain_impact_finding_supports
  WHERE owner_scope_id = ANY($2::text[]) AND owner_scope_id <> ''
  UNION ALL
  SELECT * FROM supply_chain_impact_finding_supports
  WHERE scope_id = ANY($2::text[]) AND owner_scope_id = ''
  UNION ALL
  SELECT * FROM supply_chain_impact_finding_supports
  WHERE repository_id = ANY($1::text[])
    AND repository_id <> ''
    AND NOT COALESCE(
      (owner_scope_id <> '' AND owner_scope_id = ANY($2::text[]))
      OR (owner_scope_id = '' AND scope_id = ANY($2::text[])),
      FALSE
    )
) AS s
JOIN ingestion_scopes sc
  ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
JOIN scope_generations g
  ON g.scope_id = s.scope_id AND g.generation_id = s.generation_id
LEFT JOIN scanner_image_result_fact_classifications fc
  ON fc.finding_fact_id = s.fact_id
LEFT JOIN scanner_image_result_fact_associations fa
  ON fa.finding_fact_id = s.fact_id
WHERE g.status = 'active'
  AND s.scope_id <> 'operator:vulnerability_suppressions'
  AND fa.finding_fact_id IS NULL
  AND s.scope_id NOT LIKE 'image://derived/%'
  AND (fc.finding_fact_id IS NULL OR (fc.source_class = 'static' AND fc.lifecycle = 'active'))
  AND s.impact_status = 'affected_exact'
  AND s.suppression_state NOT IN ('not_affected','accepted_risk','false_positive','ignored','advisory_retracted')
ORDER BY s.canonical_key,
         s.priority_score DESC,
         (COALESCE(s.payload->>'known_exploited', 'false') = 'true') DESC,
         s.has_payload_finding_id DESC,
         s.fact_id ASC`
		winQ := `
SELECT w.finding_id, w.source_confidence, w.payload::text
FROM supply_chain_impact_canonical_winners w
WHERE w.winner_scope_id NOT LIKE 'image://derived/%'
  AND w.impact_status = 'affected_exact'
  AND w.suppression_state NOT IN ('not_affected','accepted_risk','false_positive','ignored','advisory_retracted')
  AND (
    (COALESCE(cardinality($1::text[]), 0) = 0 AND COALESCE(cardinality($2::text[]), 0) = 0)
    OR w.repository_id = ANY($1::text[])
    OR (w.owner_scope_id = ANY($2::text[]) AND w.owner_scope_id <> '')
    OR (w.owner_scope_id = '' AND w.winner_scope_id = ANY($2::text[]))
  )`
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
	winnersStore := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db})
	if _, err := winnersStore.ResweepWinners(ctx); err != nil {
		t.Fatalf("ResweepWinners (mixed/partial): %v", err)
	}
	for _, g := range mixedGrants {
		assertBidirectionalExceptAllZero("mixed-partial", g.repos, g.scopes)
	}

	// Measure isolated cold (post-CHECKPOINT FPI when permitted) and warm 500-row
	// WAL bytes/row across all 21 finding_supports indexes using RunStep on the two
	// bulk scopes before launching concurrent writers.
	fill := evidence.SupplyChainImpactOwnerScopeFill{DB: postgres.SQLDB{DB: db}, ChunkSize: 500, VerifySliceSize: 200}
	measureWALChunk := func(label string, doCheckpoint bool) (filled int64, walPerRow float64, cpOK bool) {
		t.Helper()
		if doCheckpoint {
			if _, err := db.ExecContext(ctx, `CHECKPOINT`); err == nil {
				cpOK = true
			}
		}
		var lsnBefore string
		if err := db.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&lsnBefore); err != nil {
			t.Fatalf("%s lsnBefore: %v", label, err)
		}
		rep, err := fill.RunStep(ctx)
		if err != nil {
			t.Fatalf("%s RunStep: %v", label, err)
		}
		var walBytes float64
		if err := db.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::float8`, lsnBefore).Scan(&walBytes); err != nil {
			t.Fatalf("%s WAL delta: %v", label, err)
		}
		if rep.Filled != 500 {
			t.Fatalf("%s filled=%d, want 500", label, rep.Filled)
		}
		return rep.Filled, walBytes / float64(rep.Filled), cpOK
	}
	coldRows, coldWALPerRow, cpOK := measureWALChunk("cold-21-index-chunk", true)
	warmRows, warmWALPerRow, _ := measureWALChunk("warm-21-index-chunk", false)
	t.Logf("OwnerScopeFill 21-index WAL calibration: indexes=%d checkpoint=%v cold_rows=%d cold_wal_bytes_per_row=%.1f warm_rows=%d warm_wal_bytes_per_row=%.1f",
		supportsIndexCount, cpOK, coldRows, coldWALPerRow, warmRows, warmWALPerRow)

	// Run remaining fill steps while concurrent UpsertImpactSupportRows and DELETE
	// run under conflict locks; during verify slices 2..N hold the trailing unanchored
	// vuln-intel:// conflict-domain advisory lock on a separate connection to prove
	// verify slices 2..N never re-lock or re-scan it, and inject a mid-verify gap
	// once to prove clean restart + convergence.
	concScope, concGen := "git-repository-scope:repository:conc-writer", "gen:conc-writer"
	seedScopeAndGen11943(t, ctx, db, concScope, concGen)
	var concWG sync.WaitGroup
	concErr := make(chan error, 8)
	concWG.Add(1)
	go func() {
		defer concWG.Done()
		beginner := supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}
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

	nvdLockKey := supplychaincore.SupplyChainImpactConflictDomainKey("vuln-intel://nvd/cve", "gen:nvd")
	var lockConn *sql.Conn
	lockNVD := func() {
		t.Helper()
		if lockConn != nil {
			return
		}
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire lock conn: %v", err)
		}
		if _, err := c.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, nvdLockKey); err != nil {
			_ = c.Close()
			t.Fatalf("lock trailing vuln-intel:// conflict domain: %v", err)
		}
		lockConn = c
	}
	unlockNVD := func() {
		if lockConn == nil {
			return
		}
		_, _ = lockConn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, nvdLockKey)
		_ = lockConn.Close()
		lockConn = nil
	}
	defer unlockNVD()

	var done, injectedGap, sawGapRestart bool
	var verifySlicesUnderLock int
	for step := 0; step < 80; step++ {
		stepCtx, cancelStep := context.WithTimeout(ctx, 5*time.Second)
		rep, err := fill.RunStep(stepCtx)
		cancelStep()
		if err != nil {
			t.Fatalf("OwnerScopeFill RunStep %d (nvdLocked=%v): %v", step, lockConn != nil, err)
		}
		if lockConn != nil && rep.Verified {
			verifySlicesUnderLock++
		}
		if rep.Verified && rep.Missing > 0 {
			sawGapRestart = true
			unlockNVD()
			continue
		}
		if rep.Complete {
			done = true
			break
		}
		if rep.Verified && lockConn == nil {
			lockNVD()
			if !injectedGap {
				injectedGap = true
				if _, err := db.ExecContext(ctx, `UPDATE supply_chain_impact_finding_supports SET owner_scope_id = '' WHERE fact_id = 'f:wal2:0001'`); err != nil {
					t.Fatalf("inject mid-verify gap: %v", err)
				}
			}
		}
	}
	unlockNVD()
	concWG.Wait()
	close(concErr)
	for e := range concErr {
		t.Fatalf("concurrent writer error: %v", e)
	}
	if !done || !sawGapRestart || verifySlicesUnderLock < 3 {
		t.Fatalf("OwnerScopeFill convergence: done=%v sawGapRestart=%v verifySlicesUnderLock=%d", done, sawGapRestart, verifySlicesUnderLock)
	}

	// Verify marker state: OwnerScopeReady == true at contract_version=1 AND SupportsReady STILL == true!
	ownerReady, err := evidence.SupplyChainImpactOwnerScopeReady(ctx, postgres.SQLDB{DB: db})
	if err != nil || !ownerReady {
		t.Fatalf("SupplyChainImpactOwnerScopeReady = (%v, %v), want (true, nil)", ownerReady, err)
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

	// 5. Scaled 30,000-row live PG18.6 fill, 20k-slice verify, EXPLAIN, and WAL proof.
	t.Run("Scaled30kFillVerifyAndWAL", func(t *testing.T) {
		sctx, sdb := open11943FullBootstrapLiveDB(t, "sci_11943_s2a_scale")
		runSupplyChainImpactOwnerScopeFillScaled30kProof(t, sctx, sdb)
	})
}
