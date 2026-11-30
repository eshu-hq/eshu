// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// Uniform-hot drain acceptance for eshu-hq/eshu#11867 (arbiter co-design,
// shims-first: NO production edit rides with this test).
//
// RED BY DESIGN, HELD OUT OF MUST-PASS ENROLLMENT: a binding uniform-hot
// front plus sustained churn inflow must drain to zero. On current defaults
// the tick admits the pinned baseline per tick while the inflow re-dirties
// at least that many, so the depth stays flat and this test FAILS. The
// fill-completion plus budget co-design (admission up AND physical cost per
// admitted down past the lever predicate's margin) turns it GREEN.
//
// Hold-out enrollment (P1-1): the name deliberately drops the
// WinnersResweep alternation so the reducer-contention gate's -run filters
// do not select it; it is absent from scripts/lib/reducer_contention_
// inventory.json and rides a scheduled (non-blocking) ledger row. The
// enrollment guard carries the matching held-out exemption, locked to this
// exact name: re-enrolling it without removing the exemption fails the
// guard, and landing the lever without re-enrolling it fails too.
const (
	// uniformHotPreLeverAdmitted is the pinned pre-lever binding
	// admission: 45 idents at 225 scanned/ident against the 10k
	// scanned-copies default (44 fill 9900, the 45th overshoots).
	uniformHotPreLeverAdmitted = 45

	// uniformHotPreLeverWallPerAdmittedSecs is the pinned pre-lever
	// physical cost: tick wall per admitted identifier on the
	// disposable-database fixture. LAB-MEASURED 2026-11-30 (localhost
	// PostgreSQL 18, same fixture): tick1 wall 0.3s for 45 admitted
	// (cold cache) = 0.0067s/admitted, tick2 wall 0.1s for 45 admitted
	// (warm cache) = 0.0022s/admitted. Pinned at the WARM tick2-equivalent
	// rate: the lever check runs against the warm post-inflow tick, so a
	// cold pin would let cache warmth alone clear the cost leg past the
	// margin with no lever (lab warm tick2 0.0022 already beats 0.007 past
	// the 10% margin). RE-PIN from a warm-cache tick2-equivalent run at
	// lever time, when the exact-45 pin also relaxes per
	// uniformHotLeverLanded; the lever must then beat the re-pinned warm
	// rate past the predicate margin.
	uniformHotPreLeverWallPerAdmittedSecs = 0.0022
)

// TestSupplyChainImpactUniformHotDrainAcceptanceLive is the #11867
// failing-first drain acceptance. Unlike its predecessor revision, the
// lever check compares the post-inflow tick against the PINNED pre-lever
// baseline above — never tick1-vs-tick2 of the same run, where both ticks
// run the same code and no lever can ever show. A real lever greens this
// only through the draining tick: admission above the pin with warm-cache
// cost per admitted below the re-pinned warm rate (past the margin)
// satisfies uniformHotLeverAccepts, the tick that consumes its whole window
// reports no truncation reason, and the depth gate reaches zero. Asserting
// scanned_copies on the draining tick would keep even that lever RED —
// winnersChunkTruncatedBy maps a drained tick to "" because budgetTruncated
// is set only when the chunk loop breaks early — so the truncation asserts
// below split on uniformHotLeverLanded: both ticks must stop at the budget
// pre-lever, while post-lever the drained tick must report "".
func TestSupplyChainImpactUniformHotDrainAcceptanceLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 uniform-hot drain acceptance")
	if uniformHotScannedPerIdent != 225 {
		t.Fatalf("fixture density = %d scanned/ident, want 225 (>=200 copies/ident per ruling)", uniformHotScannedPerIdent)
	}
	const idents = 56
	seedStart := time.Now()
	seedUniformHotFront(h, "drain", idents)
	t.Logf("drain: seeded %d idents (12600 scanned) in %.1fs", idents, time.Since(seedStart).Seconds())
	// Captures stage first (direction C) and collapse on the first tick
	// folds them into one dirty row per identifier, the QA backlog shape.
	t.Logf("seeded: dirty=%d staging=%d pending=%d", h.dirtyDepth(), h.stagingDepth(), h.pendingDepth())

	start := time.Now()
	first := chunkedTick(h)
	firstWall := time.Since(start)
	t.Logf("tick1: admitted=%d scanned=%d kept=%d wall=%.1fs variant=%s truncated=%s dirty=%d staging=%d",
		first.ChunkIdentifiers, first.ChunkScannedCopies, first.ChunkKeptRows,
		firstWall.Seconds(), first.ProbeVariant, first.ChunkTruncatedBy,
		h.dirtyDepth(), h.stagingDepth())
	if uniformHotLeverLanded() {
		if first.ChunkIdentifiers < uniformHotPreLeverAdmitted {
			t.Fatalf("fixture below the pre-lever baseline with the lever landed: tick1 admitted=%d, want >=%d",
				first.ChunkIdentifiers, uniformHotPreLeverAdmitted)
		}
	} else if first.ChunkIdentifiers != uniformHotPreLeverAdmitted || first.ChunkScannedCopies != 10125 {
		t.Fatalf("fixture not binding: tick1 admitted=%d scanned=%d, want 45/10125 (225 scanned/ident at the 10k default: 44 fill 9900, 45th overshoots)",
			first.ChunkIdentifiers, first.ChunkScannedCopies)
	}
	// Sustained churn inflow: re-dirty every identifier of the front.
	uniformHotBump(h, "drain", idents)
	t.Logf("after inflow: dirty=%d staging=%d", h.dirtyDepth(), h.stagingDepth())

	start = time.Now()
	second := chunkedTick(h)
	secondWall := time.Since(start)
	t.Logf("tick2: admitted=%d scanned=%d kept=%d wall=%.1fs variant=%s truncated=%s dirty=%d staging=%d",
		second.ChunkIdentifiers, second.ChunkScannedCopies, second.ChunkKeptRows,
		secondWall.Seconds(), second.ProbeVariant, second.ChunkTruncatedBy,
		h.dirtyDepth(), h.stagingDepth())
	// Pre-fill gate pinned: the key-presence marker is absent on the
	// disposable database, so both ticks must run the shipped fallback text.
	// TOP-1 must never run on unfilled rows (arbiter decision 3).
	for name, variant := range map[string]string{
		"tick1": first.ProbeVariant,
		"tick2": second.ProbeVariant,
	} {
		if variant != supplychaincore.WinnersProbeVariantFallback {
			t.Errorf("%s probe variant = %q, want %q (marker absent: TOP-1 must never run on unfilled rows)", name, variant, supplychaincore.WinnersProbeVariantFallback)
		}
	}
	// Truncation follows the drain state. Pre-lever both ticks stop early
	// at the scanned-copies budget; post-lever the tick that drains its
	// window reports "" (no budget trip), so requiring scanned_copies there
	// would make a real lever un-greenable.
	if uniformHotLeverLanded() {
		if h.dirtyDepth() == 0 && second.ChunkTruncatedBy != "" {
			t.Errorf("tick2 truncated by = %q, want %q (the draining tick consumed its window: no budget trip to report)", second.ChunkTruncatedBy, "")
		}
	} else if first.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedCopies ||
		second.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedCopies {
		t.Errorf("tick1/tick2 truncated by = %q/%q, want %q/%q (the binding fixture must stop at the scanned-copies budget)",
			first.ChunkTruncatedBy, second.ChunkTruncatedBy,
			supplychaincore.WinnersChunkTruncatedByScannedCopies, supplychaincore.WinnersChunkTruncatedByScannedCopies)
	}
	// Physical rate, not metered scanned: wall per admitted identifier is the
	// local proxy for the per-copy cost the budget-vs-guard co-design fits.
	// The comparison pins the PRE-LEVER baseline, not tick1: tick1 runs the
	// same code as tick2, so a same-run comparison can never show a lever.
	secondPerAdmitted := secondWall.Seconds() / float64(max(second.ChunkIdentifiers, 1))
	t.Logf("drain rate: pinned baseline %d admitted at %.3fs/admitted; tick2 %d admitted at %.3fs/admitted",
		uniformHotPreLeverAdmitted, uniformHotPreLeverWallPerAdmittedSecs,
		second.ChunkIdentifiers, secondPerAdmitted)
	if got := h.dirtyDepth(); got != 0 {
		t.Errorf("RED (#11867): dirty depth after drain+inflow cycle = %d, want 0: admission matches inflow, no headroom", got)
	}
	if !uniformHotLeverAccepts(uniformHotPreLeverAdmitted, second.ChunkIdentifiers, uniformHotPreLeverWallPerAdmittedSecs, secondPerAdmitted) {
		t.Errorf("RED (#11867): no physical lever against the pinned baseline: admitted %d->%d, wall/admitted %.3fs->%.3fs (need admitted up AND physical cost per admitted down past the margin; a metered scanned cut alone stays RED per Decision-6)",
			uniformHotPreLeverAdmitted, second.ChunkIdentifiers, uniformHotPreLeverWallPerAdmittedSecs, secondPerAdmitted)
	}
}
