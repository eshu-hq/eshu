// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	queryimpact "github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func addPendingGenErr(ctx context.Context, rawDB *sql.DB, scope, gen string) error {
	_, err := rawDB.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3::timestamptz, $3::timestamptz, 'pending', NULL, '{}'::jsonb)`,
		gen, scope, keyedNow)
	return err
}

func activateScopeErr(ctx context.Context, rawDB *sql.DB, scope, from, to string, clock time.Time) error {
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, from}},
		{`UPDATE scope_generations SET status = 'active', activated_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, to}},
		{postgres.ActivationPointerMoveSQLForTest, []any{clock, scope, to}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// TestSupplyChainImpactWinnersResweepShardedRollbackToSingleShardLive proves F1:
// rolling back from K=16 (both full 16-shard and partial shards 0..3) to K=1
// via ResweepWinnersKeyed prunes shard_id > 0, restores shard_count = 1, never
// fails with "statement returned no row", and never leaps over a lagging shard.
func TestSupplyChainImpactWinnersResweepShardedRollbackToSingleShardLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 F1 K=16 -> K=1 keyed rollback")
	const scope = "vuln-intel://11940-f1/a"
	h.seedScope(scope, scope+"/g1")
	h.write(scope, scope+"/g1", keyedFinding("CVE-2026-1001", "pkg:npm/f1-a", 10))
	drainAllShards(t, h, h.store)

	base := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Microsecond)
	seedShards := func(n int, lagShard int, lagAt time.Time) {
		h.exec(`DELETE FROM supply_chain_impact_winners_materialization`)
		for s := 0; s < n; s++ {
			ts := base.Add(10 * time.Second)
			if s == lagShard {
				ts = lagAt
			}
			h.exec(`INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at, contract_version, contract_hash)
VALUES (1, $1, 16, $2, $3, 'pin')`, s, ts, postgres.SupplyChainImpactWinnersContractVersion)
		}
	}
	assertSingleShardK1 := func(label string) time.Time {
		t.Helper()
		if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE singleton = 1`); n != 1 {
			t.Fatalf("%s: materialization rows = %d, want 1", label, n)
		}
		if sc := h.count(`SELECT shard_count FROM supply_chain_impact_winners_materialization WHERE singleton = 1 AND shard_id = 0`); sc != 1 {
			t.Fatalf("%s: shard_count = %d, want 1", label, sc)
		}
		var qwm time.Time
		if err := h.db.QueryRowContext(h.ctx, queryimpact.SelectWinnersWatermarkQuery).Scan(&qwm); err != nil {
			t.Fatalf("%s: SelectWinnersWatermarkQuery: %v", label, err)
		}
		return qwm.UTC()
	}

	// (i-a) Full 16-shard state -> K=1 keyed apply prunes shards 1..15 and advances global watermark.
	seedShards(16, 7, base.Add(2*time.Second))
	h.write(scope, scope+"/g1",
		keyedFinding("CVE-2026-1001", "pkg:npm/f1-a", 10),
		keyedFinding("CVE-2026-1002", "pkg:npm/f1-b", 12),
	)
	res, err := h.store.WithShardCount(1).ResweepWinnersKeyed(h.ctx)
	if err != nil || res.Skipped || res.Watermark.IsZero() {
		t.Fatalf("full K=16 -> K=1 keyed apply = %+v, %v", res, err)
	}
	wm := assertSingleShardK1("full K=16 -> K=1 keyed apply")
	if !wm.After(base.Add(10 * time.Second)) {
		t.Fatalf("keyed apply watermark %v did not advance past %v", wm, base.Add(10*time.Second))
	}

	// (i-b) Full 16-shard state -> K=1 idle stamp prunes shards 1..15 and advances global watermark.
	seedShards(16, 7, base.Add(2*time.Second))
	res, err = h.store.WithShardCount(1).ResweepWinnersKeyed(h.ctx)
	if err != nil || res.Skipped || res.Watermark.IsZero() {
		t.Fatalf("full K=16 -> K=1 idle stamp = %+v, %v", res, err)
	}
	assertSingleShardK1("full K=16 -> K=1 idle stamp")

	// (i-c) Lagging shard 7 at base+2s with unapplied dirty row at base+3s (shard 0 at base+10s):
	// bounded K=1 rollback MUST NOT leap global watermark to base+10s over the unapplied row.
	seedShards(16, 7, base.Add(2*time.Second))
	unappliedAt := base.Add(3 * time.Second)
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (shard_id, kind, source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at, dirty_version)
VALUES (7, 'fact', 'fact_upsert', 'pkg:npm/lag', 'repo-9805', '', 'CVE-2026-9001', 'CVE-2026-9001', $1, 1)`, unappliedAt)
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (shard_id, kind, source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at, dirty_version)
VALUES (7, 'fact', 'fact_upsert', 'pkg:npm/lag2', 'repo-9805', '', 'CVE-2026-9002', 'CVE-2026-9002', $1, 1)`, unappliedAt.Add(time.Second))
	boundedStore := h.store.WithShardCount(1)
	boundedStore.ChunkMaxDirtyRows = 1
	res, err = boundedStore.ResweepWinnersKeyed(h.ctx)
	if err != nil || res.Skipped {
		t.Fatalf("bounded K=16 -> K=1 rollback = %+v, %v", res, err)
	}
	wm = assertSingleShardK1("bounded K=16 -> K=1 rollback")
	if wm.After(unappliedAt.Add(time.Second)) || wm.Before(base.Add(2*time.Second)) {
		t.Fatalf("bounded rollback watermark %v outside [%v, %v]", wm, base.Add(2*time.Second), unappliedAt.Add(time.Second))
	}
	// Drain leftover synthetic row.
	if _, err := h.store.WithShardCount(1).ResweepWinnersKeyed(h.ctx); err != nil {
		t.Fatalf("drain leftover synthetic row: %v", err)
	}

	// (ii) Partial K=16 state (only shards 0..3 present, missing 4..15): K=1 keyed
	// idle AND keyed apply ticks MUST succeed without "statement returned no row".
	seedShards(4, -1, time.Time{})
	res, err = h.store.WithShardCount(1).ResweepWinnersKeyed(h.ctx)
	if err != nil || res.Skipped || res.Watermark.IsZero() {
		t.Fatalf("partial K=16 (0..3) -> K=1 idle tick = %+v, %v", res, err)
	}
	assertSingleShardK1("partial K=16 -> K=1 idle")

	seedShards(4, -1, time.Time{})
	h.write(scope, scope+"/g1",
		keyedFinding("CVE-2026-1001", "pkg:npm/f1-a", 15),
		keyedFinding("CVE-2026-1002", "pkg:npm/f1-b", 12),
	)
	res, err = h.store.WithShardCount(1).ResweepWinnersKeyed(h.ctx)
	if err != nil || res.Skipped || res.Watermark.IsZero() {
		t.Fatalf("partial K=16 (0..3) -> K=1 keyed apply tick = %+v, %v", res, err)
	}
	assertSingleShardK1("partial K=16 -> K=1 keyed apply")
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "F1 K=16 -> K=1 rollback")
}

// TestSupplyChainImpactWinnersResweepShardedMidFullSweepScopeAndCutoverLive proves F2:
// (i) a scope activation arriving mid-full-sweep under K=16 fans out across all 16
// shards with zero dropped findings, and (ii) K=1 -> K=16 cutover atomically clones
// watermarks (zero 503 blip, FullNeeded stays false), fans out pending dirty_log scope
// marks at shard 0, and re-hashes pre-migration shard_id=0 fact rows.
func TestSupplyChainImpactWinnersResweepShardedMidFullSweepScopeAndCutoverLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 F2 mid-sweep scope + K=1->K=16 cutover")
	const (
		scopeA = "vuln-intel://11940-f2/a"
		scopeB = "vuln-intel://11940-f2/b"
		scopeC = "vuln-intel://11940-f2/c"
	)
	h.seedScope(scopeA, scopeA+"/g1")
	h.seedScope(scopeB, scopeB+"/g1")
	h.seedScope(scopeC, scopeC+"/g1")

	var baseA []supplychaincore.SupplyChainImpactFinding
	for i := 0; i < 20; i++ {
		baseA = append(baseA, keyedFinding(fmt.Sprintf("CVE-2026-20%02d", i), fmt.Sprintf("pkg:npm/f2-a-%d", i), 5+i))
	}
	h.write(scopeA, scopeA+"/g1", baseA...)
	// Seed supports backfill marker in the past so the supports gate is ready.
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, $2, $3, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at, updated_at = EXCLUDED.updated_at`,
		postgres.SupplyChainImpactSupportsBackfillMarker, postgres.SupplyChainImpactSupportsContractVersion, keyedNow)

	// (i) Start a K=16 bounded full sweep, pause after batch 1, activate scopeB/g2
	// with 32 findings across shards, then finish the sweep and verify all 16 shards
	// received the scope mark in dirty_log.
	errPause := errors.New("pause after batch 1")
	batches := 0
	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		batches++
		if batches > 1 {
			return errPause
		}
		return nil
	})
	sweepStore := h.store.WithShardCount(postgres.SupplyChainImpactWinnersShardCount)
	sweepStore.FullSweepCopies = 1
	if _, err := sweepStore.ResweepWinnersUnlessCurrent(h.ctx); !errors.Is(err, errPause) {
		restore()
		t.Fatalf("paused K=16 full sweep = %v, want errPause", err)
	}
	restore()

	// Mid-sweep scope activation for scopeB/g2 with 32 findings spanning all 16 shards.
	h.addGeneration(scopeB, scopeB+"/g2", "pending")
	var midFindings []supplychaincore.SupplyChainImpactFinding
	for i := 0; i < 32; i++ {
		midFindings = append(midFindings, keyedFinding(fmt.Sprintf("CVE-2026-21%02d", i), fmt.Sprintf("pkg:npm/f2-b-%d", i), 15))
	}
	h.write(scopeB, scopeB+"/g2", midFindings...)
	// Clear fact marks for scopeB/g2 so ONLY the scope activation mark drives convergence.
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact'`)
	h.activate(scopeB, scopeB+"/g1", scopeB+"/g2")

	// Finish the K=16 bounded full sweep; finish collapses mid-sweep staged scope marks across 0..15.
	got, err := sweepStore.ResweepWinnersUnlessCurrent(h.ctx)
	if err != nil || got.Skipped {
		t.Fatalf("resume K=16 full sweep = %+v, %v", got, err)
	}
	fannedCount := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log WHERE kind = 'scope' AND scope_id = $1 AND generation_id = $2`,
		scopeB, scopeB+"/g2")
	if fannedCount != postgres.SupplyChainImpactWinnersShardCount {
		t.Fatalf("mid-sweep scope mark rows in dirty_log = %d, want %d (all 16 shards)", fannedCount, postgres.SupplyChainImpactWinnersShardCount)
	}
	drainAllShards(t, h, sweepStore)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "F2(i) mid-full-sweep scope activation under K=16")

	// (ii) K=1 -> K=16 cutover with pending dirty_log scope row at shard_id=0 and
	// pre-migration defaulted shard_id=0 fact rows in both dirty_staging and dirty_log.
	if res, err := h.store.WithShardCount(1).ResweepWinners(h.ctx); err != nil || res.Skipped {
		t.Fatalf("seed K=1 state before cutover = %+v, %v", res, err)
	}
	// Stage scopeC/g2 findings, activate scopeC/g2, then collapse in K=1 mode so the
	// scope mark sits in dirty_log at shard_id=0 only.
	h.addGeneration(scopeC, scopeC+"/g2", "pending")
	var cutoverScopeFindings []supplychaincore.SupplyChainImpactFinding
	for i := 0; i < 24; i++ {
		cutoverScopeFindings = append(cutoverScopeFindings, keyedFinding(fmt.Sprintf("CVE-2026-22%02d", i), fmt.Sprintf("pkg:npm/f2-c-%d", i), 20))
	}
	h.write(scopeC, scopeC+"/g2", cutoverScopeFindings...)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact'`)
	h.activate(scopeC, scopeC+"/g1", scopeC+"/g2")
	// Move scope mark into dirty_log at shard_id=0 only (simulating pre-cutover K=1 collapse).
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (shard_id, kind, source, scope_id, generation_id, captured_at, dirty_version)
SELECT 0, 'scope', source, scope_id, generation_id, min(captured_at), count(*)
FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'scope' GROUP BY source, scope_id, generation_id`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'scope'`)

	// Write two fact findings whose true shards are != 0, then force shard_id=0 to
	// simulate pre-migration defaulted rows in both dirty_staging and dirty_log.
	h.write(scopeA, scopeA+"/g1", append(baseA,
		keyedFinding("CVE-2026-2301", "pkg:npm/f2-premig-stage", 30),
		keyedFinding("CVE-2026-2302", "pkg:npm/f2-premig-log", 31),
	)...)
	h.exec(`UPDATE supply_chain_impact_winners_dirty_staging SET shard_id = 0 WHERE kind = 'fact'`)
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (shard_id, kind, source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at, dirty_version)
SELECT 0, 'fact', source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at, 1
FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND advisory_id = 'CVE-2026-2302'
ON CONFLICT (package_id, repository_id, subject_digest, c0, advisory_id) WHERE kind = 'fact' DO NOTHING`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND advisory_id = 'CVE-2026-2302'`)

	// Continuously probe SelectWinnersWatermarkQuery and WinnersSupportsGate during K=1 -> K=16 cutover.
	obsCtx, stopObs := context.WithCancel(h.ctx)
	var blipErr atomic.Value
	var obsWG sync.WaitGroup
	obsWG.Add(1)
	go func() {
		defer obsWG.Done()
		for {
			var wm time.Time
			if err := h.db.QueryRowContext(obsCtx, queryimpact.SelectWinnersWatermarkQuery).Scan(&wm); err != nil {
				if !errors.Is(err, context.Canceled) {
					blipErr.Store(fmt.Errorf("SelectWinnersWatermarkQuery blip during cutover: %w", err))
				}
				return
			}
			gate, err := h.store.WinnersSupportsGate(obsCtx)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					blipErr.Store(fmt.Errorf("WinnersSupportsGate err during cutover: %w", err))
				}
				return
			}
			if !gate.Ready || gate.FullNeeded {
				blipErr.Store(fmt.Errorf("WinnersSupportsGate flipped during cutover: %+v", gate))
				return
			}
			select {
			case <-obsCtx.Done():
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()

	drainAllShards(t, h, sweepStore)
	stopObs()
	obsWG.Wait()
	if v := blipErr.Load(); v != nil {
		t.Fatal(v)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE singleton = 1 AND shard_count = 16`); n != 16 {
		t.Fatalf("post-cutover materialization rows with shard_count=16 = %d, want 16", n)
	}
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "F2(ii) K=1 -> K=16 cutover")
}

// TestSupplyChainImpactWinnersResweepShardedOverCapAndWakeLive proves F3 and F4:
// (F3) over-cap sharded tick stands down on newer stored contract, joins an already-
// running sweep, and folds staged scope marks before starting a fresh sweep;
// (F4) parked winners_watermark waiters wake under K=16 including tied-shard advancement.
func TestSupplyChainImpactWinnersResweepShardedOverCapAndWakeLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 F3 over-cap exclusive start + F4 tied-shard wake")
	const scope = "vuln-intel://11940-f34/a"
	h.seedScope(scope, scope+"/g1")
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, $2, $3, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at, updated_at = EXCLUDED.updated_at`,
		postgres.SupplyChainImpactSupportsBackfillMarker, postgres.SupplyChainImpactSupportsContractVersion, keyedNow)

	var findings []supplychaincore.SupplyChainImpactFinding
	for i := 0; i < 40; i++ {
		findings = append(findings, keyedFinding(fmt.Sprintf("CVE-2026-30%02d", i), fmt.Sprintf("pkg:npm/f34-%d", i), 10+i%5))
	}
	h.write(scope, scope+"/g1", findings...)

	// F3(a): over-cap shard tick with staged scope + fact marks starts and finishes a K=16 full sweep.
	h.addGeneration(scope, scope+"/g2", "pending")
	h.write(scope, scope+"/g2", findings...)
	h.activate(scope, scope+"/g1", scope+"/g2")
	capStore := h.store.WithShardCount(postgres.SupplyChainImpactWinnersShardCount)
	capStore.MaxIdentifiers = 1
	res, err := capStore.ResweepWinnersKeyedShard(h.ctx, 3, postgres.SupplyChainImpactWinnersShardCount)
	if err != nil || res.Skipped || res.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("F3(a) over-cap shard 3 tick = %+v, %v; want full sweep completion", res, err)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE singleton = 1 AND shard_count = 16`); n != 16 {
		t.Fatalf("F3(a) over-cap full sweep stamped %d shards, want 16", n)
	}
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "F3(a) over-cap shard sweep with staged scope marks")

	// F3(b): over-cap shard tick when a newer stored contract exists stands down cleanly.
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = $1 WHERE singleton = 1`,
		postgres.SupplyChainImpactWinnersContractVersion+1)
	res, err = capStore.ResweepWinnersKeyedShard(h.ctx, 3, postgres.SupplyChainImpactWinnersShardCount)
	if err != nil || !res.Skipped || !res.StoodDown {
		t.Fatalf("F3(b) newer contract over-cap shard tick = %+v, %v; want Skipped+StoodDown", res, err)
	}
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = $1 WHERE singleton = 1`,
		postgres.SupplyChainImpactWinnersContractVersion)

	// F3(c): already-running sweep of current contract is joined by shard 0 (not clobbered).
	errPause := errors.New("pause sweep for F3(c)")
	batches := 0
	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		batches++
		if batches > 1 {
			return errPause
		}
		return nil
	})
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = 0 WHERE singleton = 1`)
	sweepStore := h.store.WithShardCount(postgres.SupplyChainImpactWinnersShardCount)
	sweepStore.FullSweepCopies = 1
	if _, err := sweepStore.ResweepWinnersUnlessCurrent(h.ctx); !errors.Is(err, errPause) {
		restore()
		t.Fatalf("F3(c) setup running sweep = %v, want errPause", err)
	}
	restore()
	res, err = sweepStore.ResweepWinnersKeyedShard(h.ctx, 0, postgres.SupplyChainImpactWinnersShardCount)
	if err != nil || res.Skipped || res.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("F3(c) shard 0 joining running sweep = %+v, %v; want Path=full", res, err)
	}

	// F4: tied-shard advancement after a full sweep wakes a parked winners_watermark waiter.
	base := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET materialized_at = $1 WHERE singleton = 1`, base)
	waitTarget := base.Add(2 * time.Second)
	const workID = "wait-winners-11940-f4"
	h.exec(`INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', 'advisory_group_projection', 'scope', $1, 'retrying', 1, '{}'::jsonb, $4, $4)`,
		workID, scope, scope+"/g2", waitTarget)
	h.exec(`INSERT INTO reducer_waiting_items (
    work_item_id, waits_for_kind, waits_for_key, scope_id, generation_id, domain, failure_class, first_deferred_at, updated_at
) VALUES ($1, 'winners_watermark', jsonb_build_object('enqueued_at', $2::text), $3, $4, 'advisory_group_projection', 'advisory_group_winners_watermark_not_ready', $5, $5)`,
		workID, waitTarget.UTC().Format(time.RFC3339Nano), scope, scope+"/g2", waitTarget)

	// Advance shards 1..15 first (global min stays tied at shard 0 == base -> waiter stays parked).
	shardStore := h.store.WithShardCount(postgres.SupplyChainImpactWinnersShardCount)
	for s := 1; s < postgres.SupplyChainImpactWinnersShardCount; s++ {
		if _, err := shardStore.ResweepWinnersKeyedShard(h.ctx, s, postgres.SupplyChainImpactWinnersShardCount); err != nil {
			t.Fatalf("F4 advance shard %d: %v", s, err)
		}
	}
	if parked := h.count(`SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, workID); parked != 1 {
		t.Fatalf("F4 waiter woke prematurely while shard 0 still lagged: parked=%d", parked)
	}
	// Now advance shard 0; shard 0 moves the global min past waitTarget and wakes the waiter.
	if _, err := shardStore.ResweepWinnersKeyedShard(h.ctx, 0, postgres.SupplyChainImpactWinnersShardCount); err != nil {
		t.Fatalf("F4 advance shard 0: %v", err)
	}
	if parked := h.count(`SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, workID); parked != 0 {
		t.Fatalf("F4 waiter still parked after shard 0 advanced global watermark: parked=%d", parked)
	}
	// Re-park a second waiter with enqueued_at <= current global watermark to prove
	// shard 0 wakes due waiters even when globalWatermark == prevGlobal (tied-shard race).
	const tiedWorkID = "wait-winners-11940-f4-tied"
	var curGlobal time.Time
	if err := h.db.QueryRowContext(h.ctx, queryimpact.SelectWinnersWatermarkQuery).Scan(&curGlobal); err != nil {
		t.Fatalf("read global watermark: %v", err)
	}
	h.exec(`INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', 'advisory_group_projection', 'scope', $1, 'retrying', 1, '{}'::jsonb, $4, $4)`,
		tiedWorkID, scope, scope+"/g2", curGlobal.Add(-time.Second))
	h.exec(`INSERT INTO reducer_waiting_items (
    work_item_id, waits_for_kind, waits_for_key, scope_id, generation_id, domain, failure_class, first_deferred_at, updated_at
) VALUES ($1, 'winners_watermark', jsonb_build_object('enqueued_at', $2::text), $3, $4, 'advisory_group_projection', 'advisory_group_winners_watermark_not_ready', $5, $5)`,
		tiedWorkID, curGlobal.Add(-time.Second).UTC().Format(time.RFC3339Nano), scope, scope+"/g2", curGlobal)
	// Pin shard 1 at curGlobal so shard 0's tick sees globalWatermark == prevGlobal == curGlobal.
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET materialized_at = $1 WHERE singleton = 1 AND shard_id = 1`, curGlobal)
	if _, err := shardStore.ResweepWinnersKeyedShard(h.ctx, 0, postgres.SupplyChainImpactWinnersShardCount); err != nil {
		t.Fatalf("F4 tied-shard shard 0 tick: %v", err)
	}
	if parked := h.count(`SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, tiedWorkID); parked != 0 {
		t.Fatalf("F4 tied-shard waiter still parked after shard 0 cadence tick: parked=%d", parked)
	}
}
