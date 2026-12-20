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
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11442 scanned-volume escape: a first identifier whose pre-filter copies pass twice the scanned-copies budget admits nothing on the keyed path and starts the #11119 bounded full sweep with reason scanned_volume on disposable PostgreSQL 18; the just-under-threshold identifier still drains keyed, and the K=16 shard tick takes the same escape
//eshu:readiness:env ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE

// errStopSweepBatch ends a scanned-volume sweep call inside its first batch.
var errStopSweepBatch = errors.New("stop inside first sweep batch")

// TestSupplyChainImpactWinnersScannedVolumeEscapeStartsSweepLive is the
// #11442 proof: the oldest identifier holds 240 scanned copies while the
// test budget is 100, so its copy count (240) passes the escape threshold
// (2*100). The tick must admit nothing and delete no dirty row on the keyed
// path, start the bounded full sweep with reason scanned_volume, and the
// sweep must drain the hot identifier in bounded batches to parity. Before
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

	hotShard := int(postgres.SupplyChainImpactWinnersShardID("pkg:npm/budget-000", "repo-9805", "", "CVE-2026-BUDGET-000", ""))
	store := h.store.WithShardCount(postgres.SupplyChainImpactWinnersShardCount)
	store.ChunkMaxScannedCopies = 100
	store.FullSweepCopies = 50

	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		return errStopSweepBatch
	})
	var err error
	for range 20 {
		var res supplychaincore.SupplyChainImpactWinnersResweep
		res, err = store.ResweepWinnersKeyedShard(h.ctx, hotShard, postgres.SupplyChainImpactWinnersShardCount)
		if errors.Is(err, errStopSweepBatch) || (err == nil && !res.Skipped) {
			break
		}
		if err != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	restore()
	if !errors.Is(err, errStopSweepBatch) {
		t.Fatalf("hot shard %d tick = %v, want the planted stop inside the first sweep batch", hotShard, err)
	}
	_, running, reason, _, _ := fullSweepRowState(t, h)
	if !running || reason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("sweep row running %v reason %q, want a running scanned_volume sweep", running, reason)
	}

	got, err := store.ResweepWinnersKeyedShard(h.ctx, 0, postgres.SupplyChainImpactWinnersShardCount)
	if err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("shard-0 continuation = %+v, %v; want the finished full", got, err)
	}
	if got.FullSweepReason != telemetry.SupplyChainImpactWinnersFullReasonScannedVolume {
		t.Fatalf("finished sweep reason = %q, want scanned_volume", got.FullSweepReason)
	}
	h.assertParity("#11442 scanned-volume shard escape")
}

// TestSupplyChainImpactWinnersScannedVolumeCountPlanLive pins the escape's
// count-first probe shape: the five-tuple count over the seeded supports is
// an Index Only Scan on the covering winner index, so the deterministic
// pre-admission count stays far inside the 120s statement guard.
func TestSupplyChainImpactWinnersScannedVolumeCountPlanLive(t *testing.T) {
	h := newKeyedHarness(t, "#11442 scanned-volume count plan")
	// Several identifiers share the repository, so the five-tuple count is
	// selective only through the covering winner index prefix.
	seedScannedBudgetBacklog(h, 4)
	h.exec(`VACUUM ANALYZE supply_chain_impact_finding_supports`)

	// The seeded table is tiny, so the planner rightly prefers a seq scan;
	// disabling it proves the count can ride the covering index index-only
	// at production scale (the kev-first EXPLAIN pattern).
	tx, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(h.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("disable seqscan: %v", err)
	}
	if _, err := tx.ExecContext(h.ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
		t.Fatalf("disable bitmapscan: %v", err)
	}
	var plan strings.Builder
	rows, err := tx.QueryContext(h.ctx, `EXPLAIN (ANALYZE, BUFFERS, COSTS OFF)
SELECT count(*) FROM supply_chain_impact_finding_supports AS s
WHERE s.package_id = 'pkg:npm/budget-000' AND s.repository_id = 'repo-9805' AND s.subject_digest = ''
  AND COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), '') = 'CVE-2026-BUDGET-000'
  AND s.advisory_id = ''`)
	if err != nil {
		t.Fatalf("explain count: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	t.Logf("count plan:\n%s", plan.String())
	if !strings.Contains(plan.String(), "Index Only Scan") || !strings.Contains(plan.String(), "covering_winner") {
		t.Fatalf("count plan is not an index-only scan over the covering winner index:\n%s", plan.String())
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_finding_supports AS s
WHERE s.package_id = 'pkg:npm/budget-000' AND s.repository_id = 'repo-9805' AND s.subject_digest = ''
  AND COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), '') = 'CVE-2026-BUDGET-000'
  AND s.advisory_id = ''`); n != scannedBudgetScannedPerIdent {
		t.Fatalf("count = %d, want the identifier's %d scanned copies", n, scannedBudgetScannedPerIdent)
	}
}
