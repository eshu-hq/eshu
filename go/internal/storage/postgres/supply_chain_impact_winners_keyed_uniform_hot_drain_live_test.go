// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// Uniform-hot drain acceptance for eshu-hq/eshu#11867 (arbiter co-design).
//
// POST-LEVER, MUST-PASS ENROLLMENT: the 13k scanned-copies budget landed in
// this tree. The budget lever's gate is total wall to drain a fixed
// backlog, ticks back-to-back: single-tick wall/admitted is invariant to
// budget at F~=0, so per-admit cost can never gate a budget lever. The
// pre-lever 10k-era pins (45 admitted, 0.0022s/admitted warm) live in git
// history and the issue record; this test carries only the A/B gate.

// TestSupplyChainImpactUniformHotDrainAcceptanceLive is the #11867 drain
// acceptance, green post-lever. It drains a fixed backlog back-to-back at
// the forced 10k budget and at the 13k tree default; the 13k total wall
// must beat the 10k total past the lever cost margin. Each drain must
// reach depth zero with its final tick untruncated. winnersChunkTruncatedBy
// maps a drained tick to "" because budgetTruncated is set only when the
// chunk loop breaks early.
func TestSupplyChainImpactUniformHotDrainAcceptanceLive(t *testing.T) {
	h := newKeyedHarnessWithTimeout(t, "#11867 uniform-hot drain acceptance", 15*time.Minute)
	if uniformHotScannedPerIdent != 225 {
		t.Fatalf("fixture density = %d scanned/ident, want 225 (>=200 copies/ident per ruling)", uniformHotScannedPerIdent)
	}
	// A/B fixture sized so the tick count differs by budget: 174 idents at
	// 225 scanned/ident = 39150 scanned drains in 4 ticks at the 10k
	// budget (45+45+45+39) and 3 ticks at the 13k default (58+58+58).
	const idents = 174
	seedStart := time.Now()
	seedUniformHotFront(h, "drain", idents)
	t.Logf("drain: seeded %d idents (%d scanned) in %.1fs", idents, idents*uniformHotScannedPerIdent, time.Since(seedStart).Seconds())

	// The budget lever's only honest claim is amortizing per-tick fixed
	// cost: total wall to drain a fixed backlog, ticks back-to-back.
	// Single-tick wall/admitted is invariant to budget at F~=0, so it can
	// never gate a budget lever (arbiter ruling on #11867). Each pair
	// re-dirties the same front and drains it at the forced 10k budget
	// and at the 13k tree default; the 13k total must beat the 10k total
	// past the lever cost margin, or the lever is killed.
	const pairs = 3
	var total10k, total13k time.Duration
	for pair := 0; pair < pairs; pair++ {
		for legIdx, leg := range []struct {
			name   string
			budget int
			// wantFirst is the exact first-tick binding admission:
			// 44 fill 9900 with the 45th overshooting at 10k, 57 fill
			// 12825 with the 58th overshooting at 13k.
			wantFirst int64
		}{
			{"10k", 10000, 45},
			{"13k", 0, 58},
		} {
			h.store.ChunkMaxScannedCopies = leg.budget
			// Each pair-leg writes its own higher wave: an identical
			// rewrite is a content no-op, so the base rises every leg.
			uniformHotBump(h, "drain", idents, 1000*(1+pair*2+legIdx))
			var total time.Duration
			ticks := 0
			var last supplychaincore.SupplyChainImpactWinnersResweep
			for h.dirtyDepth() != 0 || h.stagingDepth() != 0 {
				start := time.Now()
				last = chunkedTick(h)
				total += time.Since(start)
				ticks++
				if last.ProbeVariant != supplychaincore.WinnersProbeVariantFallback {
					t.Errorf("pair %d %s: probe variant = %q, want %q (marker absent: TOP-1 must never run on unfilled rows)",
						pair, leg.name, last.ProbeVariant, supplychaincore.WinnersProbeVariantFallback)
				}
				if ticks == 1 && (last.ChunkIdentifiers != leg.wantFirst) {
					t.Errorf("pair %d %s: first tick admitted=%d, want %d (binding math changed: re-derive the fixture)",
						pair, leg.name, last.ChunkIdentifiers, leg.wantFirst)
				}
				if ticks > 8 {
					t.Fatalf("pair %d %s: still dirty after %d ticks (dirty=%d staging=%d): the drain is stuck, not slow",
						pair, leg.name, ticks, h.dirtyDepth(), h.stagingDepth())
				}
			}
			// The draining tick consumes its remainder: no budget trip.
			if last.ChunkTruncatedBy != "" {
				t.Errorf("pair %d %s: final tick truncated by = %q, want none (the drain consumed its window)", pair, leg.name, last.ChunkTruncatedBy)
			}
			t.Logf("pair %d %s: %d ticks total %.2fs", pair, leg.name, ticks, total.Seconds())
			if leg.name == "10k" {
				total10k += total
			} else {
				total13k += total
			}
		}
	}
	t.Logf("drain A/B: 10k total %.2fs, 13k total %.2fs", total10k.Seconds(), total13k.Seconds())
	if float64(total13k) >= float64(total10k)*(1-uniformHotLeverCostMargin) {
		t.Errorf("no budget lever: 13k total drain wall %.2fs is not past the %.0f%% margin below the 10k total %.2fs (kill the 13k lever)",
			total13k.Seconds(), uniformHotLeverCostMargin*100, total10k.Seconds())
	}
}
