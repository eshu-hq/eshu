// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// errStopSweepBatch ends a scanned-volume sweep call inside its first batch.
var errStopSweepBatch = errors.New("stop inside first sweep batch")

// TestSupplyChainImpactWinnersScannedVolumeEscapeStartsSweepLive is the
// #11442 proof: the oldest identifier holds 240 scanned copies while the
// test budget is 100, so its copy count (240) passes the escape threshold
// (2*100). The tick must admit nothing and delete no dirty row on the keyed
// path, start the bounded full sweep with reason scanned_volume, and the
// sweep must drain the hot identifier (as an oversize batch) and the remaining
// backlog to parity. Before
// the fix the tick admitted the hot identifier whole on the keyed path (and
// past the statement guard it would re-tick identically forever).
func TestSupplyChainImpactWinnersScannedVolumeEscapeStartsSweepLive(t *testing.T) {
	h := newKeyedHarness(t, "#11442 scanned-volume escape starts the bounded sweep")
	seedScannedBudgetBacklog(h, 2)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))
	// Pending marks conserve across the tick's staging collapse (staged
	// rows fold into dirty_version sums), so equality here proves the
	// keyed path deleted nothing.
	pendingMarks := func() int {
		return h.count(`SELECT COALESCE((SELECT sum(dirty_version) FROM supply_chain_impact_winners_dirty_log), 0)::int`)
	}
	dirtyBefore := pendingMarks() + h.stagingDepth()
	if dirtyBefore == 0 {
		t.Fatal("seeded backlog left nothing queued")
	}

	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		return errStopSweepBatch
	})
	store := h.store
	store.ChunkMaxScannedCopies = 100 // escape threshold 200 < 240 copies of the oldest identifier
	store.FullSweepCopies = 50
	if _, err := store.ResweepWinnersKeyed(h.ctx); !errors.Is(err, errStopSweepBatch) {
		restore()
		t.Fatalf("scanned-volume tick = %v, want the planted stop inside the first sweep batch", err)
	}
	restore()
	_, running, reason, _, _ := fullSweepRowState(t, h)
	if !running || reason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("sweep row running %v reason %q, want a running scanned_volume sweep", running, reason)
	}
	if got := pendingMarks() + h.stagingDepth(); got != dirtyBefore {
		t.Fatalf("queued marks after the stopped first batch = %d, want %d (the keyed path admitted and deleted nothing)", got, dirtyBefore)
	}

	second := keyedHarnessStore(h.db)
	second.ChunkMaxScannedCopies = 100
	second.FullSweepCopies = 50
	got, err := second.ResweepWinnersKeyed(h.ctx)
	if err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("continued scanned-volume sweep = %+v, %v; want the finished full", got, err)
	}
	if got.FullSweepReason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("finished sweep reason = %q, want scanned_volume", got.FullSweepReason)
	}
	_, running, _, batches, _ := fullSweepRowState(t, h)
	if running || batches < 2 {
		t.Fatalf("sweep after the final: running %v batches %d, want finished in at least 2 bounded batches", running, batches)
	}
	h.assertParity("#11442 scanned-volume escape")

	// Normal identifiers drain cleanly on the keyed path after the sweep.
	next := keyedHarnessStore(h.db)
	tick, err := next.ResweepWinnersKeyed(h.ctx)
	if err != nil || tick.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		t.Fatalf("next tick = %+v, %v; want the keyed path", tick, err)
	}
}

// TestSupplyChainImpactWinnersScannedVolumeUnderThresholdStaysKeyedLive is
// the negative control: with the budget at 121 the escape threshold is 242,
// above the oldest identifier's 240 copies, so the tick drains keyed in the
// usual budgeted chunks and never starts a sweep.
func TestSupplyChainImpactWinnersScannedVolumeUnderThresholdStaysKeyedLive(t *testing.T) {
	h := newKeyedHarness(t, "#11442 just-under-threshold identifier stays keyed")
	seedScannedBudgetBacklog(h, 1)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))

	h.store.ChunkMaxScannedCopies = 121 // escape threshold 242 > 240 copies
	first := chunkedTick(h)
	if first.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		t.Fatalf("first tick ran on path %q, want keyed", first.Path)
	}
	if first.ChunkTruncatedBy == supplychaincore.WinnersChunkTruncatedByScannedVolume {
		t.Fatalf("first tick escaped under the threshold: %+v", first)
	}
	chunkedDrain(h)
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE s_start IS NOT NULL`); n != 0 {
		t.Fatalf("a sweep started under the threshold (%d rows)", n)
	}
	h.assertParity("#11442 under-threshold keyed drain")
}

// TestSupplyChainImpactWinnersScannedVolumeEscapeShardLive proves the
// K=16 shard tick (#11940) takes the same escape: the hot identifier's
// shard admits nothing, rolls back, and starts the bounded full sweep with
// reason scanned_volume under the exclusive lock; shard 0 then continues
// the sweep to parity.
func TestSupplyChainImpactWinnersScannedVolumeEscapeShardLive(t *testing.T) {
	h := newKeyedHarness(t, "#11442 scanned-volume escape on the K=16 shard tick")
	seedScannedBudgetBacklog(h, 2)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))

	hotShard := int(supplywinners.SupplyChainImpactWinnersShardID("pkg:npm/budget-000", "repo-9805", "", "CVE-2026-BUDGET-000", ""))
	store := h.store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount)
	store.ChunkMaxScannedCopies = 100
	store.FullSweepCopies = 50

	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		return errStopSweepBatch
	})
	var err error
	for range 20 {
		var res supplychaincore.SupplyChainImpactWinnersResweep
		res, err = store.ResweepWinnersKeyedShard(h.ctx, hotShard, supplywinners.SupplyChainImpactWinnersShardCount)
		if errors.Is(err, errStopSweepBatch) || (err == nil && !res.Skipped) {
			break
		}
		if err != nil {
			break
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-h.ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	restore()
	if !errors.Is(err, errStopSweepBatch) {
		t.Fatalf("hot shard %d tick = %v, want the planted stop inside the first sweep batch", hotShard, err)
	}
	_, running, reason, _, _ := fullSweepRowState(t, h)
	if !running || reason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("sweep row running %v reason %q, want a running scanned_volume sweep", running, reason)
	}

	got, err := store.ResweepWinnersKeyedShard(h.ctx, 0, supplywinners.SupplyChainImpactWinnersShardCount)
	if err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("shard-0 continuation = %+v, %v; want the finished full", got, err)
	}
	if got.FullSweepReason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("finished sweep reason = %q, want scanned_volume", got.FullSweepReason)
	}
	h.assertParity("#11442 scanned-volume shard escape")
}

// TestSupplyChainImpactWinnersScannedVolumeHotOversizeTop1Live is the #11442
// real-threshold proof (F1): ONE hot identifier is seeded to 80,240 copies —
// strictly above the real default TOP-1 escape threshold (2 * 40,000 = 80,000)
// — with the known_exploited fill marker (sole TOP-1 gate after #13021
// retired key_presence_fill_v1) and the supports-ready gate complete.
// ResweepWinnersKeyed (with default ChunkMaxScannedCopies=0 and default
// FullSweepCopies=0) must escape with reason scanned_volume, and the bounded
// full sweep's oversize batch must rank that 80,240-copy identifier via the
// TOP-1 covering-index path + winner-only point lookup well inside the 55 s
// step deadline, healing to full parity with the supports oracle (including
// source_count=80240 and an active operator suppression overlay).
func TestSupplyChainImpactWinnersScannedVolumeHotOversizeTop1Live(t *testing.T) {
	h := newKeyedHarness(t, "#11442 80,240-copy hot identifier TOP-1 oversize sweep")
	const (
		hotScope    = "vuln-intel://hot-oversize/s0"
		normalScope = "vuln-intel://hot-oversize/normal"
		hotPkg      = "pkg:npm/hot-oversize-80k"
		hotCVE      = "CVE-2026-HOT-80240"
		hotCopies   = 80240
	)
	h.seedScope(hotScope, hotScope+"/g1")
	h.seedScope(normalScope, normalScope+"/g1")
	h.write(hotScope, hotScope+"/g1", keyedFinding(hotCVE, hotPkg, 50))
	h.write(normalScope, normalScope+"/g1", keyedFinding("CVE-2026-NORMAL-001", "pkg:npm/normal-001", 60))
	h.syncSupports()
	h.seedOperator("hot-80k-op-g1", "", map[string]map[string]any{
		"hot-80k-op-1": {
			"cve_id":            hotCVE,
			"package_id":        hotPkg,
			"repository_id":     "repo-9805",
			"impact_status":     "affected_exact",
			"observed_version":  "1.0.0",
			"suppression_state": "accepted_risk",
		},
	})
	h.syncSupports()

	// Clone the hot identifier to 80,240 source copies in one fast set-based
	// SQL statement (avoiding per-row jsonb_populate_record overhead) while
	// preserving real JSONB payloads and a deterministic highest-priority KEV
	// winner (copy #80239).
	h.exec(`WITH src AS (
    SELECT * FROM supply_chain_impact_finding_supports
    WHERE package_id = $1 AND cve_id = $2 AND scope_id <> 'operator:vulnerability_suppressions'
    LIMIT 1
)
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, canonical_key, scope_id, generation_id, finding_id,
    has_payload_finding_id, priority_score, source_confidence, suppression_state,
    impact_status, ecosystem, severity_bucket, repository_id, cve_id, advisory_id,
    package_id, subject_digest, image_ref, priority_bucket, detection_profile,
    observed_version, match_reason, payload, stable_fact_key, key_presence,
    owner_scope_id, known_exploited
)
SELECT
    src.fact_id || ':clone:' || gs::text,
    src.canonical_key, src.scope_id, src.generation_id,
    CASE WHEN gs = $3 - 1 THEN src.finding_id || ':winner' ELSE src.finding_id END,
    src.has_payload_finding_id,
    CASE WHEN gs = $3 - 1 THEN 999 ELSE src.priority_score END,
    src.source_confidence, src.suppression_state,
    src.impact_status, src.ecosystem, src.severity_bucket, src.repository_id, src.cve_id, src.advisory_id,
    src.package_id, src.subject_digest, src.image_ref, src.priority_bucket, src.detection_profile,
    src.observed_version, src.match_reason,
    CASE WHEN gs = $3 - 1 THEN
        jsonb_set(
            jsonb_set(
                jsonb_set(src.payload, '{finding_id}', to_jsonb(src.finding_id || ':winner')),
                '{priority_score}', '999'::jsonb
            ),
            '{known_exploited}', 'true'::jsonb
        )
    ELSE src.payload END,
    src.stable_fact_key, src.key_presence, src.owner_scope_id,
    (gs = $3 - 1)
FROM src, generate_series(1, $3 - 1) AS gs`, hotPkg, hotCVE, hotCopies)

	if got := h.count(`SELECT count(*) FROM supply_chain_impact_finding_supports WHERE package_id = $1 AND scope_id <> 'operator:vulnerability_suppressions'`, hotPkg); got != hotCopies {
		t.Fatalf("seeded hot source copies = %d, want %d", got, hotCopies)
	}
	h.exec(`VACUUM ANALYZE supply_chain_impact_finding_supports`)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))
	completeKeyPresenceFillMarkerForTop1(t, h)

	// Make the hot identifier strictly the oldest queued dirty mark so the
	// keyed tick's count-first probe evaluates it first under default bounds.
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log
(kind, package_id, repository_id, subject_digest, c0, advisory_id, source, captured_at, dirty_version)
VALUES ('fact', $1, 'repo-9805', '', $2, '', 'fact_upsert', now() - interval '5 minutes', 1)`, hotPkg, hotCVE)

	// Capture EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) of the count-first probe
	// at 80,240 copies (with seq/bitmap scan off so the single-identifier
	// fixture exercises the production covering-index plan instead of
	// seq-scanning a 99.99%-matching table).
	explainCountTx, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		t.Fatalf("begin 80k count explain tx: %v", err)
	}
	for _, setting := range []string{`SET LOCAL enable_seqscan = off`, `SET LOCAL enable_bitmapscan = off`} {
		if _, err := explainCountTx.ExecContext(h.ctx, setting); err != nil {
			_ = explainCountTx.Rollback()
			t.Fatalf("%s: %v", setting, err)
		}
	}
	var countPlan strings.Builder
	rows, err := explainCountTx.QueryContext(h.ctx,
		`EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) `+postgres.CountWinnersFirstIdentCopiesSQLForTest,
		hotPkg, "repo-9805", "", hotCVE, "")
	if err != nil {
		_ = explainCountTx.Rollback()
		t.Fatalf("explain 80k count: %v", err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			_ = explainCountTx.Rollback()
			t.Fatalf("scan 80k count plan: %v", err)
		}
		countPlan.WriteString(line + "\n")
	}
	_ = rows.Close()
	_ = explainCountTx.Rollback()
	t.Logf("80,240-copy count-first EXPLAIN:\n%s", countPlan.String())

	// Capture EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) of the TOP-1 oversize
	// narrow probe over the single hot identifier to verify Index Only Scan
	// and exact buffer counts at 80,240 copies. Vacuum again first: the
	// marker completion above writes supports after the earlier vacuum,
	// which clears all-visible bits and would let the planner cost the
	// index-only path with per-row heap fetches.
	h.exec(`VACUUM ANALYZE supply_chain_impact_finding_supports`)
	explainProbeTx, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		t.Fatalf("begin 80k probe explain tx: %v", err)
	}
	// The fixture table is 99.99%-matching in one repository, so the
	// planner can rightly prefer a seq scan or the repository index;
	// production supports span many repositories, where neither serves
	// a five-tuple probe. Disable seq/bitmap scans (as the count
	// explain above does) and drop the repository index inside this
	// rolled-back transaction so the assertion proves the production
	// covering-index-only plan instead of racing planner statistics.
	for _, setting := range []string{`SET LOCAL enable_seqscan = off`, `SET LOCAL enable_bitmapscan = off`, `DROP INDEX IF EXISTS supply_chain_impact_finding_supports_repository_idx`} {
		if _, err := explainProbeTx.ExecContext(h.ctx, setting); err != nil {
			_ = explainProbeTx.Rollback()
			t.Fatalf("%s: %v", setting, err)
		}
	}
	if _, err := explainProbeTx.ExecContext(h.ctx, `CREATE TEMP TABLE winners_keyed_idents (package_id text, repository_id text, subject_digest text, c0 text, advisory_id text) ON COMMIT DROP`); err != nil {
		_ = explainProbeTx.Rollback()
		t.Fatalf("create probe idents: %v", err)
	}
	if _, err := explainProbeTx.ExecContext(h.ctx, `INSERT INTO winners_keyed_idents VALUES ($1, 'repo-9805', '', $2, '')`, hotPkg, hotCVE); err != nil {
		_ = explainProbeTx.Rollback()
		t.Fatalf("insert probe ident: %v", err)
	}
	if _, err := explainProbeTx.ExecContext(h.ctx, `ANALYZE winners_keyed_idents`); err != nil {
		_ = explainProbeTx.Rollback()
		t.Fatalf("analyze probe idents: %v", err)
	}
	var probePlan strings.Builder
	probeRows, err := explainProbeTx.QueryContext(h.ctx,
		`EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) `+postgres.WinnersTop1NarrowProbeSelectForTest("winners_keyed_idents"))
	if err != nil {
		_ = explainProbeTx.Rollback()
		t.Fatalf("explain 80k TOP-1 probe: %v", err)
	}
	for probeRows.Next() {
		var line string
		if err := probeRows.Scan(&line); err != nil {
			_ = probeRows.Close()
			_ = explainProbeTx.Rollback()
			t.Fatalf("scan 80k probe plan: %v", err)
		}
		probePlan.WriteString(line + "\n")
	}
	_ = probeRows.Close()
	_ = explainProbeTx.Rollback()
	probePlanText := probePlan.String()
	t.Logf("80,240-copy TOP-1 oversize probe EXPLAIN:\n%s", probePlanText)
	for _, want := range []string{
		"Index Only Scan",
		"supply_chain_impact_finding_supports_covering_winner_v2_idx",
		"Heap Fetches: 0",
	} {
		if !strings.Contains(probePlanText, want) {
			t.Fatalf("80,240-copy TOP-1 probe plan lacks %q:\n%s", want, probePlanText)
		}
	}

	// Run with REAL defaults: ChunkMaxScannedCopies=0 (40k TOP-1 -> 80k escape)
	// and FullSweepCopies=0 (adaptive slow-start at 2,500 floor).
	started := time.Now()
	got, err := h.store.ResweepWinnersKeyed(h.ctx)
	elapsed := time.Since(started)
	if err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("80,240-copy default ResweepWinnersKeyed = %+v, %v; want finished full sweep", got, err)
	}
	if got.FullSweepReason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("80,240-copy sweep reason = %q, want scanned_volume", got.FullSweepReason)
	}
	var lastBatches int64
	var lastSeconds float64
	if err := h.db.QueryRowContext(h.ctx,
		`SELECT COALESCE(last_full_batches, 0), COALESCE(last_full_seconds, 0) FROM supply_chain_impact_winners_full_sweep WHERE singleton = 1`).
		Scan(&lastBatches, &lastSeconds); err != nil {
		t.Fatalf("read sweep summary: %v", err)
	}
	t.Logf("80,240-copy scanned_volume sweep finished in %s (last_full_seconds=%.3fs, batches=%d, inserted=%d, updated=%d, deleted=%d)",
		elapsed, lastSeconds, lastBatches, got.Inserted, got.Updated, got.Deleted)
	if elapsed >= 55*time.Second {
		t.Fatalf("80,240-copy sweep took %s, want well inside 55s step deadline", elapsed)
	}
	fullSweepAssertHealed(t, h, "#11442 80240-copy hot oversize TOP-1 sweep")

	var priorityScore, sourceCount int
	var suppressionState string
	if err := h.db.QueryRowContext(h.ctx,
		`SELECT priority_score, source_count, suppression_state FROM supply_chain_impact_canonical_winners WHERE package_id = $1`,
		hotPkg).Scan(&priorityScore, &sourceCount, &suppressionState); err != nil {
		t.Fatalf("read hot winner row: %v", err)
	}
	if priorityScore != 999 || sourceCount != hotCopies || suppressionState != "accepted_risk" {
		t.Fatalf("hot winner = (priority=%d, source_count=%d, suppression=%q), want (999, %d, accepted_risk)",
			priorityScore, sourceCount, suppressionState, hotCopies)
	}
}

// TestSupplyChainImpactWinnersScannedVolumeCountPlanLive pins the escape's
// count-first probe shape using the shipped parameterized SQL constant
// (CountWinnersFirstIdentCopiesSQLForTest) in both auto and force_generic_plan
// modes: the five-tuple count over the seeded supports is an Index Only Scan
// on covering_winner_v2_idx with Heap Fetches: 0.
func TestSupplyChainImpactWinnersScannedVolumeCountPlanLive(t *testing.T) {
	h := newKeyedHarness(t, "#11442 scanned-volume count plan")
	// Several identifiers share the repository, so the five-tuple count is
	// selective only through the covering winner index prefix.
	seedScannedBudgetBacklog(h, 4)
	h.exec(`VACUUM ANALYZE supply_chain_impact_finding_supports`)

	args := []any{"pkg:npm/budget-000", "repo-9805", "", "CVE-2026-BUDGET-000", ""}
	for _, mode := range []string{"auto", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			// The seeded table is tiny, so the planner rightly prefers a seq
			// scan; disabling seq/bitmap scans proves the parameterized count
			// rides covering_winner_v2_idx index-only at production scale in
			// both auto and generic-plan cache modes.
			tx, err := h.db.BeginTx(h.ctx, nil)
			if err != nil {
				t.Fatalf("begin explain tx: %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			for _, setting := range []string{
				`SET LOCAL enable_seqscan = off`,
				`SET LOCAL enable_bitmapscan = off`,
				`SET LOCAL plan_cache_mode = ` + mode,
			} {
				if _, err := tx.ExecContext(h.ctx, setting); err != nil {
					t.Fatalf("%s: %v", setting, err)
				}
			}
			var plan strings.Builder
			rows, err := tx.QueryContext(h.ctx,
				`EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) `+postgres.CountWinnersFirstIdentCopiesSQLForTest,
				args...)
			if err != nil {
				t.Fatalf("explain count (%s): %v", mode, err)
			}
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					_ = rows.Close()
					t.Fatalf("scan plan (%s): %v", mode, err)
				}
				plan.WriteString(line + "\n")
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				t.Fatalf("iterate plan (%s): %v", mode, err)
			}
			if err := rows.Close(); err != nil {
				t.Fatalf("close plan (%s): %v", mode, err)
			}
			planText := plan.String()
			t.Logf("count plan (%s):\n%s", mode, planText)
			for _, want := range []string{
				"Index Only Scan",
				"supply_chain_impact_finding_supports_covering_winner_v2_idx",
				"Heap Fetches: 0",
			} {
				if !strings.Contains(planText, want) {
					t.Fatalf("count plan (%s) lacks %q:\n%s", mode, want, planText)
				}
			}
		})
	}
	var n int
	if err := h.db.QueryRowContext(h.ctx, postgres.CountWinnersFirstIdentCopiesSQLForTest, args...).Scan(&n); err != nil {
		t.Fatalf("count shipped SQL: %v", err)
	}
	if n != scannedBudgetScannedPerIdent {
		t.Fatalf("count = %d, want the identifier's %d scanned copies", n, scannedBudgetScannedPerIdent)
	}
}
