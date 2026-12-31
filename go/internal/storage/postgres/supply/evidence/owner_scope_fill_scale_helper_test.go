// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
)

// runSupplyChainImpactOwnerScopeFillScaled30kProof seeds a 30,000-row
// pre-Stage-1 supports corpus across all 21 finding_supports indexes (one hot
// 15,000-row vuln-intel:// pair with 12,000 anchored + 3,000 unanchored rows
// plus 15 asset scopes x 1,000 rows), runs VACUUM ANALYZE + CHECKPOINT, and
// measures actual live PG18.6 fill chunk timings, cold/warm WAL bytes/row,
// 20,000-row-slice verify timings, and EXPLAIN (ANALYZE, BUFFERS) plans.
func runSupplyChainImpactOwnerScopeFillScaled30kProof(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	// Seed synchronously so VACUUM ANALYZE marks pages all-visible even when CI
	// sets synchronous_commit = off.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin scaled seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL synchronous_commit = on`); err != nil {
		t.Fatalf("set local synchronous_commit: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW()) ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = NOW()`,
		supplyimpact.SupplyChainImpactSupportsBackfillMarker, supplyfanout.SupplyChainImpactSupportsContractVersion); err != nil {
		t.Fatalf("seed supports marker: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
WITH scopes AS (
    SELECT 'vuln-intel://nvd/cve'::text AS s, 'gen:scale-nvd'::text AS g
    UNION ALL
    SELECT 'git-repository-scope:repository:scale-' || lpad(i::text, 2, '0'), 'gen:scale-' || lpad(i::text, 2, '0')
    FROM generate_series(0, 14) AS i
), ins_s AS (
    INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
    SELECT s, 'synthetic', 'synthetic', s, 'synthetic', s, NOW(), NOW(), 'active', g, '{}'::jsonb FROM scopes
)
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT g, s, 'snapshot', NOW(), NOW(), 'active', '{}'::jsonb FROM scopes`); err != nil {
		t.Fatalf("seed scaled scopes: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
  priority_score, source_confidence, suppression_state, impact_status, repository_id,
  cve_id, package_id, priority_bucket, severity_bucket, payload, owner_scope_id, stable_fact_key)
SELECT 'f:nvd:' || lpad(i::text, 5, '0'), 'ck:nvd:' || i, 'vuln-intel://nvd/cve', 'gen:scale-nvd', 'finding:nvd:' || i, 1,
       i % 100, 'observed', 'active', 'affected_exact', CASE WHEN i <= 12000 THEN 'repository:scale-' || lpad((i % 20)::text, 2, '0') ELSE '' END,
       'CVE-2026-' || (10000 + (i % 500)), 'pkg:npm/lib-' || (i % 200), 'high', 'high',
       jsonb_build_object('finding_id', 'finding:nvd:' || i, 'repository_id', CASE WHEN i <= 12000 THEN 'repository:scale-' || lpad((i % 20)::text, 2, '0') ELSE '' END, 'impact_status', 'affected_exact'),
       '', 'sk:nvd:' || i
FROM generate_series(1, 15000) AS i
UNION ALL
SELECT 'f:s' || lpad(sc::text, 2, '0') || ':' || lpad(i::text, 4, '0'), 'ck:s' || sc || ':' || i,
       'git-repository-scope:repository:scale-' || lpad(sc::text, 2, '0'), 'gen:scale-' || lpad(sc::text, 2, '0'),
       'finding:s' || sc || ':' || i, 1, i % 100, 'observed', 'active', 'affected_exact',
       'repository:scale-' || lpad(sc::text, 2, '0'), 'CVE-2026-' || (20000 + (i % 300)), 'pkg:golang/mod-' || (i % 100), 'medium', 'medium',
       jsonb_build_object('finding_id', 'finding:s' || sc || ':' || i, 'repository_id', 'repository:scale-' || lpad(sc::text, 2, '0'), 'impact_status', 'affected_exact'),
       '', 'sk:s' || sc || ':' || i
FROM generate_series(0, 14) AS sc, generate_series(1, 1000) AS i`); err != nil {
		t.Fatalf("seed 30k supports: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit scaled seed: %v", err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("VACUUM ANALYZE: %v", err)
	}
	cpOK := false
	if _, err := db.ExecContext(ctx, `CHECKPOINT`); err == nil {
		cpOK = true
	}

	// Scaled EXPLAIN (ANALYZE, BUFFERS) on nextPair, chunk (15k hot vuln-intel pair), and 20k verify slice.
	nextPairPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillNextPairSQLForTest, "", "")
	t.Logf("Scaled 30k EXPLAIN nextPair:\n%s", nextPairPlan)
	if !strings.Contains(nextPairPlan, "supply_chain_impact_finding_supports_legacy_scope_idx") || strings.Contains(nextPairPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("scaled nextPair plan regression:\n%s", nextPairPlan)
	}
	chunkPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillChunkSQLForTest, "vuln-intel://nvd/cve", "gen:scale-nvd", "", 500)
	t.Logf("Scaled 30k EXPLAIN chunk (15k hot vuln-intel pair):\n%s", chunkPlan)
	if (!strings.Contains(chunkPlan, "supply_chain_impact_finding_supports_scope_generation_idx") &&
		!strings.Contains(chunkPlan, "supply_chain_impact_finding_supports_pkey")) ||
		strings.Contains(chunkPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("scaled hot chunk plan regression:\n%s", chunkPlan)
	}
	assetChunkPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillChunkSQLForTest, "git-repository-scope:repository:scale-00", "gen:scale-00", "", 500)
	t.Logf("Scaled 30k EXPLAIN chunk (1k asset scope):\n%s", assetChunkPlan)
	if !strings.Contains(assetChunkPlan, "supply_chain_impact_finding_supports_scope_generation_idx") || strings.Contains(assetChunkPlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("scaled asset chunk plan regression:\n%s", assetChunkPlan)
	}
	// Scaled EXPLAIN verify-slice: at 3.3% selectivity (1,000/30,000, matching
	// production 20k/600k+ slice selectivity) assert scope_generation_idx with
	// zero Seq Scan; also log the full 20,000-row slice EXPLAIN (67% of 30k).
	verifySelectivePlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillVerifySliceSQLForTest, "", "", "", 1000)
	t.Logf("Scaled 30k EXPLAIN verify-slice (1,000 rows, 3.3%% selectivity):\n%s", verifySelectivePlan)
	if !strings.Contains(verifySelectivePlan, "supply_chain_impact_finding_supports_scope_generation_idx") || strings.Contains(verifySelectivePlan, "Seq Scan on supply_chain_impact_finding_supports") {
		t.Fatalf("scaled selective verify plan regression:\n%s", verifySelectivePlan)
	}
	verifyPrePlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillVerifySliceSQLForTest, "", "", "", 20000)
	t.Logf("Scaled 30k EXPLAIN verify-slice (20,000 rows, 66.7%% of 30k):\n%s", verifyPrePlan)

	walLSN := func() string {
		var lsn string
		if err := db.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&lsn); err != nil {
			t.Fatalf("pg_current_wal_lsn: %v", err)
		}
		return lsn
	}
	walDiff := func(since string) float64 {
		var bytes float64
		if err := db.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::float8`, since).Scan(&bytes); err != nil {
			t.Fatalf("pg_wal_lsn_diff: %v", err)
		}
		return bytes
	}

	fill := evidence.SupplyChainImpactOwnerScopeFill{DB: postgres.SQLDB{DB: db}, ChunkSize: 500, VerifySliceSize: 20000}
	var totalFilled, coldRows int64
	var coldWAL, warmWAL float64
	var coldDur, fillWall, maxChunkDur, verifyWall time.Duration
	var fillChunks int
	var verifySliceDurs []time.Duration
	for step := 0; step < 200; step++ {
		lsn0 := walLSN()
		t0 := time.Now()
		rep, err := fill.RunStep(ctx)
		dt := time.Since(t0)
		if err != nil {
			t.Fatalf("scaled RunStep %d: %v", step, err)
		}
		dw := walDiff(lsn0)
		if rep.Filled > 0 {
			fillChunks++
			totalFilled += rep.Filled
			fillWall += dt
			if dt > maxChunkDur {
				maxChunkDur = dt
			}
			if fillChunks == 1 {
				coldRows, coldWAL, coldDur = rep.Filled, dw, dt
			} else {
				warmWAL += dw
			}
		}
		if rep.Verified {
			verifyWall += dt
			verifySliceDurs = append(verifySliceDurs, rep.VerifySliceDuration)
			if rep.Missing != 0 {
				t.Fatalf("scaled verify slice %d found missing=%d", len(verifySliceDurs), rep.Missing)
			}
		}
		if rep.Complete {
			break
		}
	}
	if totalFilled != 27000 || len(verifySliceDurs) != 2 {
		t.Fatalf("scaled summary: filled=%d (want 27000), verify_slices=%d (want 2)", totalFilled, len(verifySliceDurs))
	}
	warmRows := totalFilled - coldRows
	rowsPerSec := float64(totalFilled) / fillWall.Seconds()
	coldBPR := coldWAL / float64(coldRows)
	warmBPR := warmWAL / float64(warmRows)
	// Paced throughput at default 8 GB/hr budget and 16,000 B/row estimate.
	pacedRowsPerHr := 8_000_000_000.0 / 16_000.0
	t.Logf("Scaled 30k PG18.6 benchmark: checkpoint=%v chunks=%d filled=%d fill_wall=%v max_chunk=%v unpaced_rows_per_sec=%.0f unpaced_rows_per_hr=%.0f cold_chunk=%v cold_wal_bpr=%.1f warm_wal_bpr=%.1f total_wal_mb=%.2f paced_cold_wal_gb_per_hr=%.2f paced_warm_wal_gb_per_hr=%.2f verify_slices=%v verify_wall=%v",
		cpOK, fillChunks, totalFilled, fillWall.Round(time.Millisecond), maxChunkDur.Round(time.Millisecond),
		rowsPerSec, rowsPerSec*3600, coldDur.Round(time.Millisecond), coldBPR, warmBPR, (coldWAL+warmWAL)/(1024*1024),
		(pacedRowsPerHr*coldBPR)/1e9, (pacedRowsPerHr*warmBPR)/1e9, verifySliceDurs, verifyWall.Round(time.Millisecond))

	verifyPostPlan := explainAnalyzeLines(t, ctx, db, evidence.SupplyChainImpactOwnerScopeFillVerifySliceSQLForTest, "", "", "", 20000)
	t.Logf("Scaled 30k post-fill EXPLAIN verify-slice (20,000 rows):\n%s", verifyPostPlan)
	var attributed, unanchored int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE owner_scope_id <> ''), count(*) FILTER (WHERE owner_scope_id = '') FROM supply_chain_impact_finding_supports`).Scan(&attributed, &unanchored); err != nil {
		t.Fatalf("count post-fill rows: %v", err)
	}
	if attributed != 27000 || unanchored != 3000 {
		t.Fatalf("post-fill rows: attributed=%d unanchored=%d, want 27000/3000", attributed, unanchored)
	}
	if ok, err := evidence.SupplyChainImpactOwnerScopeReady(ctx, postgres.SQLDB{DB: db}); err != nil || !ok {
		t.Fatalf("scaled OwnerScopeReady = (%v, %v), want (true, nil)", ok, err)
	}
}
