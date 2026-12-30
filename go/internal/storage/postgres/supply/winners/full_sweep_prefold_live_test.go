// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Sweep-start prefold proofs (#11836 ruling C, T5). A bounded full sweep
// records the scope marks it sees at its start and drains only those at its
// final; a batch drains only the fact marks of its own interval. A start
// whose staging collapse was cut by the per-transaction budget left
// pre-start marks staged: the batches folded them after the start, so the
// final kept them queued and the stamp sat under them. The start now runs
// only in a transaction whose own collapse folded everything it saw;
// otherwise that collapse commits as a prefold step and the call repeats.

// prefoldSeed seeds three scopes, commits the seed full, opens the supports
// gate and empties both queues.
func prefoldSeed(t *testing.T, h *keyedHarness) []string {
	t.Helper()
	scopes := []string{"vuln-intel://11836-prefold/s0", "vuln-intel://11836-prefold/s1", "vuln-intel://11836-prefold/s2"}
	scopeRemainderBase(h, scopes, []string{"pf0", "pf1", "pf2"}, []int{3, 3, 3})
	fullSweepOpenGate(t, h, time.Now().Add(-time.Hour))
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	return scopes
}

// prefoldStagePreStart stages scope marks for scopes and one fact mark per
// supports row of the first scope: more rows than one collapse budget of 3.
func prefoldStagePreStart(h *keyedHarness, scopes []string) int {
	h.t.Helper()
	for _, scope := range scopes {
		scopeBudgetStage(h, scope, scope+"/g1")
	}
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_staging
    (kind, source, package_id, repository_id, subject_digest, c0, advisory_id)
SELECT 'fact', 'fact_upsert', package_id, repository_id, subject_digest,
       COALESCE(NULLIF(cve_id, ''), NULLIF(advisory_id, ''), ''), advisory_id
FROM supply_chain_impact_finding_supports WHERE scope_id = $1`, scopes[0])
	staged := h.stagingDepth()
	if staged <= 3 {
		h.t.Fatalf("staged %d pre-start marks, want more than one collapse budget of 3", staged)
	}
	return staged
}

// prefoldLeftBefore counts the marks, queued in the log or still staged,
// captured before at.
func prefoldLeftBefore(h *keyedHarness, at time.Time) int {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM (
    SELECT captured_at FROM supply_chain_impact_winners_dirty_log
    UNION ALL
    SELECT captured_at FROM supply_chain_impact_winners_dirty_staging) AS m
WHERE m.captured_at < $1`, at)
}

// prefoldLastStart reads the S_start of the last finished sweep.
func prefoldLastStart(h *keyedHarness) time.Time {
	h.t.Helper()
	var at time.Time
	if err := h.db.QueryRowContext(h.ctx, `SELECT last_full_s_start FROM supply_chain_impact_winners_full_sweep WHERE singleton = 1`).Scan(&at); err != nil {
		h.t.Fatalf("read last_full_s_start: %v", err)
	}
	return at.UTC()
}

// TestSupplyChainImpactWinnersFullSweepPrefoldDrainsPreStartMarksLive: the
// staging queue holds more pre-start marks than one collapse budget, plus a
// scope mark whose INSERT runs before the start but commits after it. The
// call prefolds before it starts, so after the final the only pre-start mark
// left is the late-committed one, and the stamp is
// LEAST(S_start, residual_min - 1us) = its capture time minus 1us.
func TestSupplyChainImpactWinnersFullSweepPrefoldDrainsPreStartMarksLive(t *testing.T) {
	h := newKeyedHarness(t, "#11836 sweep prefold proof")
	scopes := prefoldSeed(t, h)
	prefoldStagePreStart(h, scopes[:2])
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = $1 WHERE singleton = 1`,
		supplywinners.SupplyChainImpactWinnersContractVersion-1)

	late, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		t.Fatalf("begin late writer: %v", err)
	}
	defer func() { _ = late.Rollback() }()
	var lateAt time.Time
	if err := late.QueryRowContext(h.ctx, `INSERT INTO supply_chain_impact_winners_dirty_staging (kind, source, scope_id, generation_id)
VALUES ('scope', 'activation', $1, $1 || '/g1') RETURNING captured_at`, scopes[2]).Scan(&lateAt); err != nil {
		t.Fatalf("stage the late scope mark: %v", err)
	}
	lateAt = lateAt.UTC()

	store := h.store
	store.StagingCollapseMaxRows = 3
	var steps []string
	for len(steps) < 60 && !slices.Contains(steps, "finished") {
		step, err := WinnersFullSweepStepForTest(h.ctx, store, 1000)
		if err != nil {
			t.Fatalf("sweep step %d: %v", len(steps), err)
		}
		if step == "started" {
			if err := late.Commit(); err != nil {
				t.Fatalf("commit the late scope mark: %v", err)
			}
		}
		steps = append(steps, step)
	}
	if !slices.Contains(steps, "finished") {
		t.Fatalf("sweep did not finish in %d steps: %v", len(steps), steps)
	}
	sStart := prefoldLastStart(h)
	if !lateAt.Before(sStart) {
		t.Fatalf("late mark captured %s is not before S_start %s", lateAt.Format(time.RFC3339Nano), sStart.Format(time.RFC3339Nano))
	}
	if n := prefoldLeftBefore(h, sStart); n != 1 {
		t.Fatalf("pre-start marks queued after the final = %d, want only the late-committed scope mark (steps %v)", n, steps)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log
WHERE kind = 'scope' AND scope_id = $1 AND captured_at = $2`, scopes[2], lateAt); n != 1 {
		t.Fatalf("the late-committed scope mark is queued %d times, want 1", n)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization
WHERE singleton = 1 AND materialized_at = LEAST($1::timestamptz, $2::timestamptz - interval '1 microsecond')`, sStart, lateAt); n != 1 {
		wm, _ := fullSweepWatermark(t, h)
		t.Fatalf("watermark %s, want LEAST(S_start %s, late %s - 1us)", wm.Format(time.RFC3339Nano),
			sStart.Format(time.RFC3339Nano), lateAt.Format(time.RFC3339Nano))
	}
	if prefolds := slices.Index(steps, "started"); prefolds < 1 || steps[0] != "prefold" {
		t.Fatalf("steps %v: the start must come after at least one prefold step", steps)
	}
	if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, "prefold sweep"); f != 0 || r != 0 || stored != oracle {
		t.Fatalf("prefold sweep parity %d/%d stored %d oracle %d, want 0/0", f, r, stored, oracle)
	}
}

// TestSupplyChainImpactWinnersFullSweepKeyedCapPrefoldsBeforeStartLive: an
// over-cap keyed tick whose own collapse was budget-truncated starts no
// sweep. It commits the collapse with the idle horizon stamp and reports
// Bounded; the sweep starts on the first tick whose collapse folded
// everything, and after its final no pre-start mark is left.
func TestSupplyChainImpactWinnersFullSweepKeyedCapPrefoldsBeforeStartLive(t *testing.T) {
	h := newKeyedHarness(t, "#11836 keyed-cap prefold proof")
	scopes := prefoldSeed(t, h)
	staged := prefoldStagePreStart(h, scopes)
	before, _ := fullSweepWatermark(t, h)

	store := h.store
	store.StagingCollapseMaxRows, store.MaxIdentifiers, store.FullSweepCopies = 3, 1, 1000
	first, err := store.ResweepWinnersKeyed(h.ctx)
	if err != nil || first.Skipped {
		t.Fatalf("first over-cap tick = %+v, %v", first, err)
	}
	if first.Path != telemetry.SupplyChainImpactWinnersPathKeyed || !first.Bounded {
		t.Fatalf("first over-cap tick path %q bounded %v, want a bounded keyed prefold (no sweep start)", first.Path, first.Bounded)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE s_start IS NOT NULL`); n != 0 {
		t.Fatal("an over-cap tick with a truncated collapse started the sweep")
	}
	if left := h.stagingDepth(); left != staged-3 {
		t.Fatalf("staging after the prefold tick = %d, want %d (one budget of 3 folded)", left, staged-3)
	}
	wm, _ := fullSweepWatermark(t, h)
	if wm.Before(before) {
		t.Fatalf("prefold tick regressed the watermark %s -> %s", before, wm)
	}
	if n := h.count(`SELECT count(*) FROM (
    SELECT captured_at FROM supply_chain_impact_winners_dirty_log
    UNION ALL SELECT captured_at FROM supply_chain_impact_winners_dirty_staging) AS m
WHERE m.captured_at <= $1`, wm); n != 0 {
		t.Fatalf("prefold tick stamped %s over %d queued marks", wm.Format(time.RFC3339Nano), n)
	}

	last := first
	for tick := 1; last.Path != telemetry.SupplyChainImpactWinnersPathFull; tick++ {
		if tick == 20 {
			t.Fatalf("no tick finished the keyed-cap sweep in 20 ticks (last %+v)", last)
		}
		if last, err = store.ResweepWinnersKeyed(h.ctx); err != nil || last.Skipped {
			t.Fatalf("tick %d = %+v, %v", tick, last, err)
		}
	}
	if n := prefoldLeftBefore(h, prefoldLastStart(h)); n != 0 {
		t.Fatalf("pre-start marks queued after the keyed-cap final = %d, want 0", n)
	}
	if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, fmt.Sprintf("keyed-cap prefold (%d staged)", staged)); f != 0 || r != 0 || stored != oracle {
		t.Fatalf("keyed-cap prefold parity %d/%d stored %d oracle %d, want 0/0", f, r, stored, oracle)
	}
}
