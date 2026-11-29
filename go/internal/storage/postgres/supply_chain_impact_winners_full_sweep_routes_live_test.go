// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Live proofs of the #11119 round-3 ruling routes: a closed gate writes
// nothing (decision 1), the keyed cap starts and continues the sweep
// (decision 2), and the supports-ready full runs as the sweep and is
// discharged by last_full_s_start (decision 3). Decision 4 (the recorded
// scope-mark set) rides the keyed-cap proof.

// fullSweepOpenGate completes the supports marker at completedAt, clears the
// old-writer fence the fixture's raw plants tripped, and requires the gate
// open.
func fullSweepOpenGate(t *testing.T, h *keyedHarness, completedAt time.Time) {
	t.Helper()
	openWinnersSupportsGateLive(t, h.ctx, h.db, completedAt)
	fullSweepRequireGateOpen(t, h)
}

// openWinnersSupportsGateLive opens the supports-ready gate on any proof
// database: it completes the supports marker at completedAt, clears the
// old-writer fence that raw fact plants trip, and requires the gate to read
// ready, so a mis-seeded fixture fails here instead of letting a sweep test
// take the closed-gate route (#11119 round-3 ruling decision 1: a closed gate
// writes nothing).
func openWinnersSupportsGateLive(t *testing.T, ctx context.Context, database *sql.DB, completedAt time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, $3)
ON CONFLICT (marker_name) DO UPDATE SET completed_at = EXCLUDED.completed_at, contract_version = EXCLUDED.contract_version`,
		postgres.SupplyChainImpactSupportsBackfillMarker, postgres.SupplyChainImpactSupportsContractVersion, completedAt); err != nil {
		t.Fatalf("complete the supports marker: %v", err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM supply_chain_impact_finding_supports_dirty`); err != nil {
		t.Fatalf("clear the supports fence: %v", err)
	}
	if ready, err := postgres.SupplyChainImpactSupportsReady(ctx, postgres.SQLDB{DB: database}); err != nil || !ready {
		t.Fatalf("supports gate ready = %v, %v; the fixture needs it open", ready, err)
	}
}

// fullSweepRowState reads the sweep row's id, running flag, reason, batch
// count and whether the cursor is NULL.
func fullSweepRowState(t *testing.T, h *keyedHarness) (fullID int64, running bool, reason string, batches int64, cursorNull bool) {
	t.Helper()
	if err := h.db.QueryRowContext(h.ctx, `SELECT full_id, s_start IS NOT NULL, COALESCE(reason, ''), batches_done, cursor_package_id IS NULL
FROM supply_chain_impact_winners_full_sweep WHERE singleton = 1`).Scan(&fullID, &running, &reason, &batches, &cursorNull); err != nil {
		t.Fatalf("read sweep row: %v", err)
	}
	return fullID, running, reason, batches, cursorNull
}

// fullSweepWatermark reads the committed watermark and contract version.
func fullSweepWatermark(t *testing.T, h *keyedHarness) (time.Time, int64) {
	t.Helper()
	var at time.Time
	var version int64
	if err := h.db.QueryRowContext(h.ctx, `SELECT materialized_at, contract_version FROM supply_chain_impact_winners_materialization WHERE singleton = 1`).Scan(&at, &version); err != nil {
		t.Fatalf("read watermark: %v", err)
	}
	return at, version
}

// fullSweepSnapshotDiff counts winners rows that differ from the snapshot
// table in either direction (EXCEPT ALL over every column as text).
func fullSweepSnapshotDiff(t *testing.T, h *keyedHarness, snapshot string) int {
	t.Helper()
	return h.count(`SELECT count(*) FROM (
    (SELECT w::text FROM supply_chain_impact_canonical_winners AS w EXCEPT ALL SELECT s::text FROM ` + snapshot + ` AS s)
    UNION ALL
    (SELECT s::text FROM ` + snapshot + ` AS s EXCEPT ALL SELECT w::text FROM supply_chain_impact_canonical_winners AS w)) AS d`)
}

// TestSupplyChainImpactWinnersFullSweepGateClosedWritesNothingLive replaces
// the round-3 closed-gate fallback proof (decision 1): a sweep with one
// committed batch, then a closed gate, ends with Skipped and
// SupportsNotReady, winners, watermark and contract unchanged, and the sweep
// aborted. After the gate reopens the next start is a new sweep from a NULL
// cursor, and it heals the table.
func TestSupplyChainImpactWinnersFullSweepGateClosedWritesNothingLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 bounded full sweep closed gate writes nothing")
	fullSweepSeed(t, h)
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	fullSweepDamage(t, h)
	for i, want := range []string{"started", "batch"} {
		if got, err := h.store.WinnersFullSweepStepForTest(h.ctx, 1); err != nil || got != want {
			t.Fatalf("step %d = %q, %v; want %q", i, got, err, want)
		}
	}
	fullID, running, _, batches, _ := fullSweepRowState(t, h)
	if !running || batches != 1 {
		t.Fatalf("sweep before the gate closes: running %v batches %d, want one committed batch", running, batches)
	}
	h.exec(`DROP TABLE IF EXISTS sweep_gate_snapshot`)
	h.exec(`CREATE TABLE sweep_gate_snapshot AS SELECT * FROM supply_chain_impact_canonical_winners`)
	t.Cleanup(func() { _, _ = h.db.ExecContext(context.Background(), `DROP TABLE IF EXISTS sweep_gate_snapshot`) })
	watermark, contract := fullSweepWatermark(t, h)

	h.exec(`UPDATE supply_chain_impact_finding_supports_backfill SET completed_at = NULL WHERE marker_name = $1`,
		postgres.SupplyChainImpactSupportsBackfillMarker)
	got, err := h.store.ResweepWinnersUnlessCurrent(h.ctx)
	if err != nil || !got.Skipped || !got.SupportsNotReady {
		t.Fatalf("closed-gate full = %+v, %v; want Skipped with SupportsNotReady", got, err)
	}
	if diff := fullSweepSnapshotDiff(t, h, "sweep_gate_snapshot"); diff != 0 {
		t.Fatalf("a closed gate changed %d winners rows (EXCEPT ALL both ways)", diff)
	}
	if w, c := fullSweepWatermark(t, h); !w.Equal(watermark) || c != contract {
		t.Fatalf("watermark %v contract %d after a closed gate, want %v and %d", w, c, watermark, contract)
	}
	if _, stillRunning, _, _, _ := fullSweepRowState(t, h); stillRunning {
		t.Fatalf("the sweep still runs after the gate closed; want it aborted")
	}

	fullSweepOpenGate(t, h, time.Now())
	if step, err := h.store.WinnersFullSweepStepForTest(h.ctx, 1); err != nil || step != "started" {
		t.Fatalf("first step after the gate reopens = %q, %v; want a fresh start", step, err)
	}
	newID, _, _, newBatches, cursorNull := fullSweepRowState(t, h)
	if newID <= fullID || newBatches != 0 || !cursorNull {
		t.Fatalf("restart full_id %d->%d batches %d cursor NULL %v; want a new sweep from a NULL cursor", fullID, newID, newBatches, cursorNull)
	}
	store := h.store
	store.FullSweepCopies = 1
	if got, err := store.ResweepWinnersUnlessCurrent(h.ctx); err != nil || got.Skipped {
		t.Fatalf("reopened sweep = %+v, %v", got, err)
	}
	fullSweepAssertHealed(t, h, "gate reopened")
}

// errStopAfterOneBatch ends a keyed-cap sweep call after its first batch.
var errStopAfterOneBatch = errors.New("stop after one batch")

// TestSupplyChainImpactWinnersFullSweepKeyedCapStartsTheSweepLive proves
// decision 2 and the scope-mark half of decision 4 on a real server. A
// keyed tick whose scope marks expand past a low MaxIdentifiers starts the
// sweep (reason keyed_cap) instead of rebuilding in the tick, and stopped
// after one batch it leaves the scope marks queued and the watermark
// unchanged. A second store continues it through rule A: parity is 0 both
// ways, the recorded scope mark is gone, the mark re-marked mid-sweep is
// still queued with the watermark under it, and the next keyed tick runs
// keyed with full_id unchanged. RED on 272ee3f1bc: the tick rebuilt in its
// own transaction, so full_id never moved.
func TestSupplyChainImpactWinnersFullSweepKeyedCapStartsTheSweepLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 keyed cap starts the bounded sweep")
	fullSweepSeed(t, h)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	h.exec(`UPDATE supply_chain_impact_canonical_winners SET priority_score = priority_score + 1000 WHERE package_id = 'pkg:npm/sweep-a'`)
	for _, scope := range []string{"vuln-intel://sweep/a", "vuln-intel://sweep/b"} {
		h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (kind, source, scope_id, generation_id, captured_at)
VALUES ('scope', 'activation', $1, $1 || '/g1', clock_timestamp())`, scope)
	}
	// The single-transaction seed full never creates the sweep row.
	startID := int64(h.count(`SELECT COALESCE(max(full_id), 0) FROM supply_chain_impact_winners_full_sweep`))
	watermark, _ := fullSweepWatermark(t, h)

	batches := 0
	restore := postgres.SetWinnersFullSweepBatchHookForTest(func(context.Context, db.Transaction, int64) error {
		batches++
		if batches > 1 {
			return errStopAfterOneBatch
		}
		return nil
	})
	store := h.store
	store.MaxIdentifiers, store.FullSweepCopies = 1, 1
	if _, err := store.ResweepWinnersKeyed(h.ctx); !errors.Is(err, errStopAfterOneBatch) {
		restore()
		t.Fatalf("keyed-cap tick = %v, want the planted stop after one batch", err)
	}
	restore()
	fullID, running, reason, done, _ := fullSweepRowState(t, h)
	if fullID <= startID || !running || reason != telemetry.SupplyChainImpactWinnersFullReasonKeyedCap || done != 1 {
		t.Fatalf("sweep row full_id %d->%d running %v reason %q batches %d; want a keyed_cap sweep with one batch",
			startID, fullID, running, reason, done)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log WHERE kind = 'scope'`); n != 2 {
		t.Fatalf("scope marks after one batch = %d, want both still queued", n)
	}
	if w, _ := fullSweepWatermark(t, h); !w.Equal(watermark) {
		t.Fatalf("watermark moved mid-sweep: %v -> %v", watermark, w)
	}
	// Re-mark scope b mid-sweep: a higher version stays queued after the final.
	h.exec(`UPDATE supply_chain_impact_winners_dirty_log SET dirty_version = dirty_version + 1
WHERE kind = 'scope' AND scope_id = 'vuln-intel://sweep/b'`)

	second := keyedHarnessStore(h.db)
	second.MaxIdentifiers, second.FullSweepCopies = 1, 1
	got, err := second.ResweepWinnersKeyed(h.ctx)
	if err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("continued keyed-cap sweep = %+v, %v; want the finished full", got, err)
	}
	if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, "keyed cap"); f != 0 || r != 0 || stored != oracle {
		t.Fatalf("keyed cap parity %d/%d stored %d oracle %d, want 0/0", f, r, stored, oracle)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log WHERE kind = 'scope' AND scope_id = 'vuln-intel://sweep/a'`); n != 0 {
		t.Fatalf("recorded scope mark a still queued after the final (%d)", n)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log AS d, supply_chain_impact_winners_materialization AS m
WHERE d.kind = 'scope' AND d.scope_id = 'vuln-intel://sweep/b' AND m.materialized_at < d.captured_at`); n != 1 {
		t.Fatalf("re-marked scope mark b: %d queued under the watermark, want 1", n)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep_scope_marks`); n != 0 {
		t.Fatalf("recorded scope set not cleared by the final (%d rows)", n)
	}
	next := keyedHarnessStore(h.db)
	next.MaxKeyFraction = 1000
	tick, err := next.ResweepWinnersKeyed(h.ctx)
	if err != nil || tick.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		t.Fatalf("next tick = %+v, %v; want the keyed path", tick, err)
	}
	if id, _, _, _, _ := fullSweepRowState(t, h); id != fullID {
		t.Fatalf("the next keyed tick moved full_id %d -> %d", fullID, id)
	}
}

// TestSupplyChainImpactWinnersFullSweepSupportsReadyDischargesLive proves
// decision 3: with the contract current and the marker completed after the
// watermark, the supports-ready full runs as the sweep; a mark captured
// before the marker and inserted behind the cursor mid-sweep caps the final
// stamp under the marker, yet full_needed reads false after the final
// (last_full_s_start discharges it), and the next keyed tick runs keyed with
// full_id unchanged.
func TestSupplyChainImpactWinnersFullSweepSupportsReadyDischargesLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 supports-ready full runs as the sweep")
	fullSweepSeed(t, h)
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	completed := time.Now().Add(time.Second)
	time.Sleep(1100 * time.Millisecond)
	fullSweepOpenGate(t, h, completed)
	if gate, err := h.store.WinnersSupportsGate(h.ctx); err != nil || !gate.FullNeeded {
		t.Fatalf("gate = %+v, %v; want FullNeeded before the sweep", gate, err)
	}
	for i, want := range []string{"started", "batch"} {
		if got, err := h.store.WinnersSupportsReadySweepStepForTest(h.ctx, 1); err != nil || got != want {
			t.Fatalf("step %d = %q, %v; want %q", i, got, err, want)
		}
	}
	// A fact mark behind the cursor, captured before the marker completed:
	// no later batch drains it, so the final stamp is capped under it.
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_log (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at)
SELECT 'fact', 'fact_upsert', cursor_package_id, cursor_repository_id, cursor_subject_digest, cursor_c0, cursor_advisory_id, $1::timestamptz - interval '1 minute'
FROM supply_chain_impact_winners_full_sweep WHERE singleton = 1 AND cursor_package_id IS NOT NULL`, completed)
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log WHERE kind = 'fact'`); n != 1 {
		t.Fatalf("planted marks behind the cursor = %d, want 1", n)
	}
	store := h.store
	store.FullSweepCopies = 1
	if got, err := store.ResweepWinnersUnlessNewer(h.ctx); err != nil || got.Skipped || got.Path != telemetry.SupplyChainImpactWinnersPathFull {
		t.Fatalf("supports-ready sweep = %+v, %v; want the finished full", got, err)
	}
	fullID, _, reason, _, _ := fullSweepRowState(t, h)
	var lastBatches int64
	if err := h.db.QueryRowContext(h.ctx, `SELECT last_full_batches FROM supply_chain_impact_winners_full_sweep`).Scan(&lastBatches); err != nil || lastBatches < 3 {
		t.Fatalf("last_full_batches = %d, %v; want three or more separate batch commits", lastBatches, err)
	}
	if reason != telemetry.SupplyChainImpactWinnersFullReasonSupportsReady {
		t.Fatalf("sweep reason %q, want supports_ready", reason)
	}
	if w, _ := fullSweepWatermark(t, h); !w.Before(completed) {
		t.Fatalf("watermark %v not capped under the marker %v by the planted mark; the proof needs the cap", w, completed)
	}
	if gate, err := h.store.WinnersSupportsGate(h.ctx); err != nil || gate.FullNeeded {
		t.Fatalf("gate after the sweep = %+v, %v; want FullNeeded false (last_full_s_start discharges it)", gate, err)
	}
	tick, err := h.store.ResweepWinnersKeyed(h.ctx)
	if err != nil || tick.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		t.Fatalf("next tick = %+v, %v; want the keyed path", tick, err)
	}
	if id, _, _, _, _ := fullSweepRowState(t, h); id != fullID {
		t.Fatalf("the next tick moved full_id %d -> %d", fullID, id)
	}
}
