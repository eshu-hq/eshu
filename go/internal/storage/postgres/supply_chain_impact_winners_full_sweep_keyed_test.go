// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestResweepWinnersKeyedOverCapStartsTheSweep pins round-3 ruling decision
// 2 rule B: a tick over the keyed cap deletes no admitted row, runs no
// rebuild and lifts no statement guard. In its own transaction it starts the
// bounded full sweep (reason keyed_cap, S_start the tick stamp), records the
// scope-mark set, and commits; then the sweep continues in the driver.
func TestResweepWinnersKeyedOverCapStartsTheSweep(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000, gateReady: true}
	store, _ := newPhaseStore(t, tx)
	if _, err := store.ResweepWinnersKeyed(context.Background()); err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	for _, forbidden := range []string{
		deleteWinnersKeyedAllDirtySQL, deleteWinnersKeyedAppliedDirtySQL,
		selectWinnersFullChunkPageSQL, applyWinnersFullChunkSQL, stampWinnersFullWatermarkSQL,
		stampWinnersWatermarkSQL, applyWinnersKeyedSQL, stampSupplyChainImpactWinnersContractSQL,
	} {
		if slices.Contains(tx.queries, forbidden) {
			t.Fatalf("over-cap tick ran %.70s; want no drain, rebuild or stamp", strings.TrimSpace(forbidden))
		}
	}
	for _, q := range tx.queries {
		if strings.Contains(strings.ToUpper(q), "RESET STATEMENT_TIMEOUT") {
			t.Fatalf("over-cap tick lifted the statement guard: %q", q)
		}
	}
	start := slices.Index(tx.queries, startWinnersFullSweepSQL)
	record := slices.Index(tx.queries, recordWinnersFullSweepScopeMarksSQL)
	if start < 0 || record < start {
		t.Fatalf("start at %d, scope record at %d; want the start then its scope-mark record", start, record)
	}
	// start args: full_id, target, S_start, prev watermark, ready, reason.
	if len(tx.startArgs) != 6 || tx.startArgs[5] != "keyed_cap" {
		t.Fatalf("start args = %v, want reason keyed_cap", tx.startArgs)
	}
	if got, ok := tx.startArgs[2].(time.Time); !ok || !got.Equal(phaseFakeNow) {
		t.Fatalf("start S_start = %v, want the tick stamp %v", tx.startArgs[2], phaseFakeNow)
	}
	admit := slices.Index(tx.queries, admitWinnersKeyedWindowSQL)
	if admit < 0 || admit > start {
		t.Fatalf("admission at %d, start at %d; the start follows the cap check in the tick", admit, start)
	}
}

// TestResweepWinnersKeyedContinuesARunningSweep pins rule A: under the lock
// a running sweep of this binary's target makes the tick roll back before
// admission and continue the sweep (continue-only); a newer target stands
// the tick down; an older target leaves the tick to run keyed.
func TestResweepWinnersKeyedContinuesARunningSweep(t *testing.T) {
	t.Parallel()

	binary := SupplyChainImpactWinnersContractVersion
	for name, tc := range map[string]struct {
		target                   int64
		wantAdmit, wantStoodDown bool
		wantContinued            bool
	}{
		"this binary's sweep is continued": {target: binary, wantContinued: true},
		"a newer sweep stands down":        {target: binary + 1, wantStoodDown: true},
		"an older sweep does not block":    {target: binary - 1, wantAdmit: true},
	} {
		tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100, sweepPeek: []any{true, tc.target}}
		store, _ := newPhaseStore(t, tx)
		got, err := store.ResweepWinnersKeyed(context.Background())
		if err != nil {
			t.Fatalf("%s: error %v", name, err)
		}
		if admitted := slices.Contains(tx.queries, admitWinnersKeyedWindowSQL); admitted != tc.wantAdmit {
			t.Fatalf("%s: admitted = %v, want %v", name, admitted, tc.wantAdmit)
		}
		if got.StoodDown != tc.wantStoodDown {
			t.Fatalf("%s: StoodDown = %v, want %v", name, got.StoodDown, tc.wantStoodDown)
		}
		// The continued sweep's step re-claims the lock in its own
		// transaction (the fake hands back the same one), so the claim runs
		// twice; the sweep never starts.
		claims := 0
		for _, q := range tx.queries {
			if q == tryClaimSupplyChainImpactWinnersResweepSQL {
				claims++
			}
		}
		if continued := claims == 2; continued != tc.wantContinued {
			t.Fatalf("%s: claims = %d, want continued %v", name, claims, tc.wantContinued)
		}
		if slices.Contains(tx.queries, startWinnersFullSweepSQL) {
			t.Fatalf("%s: a keyed tick started a sweep without the cap", name)
		}
	}
}

// TestResweepWinnersKeyedOverCapClosedGateStartsNothing pins review P3-1:
// the keyed-cap start reads the supports-ready gate under the lock, in the
// tick transaction, and on a closed gate (a flip after the maintainer's
// pre-lease read) it starts no sweep, records no scope set and commits
// nothing: the tick reports Skipped with SupportsNotReady.
func TestResweepWinnersKeyedOverCapClosedGateStartsNothing(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000}
	store, _ := newPhaseStore(t, tx)
	got, err := store.ResweepWinnersKeyed(context.Background())
	if err != nil || !got.Skipped || !got.SupportsNotReady {
		t.Fatalf("closed-gate over-cap tick = %+v, %v; want Skipped with SupportsNotReady", got, err)
	}
	for _, forbidden := range []string{startWinnersFullSweepSQL, recordWinnersFullSweepScopeMarksSQL, deleteWinnersKeyedAllDirtySQL} {
		if slices.Contains(tx.queries, forbidden) {
			t.Fatalf("closed-gate over-cap tick ran %.60s", strings.TrimSpace(forbidden))
		}
	}
	if !slices.Contains(tx.queries, supplyChainImpactSupportsReadySQL) {
		t.Fatalf("the keyed-cap start did not read the gate under the lock")
	}
}
