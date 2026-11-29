// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fullSweepSeed seeds the parity classes through the production writer and
// raw copies: multi-copy keys across scopes, an advisory-only key, an
// oversize identifier (many copies of one five-tuple), and ”/missing/JSON-
// null key components. It returns the scopes for the supports-only check.
func fullSweepSeed(t *testing.T, h *keyedHarness) {
	t.Helper()
	const (
		scopeA = "vuln-intel://sweep/a"
		scopeB = "vuln-intel://sweep/b"
	)
	h.seedScope(scopeA, scopeA+"/g1")
	h.seedScope(scopeB, scopeB+"/g1")
	h.write(scopeA, scopeA+"/g1",
		keyedFinding("CVE-2026-9201", "pkg:npm/sweep-a", 90),
		keyedFinding("CVE-2026-9202", "pkg:npm/sweep-b", 80),
		keyedAdvisoryFinding("GHSA-sweep-9203", "pkg:npm/sweep-adv", 30),
		keyedFinding("CVE-2026-9204", "pkg:npm/sweep-json", 60),
		keyedFinding("CVE-2026-9205", "pkg:npm/sweep-oversize", 50),
	)
	h.write(scopeB, scopeB+"/g1",
		keyedFinding("CVE-2026-9201", "pkg:npm/sweep-a", 91),
		keyedFinding("CVE-2026-9202", "pkg:npm/sweep-b", 79),
		keyedFinding("CVE-2026-9205", "pkg:npm/sweep-oversize", 51),
	)
	h.syncSupports()
	// '' vs missing vs JSON-null subject_digest copies of one identifier
	// (migration 338 stores all three as ''), at rising priorities.
	seed := top1FactID(t, h, scopeA, "CVE-2026-9204", 60)
	top1InsertRawCopy(t, h, scopeA, scopeA+"/g1", seed, "sweep-json-missing",
		`jsonb_set((s.payload - 'subject_digest'), '{priority_score}', '70')`)
	top1InsertRawCopy(t, h, scopeA, scopeA+"/g1", seed, "sweep-json-null",
		`jsonb_set(jsonb_set(s.payload, '{subject_digest}', 'null'), '{priority_score}', '80')`)
	top1InsertRawCopy(t, h, scopeA, scopeA+"/g1", seed, "sweep-json-empty",
		`jsonb_set(jsonb_set(s.payload, '{subject_digest}', '""'), '{priority_score}', '75')`)
	// Oversize identifier: more copies of one five-tuple than the small
	// budgets, so a batch must take it alone and whole.
	over := top1FactID(t, h, scopeA, "CVE-2026-9205", 50)
	for i := 0; i < 12; i++ {
		top1InsertRawCopy(t, h, scopeA, scopeA+"/g1", over, fmt.Sprintf("sweep-oversize-%02d", i),
			fmt.Sprintf(`jsonb_set(s.payload, '{priority_score}', '%d')`, 40+i))
	}
}

// fullSweepDamage makes the stored table wrong in every way a full must
// heal and the contract stale: a stale stored row, a rotated canonical key,
// and orphans that sort before every support and after every support (the
// open last range), then the supports-ready gate open.
func fullSweepDamage(t *testing.T, h *keyedHarness) {
	t.Helper()
	h.exec(`UPDATE supply_chain_impact_canonical_winners SET priority_score = priority_score + 1000
WHERE package_id = 'pkg:npm/sweep-a'`)
	h.exec(`UPDATE supply_chain_impact_canonical_winners SET canonical_key = canonical_key || ':rotated'
WHERE package_id = 'pkg:npm/sweep-b'`)
	for _, pkg := range []string{"pkg:npm/000-orphan", "pkg:npm/zzz-orphan"} {
		h.exec(`WITH src AS (
    SELECT * FROM supply_chain_impact_canonical_winners WHERE package_id = 'pkg:npm/sweep-adv' LIMIT 1
)
INSERT INTO supply_chain_impact_canonical_winners
SELECT (jsonb_populate_record(NULL::supply_chain_impact_canonical_winners,
    to_jsonb(src) || jsonb_build_object('package_id', $1::text, 'canonical_key', src.canonical_key || ':' || $1::text))).*
FROM src
ON CONFLICT DO NOTHING`, pkg)
	}
	h.exec(`UPDATE supply_chain_impact_winners_materialization SET contract_version = $1 WHERE singleton = 1`,
		postgres.SupplyChainImpactWinnersContractVersion-1)
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, now())
ON CONFLICT (marker_name) DO UPDATE SET completed_at = now(), contract_version = EXCLUDED.contract_version`,
		postgres.SupplyChainImpactSupportsBackfillMarker, postgres.SupplyChainImpactSupportsContractVersion)
	// The raw copies of fullSweepSeed are fact_records inserts outside the
	// impact writer, so the old-writer fence trigger marked their scope and
	// closed the gate (round-3 live run: every sweep test took the closed
	// gate). Clearing the fence is the test setup, not a heal: the raw
	// copies already synced their supports rows (top1InsertRawCopy checks).
	h.exec(`DELETE FROM supply_chain_impact_finding_supports_dirty`)
	fullSweepRequireGateOpen(t, h)
}

// fullSweepRequireGateOpen fails the test up front unless the supports gate
// reads ready, so a mis-seeded fixture fails loudly instead of letting a
// sweep test exercise the closed-gate route.
func fullSweepRequireGateOpen(t *testing.T, h *keyedHarness) {
	t.Helper()
	gate, err := h.store.WinnersSupportsGate(h.ctx)
	if err != nil || !gate.Ready {
		t.Fatalf("supports gate = %+v, %v; the sweep fixture needs it open", gate, err)
	}
}

// fullSweepAssertHealed requires parity with the supports oracle, a stamped
// contract at this binary's version, and no sweep left running.
func fullSweepAssertHealed(t *testing.T, h *keyedHarness, label string) {
	t.Helper()
	if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, label); f != 0 || r != 0 || stored != oracle {
		t.Fatalf("%s: supports-minus-stored=%d stored-minus-supports=%d stored=%d oracle=%d, want 0/0 and equal counts",
			label, f, r, stored, oracle)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE contract_version = $1`,
		postgres.SupplyChainImpactWinnersContractVersion); n != 1 {
		t.Fatalf("%s: contract not stamped at version %d", label, postgres.SupplyChainImpactWinnersContractVersion)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE s_start IS NOT NULL`); n != 0 {
		t.Fatalf("%s: a sweep is still running after the full", label)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE last_full_completed_at IS NOT NULL`); n != 1 {
		t.Fatalf("%s: no completed bounded sweep is recorded; the full did not run as the sweep", label)
	}
}

// TestSupplyChainImpactWinnersFullSweepMatchesSupportsOracleLive is the
// #11119 parity oracle: at every budget the bounded sweep heals the damaged
// table to the single-statement supports winner select, byte for byte.
func TestSupplyChainImpactWinnersFullSweepMatchesSupportsOracleLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 bounded full sweep parity oracle")
	fullSweepSeed(t, h)
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	for _, budget := range []int64{1, 7, 50, 1000, 0} {
		fullSweepDamage(t, h)
		store := h.store
		store.FullSweepCopies = budget
		var watermarkBefore time.Time
		_ = h.db.QueryRowContext(h.ctx, `SELECT materialized_at FROM supply_chain_impact_winners_materialization`).Scan(&watermarkBefore)
		got, err := store.ResweepWinnersUnlessCurrent(h.ctx)
		if err != nil || got.Skipped {
			t.Fatalf("budget %d: sweep = %+v, %v", budget, got, err)
		}
		if got.Path != telemetry.SupplyChainImpactWinnersPathFull {
			t.Fatalf("budget %d: path %q, want full", budget, got.Path)
		}
		fullSweepAssertHealed(t, h, fmt.Sprintf("budget %d", budget))
		var batches int
		if err := h.db.QueryRowContext(h.ctx, `SELECT last_full_batches FROM supply_chain_impact_winners_full_sweep`).Scan(&batches); err != nil {
			t.Fatalf("budget %d: read sweep row: %v", budget, err)
		}
		if budget == 1 && batches < 6 {
			t.Fatalf("budget 1 ran %d batches, want one per identifier (at least 6)", batches)
		}
		if got.Watermark.Before(watermarkBefore) {
			t.Fatalf("budget %d: watermark moved back from %s to %s", budget, watermarkBefore, got.Watermark)
		}
	}
}

// TestSupplyChainImpactWinnersFullSweepGateClosedRunsLegacyLive pins the
// closed-gate route: no sweep starts, the single-transaction full heals the
// table instead.
func TestSupplyChainImpactWinnersFullSweepGateClosedRunsLegacyLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 bounded full sweep gate-closed fallback")
	fullSweepSeed(t, h)
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	fullSweepDamage(t, h)
	h.exec(`UPDATE supply_chain_impact_finding_supports_backfill SET completed_at = NULL WHERE marker_name = $1`,
		postgres.SupplyChainImpactSupportsBackfillMarker)
	if got, err := h.store.ResweepWinnersUnlessCurrent(h.ctx); err != nil || got.Skipped {
		t.Fatalf("gate-closed full = %+v, %v", got, err)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE full_id > 0`); n != 0 {
		t.Fatalf("a sweep started with the gate closed")
	}
	fullSweepAssertHealed(t, h, "gate closed")
}

// TestSupplyChainImpactWinnersFullSweepResumesAndRacesLive stops a sweep
// between batches and resumes it from a second store (a pod roll), then races
// two stores over a fresh sweep. The resume keeps full_id and the committed
// batches; the race ends healed with no error from either store.
func TestSupplyChainImpactWinnersFullSweepResumesAndRacesLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 bounded full sweep resume and race")
	fullSweepSeed(t, h)
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	fullSweepDamage(t, h)
	for i, want := range []string{"started", "batch", "batch"} {
		got, err := h.store.WinnersFullSweepStepForTest(h.ctx, 1)
		if err != nil || got != want {
			t.Fatalf("step %d = %q, %v; want %q", i, got, err, want)
		}
	}
	var fullID, done int64
	if err := h.db.QueryRowContext(h.ctx, `SELECT full_id, batches_done FROM supply_chain_impact_winners_full_sweep`).Scan(&fullID, &done); err != nil || done != 2 {
		t.Fatalf("sweep row after two batches: full_id=%d batches=%d err=%v", fullID, done, err)
	}
	resumed := keyedHarnessStore(h.db)
	resumed.FullSweepCopies = 1
	if got, err := resumed.ResweepWinnersUnlessCurrent(h.ctx); err != nil || got.Skipped {
		t.Fatalf("resumed sweep = %+v, %v", got, err)
	}
	var lastID, lastBatches int64
	if err := h.db.QueryRowContext(h.ctx, `SELECT full_id, last_full_batches FROM supply_chain_impact_winners_full_sweep`).Scan(&lastID, &lastBatches); err != nil {
		t.Fatalf("read resumed sweep row: %v", err)
	}
	if lastID != fullID || lastBatches <= done {
		t.Fatalf("resume restarted the sweep: full_id %d->%d, batches %d after %d", fullID, lastID, lastBatches, done)
	}
	fullSweepAssertHealed(t, h, "resumed")

	fullSweepDamage(t, h)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			store := keyedHarnessStore(h.db)
			store.FullSweepCopies = 1
			_, errs[i] = store.ResweepWinnersUnlessCurrent(h.ctx)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racing store %d: %v", i, err)
		}
	}
	// A store that lost every lock retry returns Skipped; finish the sweep.
	if got, err := h.store.ResweepWinnersUnlessCurrent(h.ctx); err != nil {
		t.Fatalf("finish raced sweep = %+v, %v", got, err)
	}
	fullSweepAssertHealed(t, h, "raced")
}
