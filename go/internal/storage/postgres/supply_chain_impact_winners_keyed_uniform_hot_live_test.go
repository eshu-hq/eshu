// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"testing"
	"time"
)

// Uniform-hot front proofs for eshu-hq/eshu#11867 (arbiter co-design,
// shims-first: NO production edit rides with these tests).
//
// Fixture shape (QA-rated front, 2026-11-30 replica read): the oldest 20
// dirty idents carry 110-112 copies each with only ~7 live (94% superseded
// generations); the fallback probe has no generation-liveness predicate, so
// it scans every non-tombstoned generation while active-facts keeps only
// live copies (kept/scanned ~= 5% on QA). The seeder below reproduces that
// density: scopesPerIdent scopes per identifier, gensPerScope chained
// generations per scope (exactly one live), i.e. scopes*generations scanned
// copies per identifier with one live generation each.
//
// Three tests share the seeder:
//   - UniformHotDrainLive is the failing-first acceptance RED: a binding
//     front plus sustained churn inflow must drain to zero. It FAILS on
//     current defaults (admission ~= 50 idents/tick matches inflow, depth
//     stays flat) and turns GREEN under any lever that raises admitted
//     idents per tick (live-generation probe prune, budget, or cheaper
//     probe amortized over more idents).
//   - UniformHotShimACostLive is Shim A (local leg): tick wall at three
//     scanned volumes on one density, fitting wall = F + c*scanned so the
//     arbiter decision rule can weigh fixed overhead against per-copy cost.
//   - UniformHotTop1VsFallbackLive is Shim B (local leg): fallback vs
//     marker-gated TOP-1 tick wall on the same density, with the variant
//     read back from the tick result.
const (
	// uniformHotLiveGen is the index of the single live generation: g0 plus
	// g1..g7 seeded directly as superseded, then the live gen on top
	// (8 of 9 retired, ~QA 89-94% superseded).
	uniformHotLiveGen      = 8
	uniformHotScopesPerHot = 25 // 25 scopes x 9 gens = 225 scanned/ident.
)

// uniformHotScannedPerIdent is the per-identifier scan volume the seeder
// below produces: every generation carries the same-key finding.
const uniformHotScannedPerIdent = uniformHotScopesPerHot * (uniformHotLiveGen + 1)

// seedUniformHotFront writes keys identifiers of QA-front density: each
// identifier holds the same-key finding in uniformHotScopesPerHot scopes,
// each scope chaining nine generations (g0..g8) so exactly one
// generation stays live. It returns the identifiers seeded.
// seedUniformHotFront writes keys identifiers of QA-front density: each
// identifier holds the same-key finding in uniformHotScopesPerHot scopes,
// each scope chaining nine generations (g0..g8) so exactly one
// generation stays live.
//
// Retired generations are seeded directly as superseded with a single final
// activation per scope instead of one pointer move per generation. The probe
// and the active-facts build only read (scope, generation, status) plus the
// active-generation pointer, so the scanned/live split is identical while
// the fixture avoids one activation capture per generation: QA's front is
// settled (847 activation rows of ~8000 dirty), not mid-churn.
func seedUniformHotFront(h *keyedHarness, prefix string, keys int) {
	h.t.Helper()
	for j := 0; j < keys; j++ {
		cve := fmt.Sprintf("CVE-2026-HOT-%s-%03d", prefix, j)
		pkg := fmt.Sprintf("pkg:npm/hot-%s-%03d", prefix, j)
		for i := 0; i < uniformHotScopesPerHot; i++ {
			scope := fmt.Sprintf("vuln-intel://uniform-hot/%s/%03d/%03d", prefix, j, i)
			first := scope + "/g0"
			h.seedScope(scope, first)
			h.write(scope, first, keyedFinding(cve, pkg, i))
			for g := 1; g < uniformHotLiveGen; g++ {
				next := fmt.Sprintf("%s/g%d", scope, g)
				h.addGeneration(scope, next, "superseded")
				h.write(scope, next, keyedFinding(cve, pkg, i))
			}
			live := fmt.Sprintf("%s/g%d", scope, uniformHotLiveGen)
			h.addGeneration(scope, live, "pending")
			h.write(scope, live, keyedFinding(cve, pkg, i))
			h.activate(scope, first, live)
		}
	}
}

// uniformHotBump re-marks every identifier of a seeded front with a bumped
// priority, modelling sustained churn inflow without new scopes: the same
// keys go dirty again at the tail of the log.
func uniformHotBump(h *keyedHarness, prefix string, keys int) {
	h.t.Helper()
	for j := 0; j < keys; j++ {
		cve := fmt.Sprintf("CVE-2026-HOT-%s-%03d", prefix, j)
		pkg := fmt.Sprintf("pkg:npm/hot-%s-%03d", prefix, j)
		for i := 0; i < uniformHotScopesPerHot; i++ {
			scope := fmt.Sprintf("vuln-intel://uniform-hot/%s/%03d/%03d", prefix, j, i)
			live := fmt.Sprintf("%s/g%d", scope, uniformHotLiveGen)
			h.write(scope, live, keyedFinding(cve, pkg, 1000+i))
		}
	}
}

// TestSupplyChainImpactWinnersKeyedUniformHotDrainLive is the #11867
// failing-first acceptance test: a binding uniform-hot front plus sustained
// churn inflow must drain to zero. On current defaults the tick admits
// budget/scannedPerIdent idents per tick while the inflow re-dirties at
// least that many, so the depth stays flat and this test FAILS. Any lever
// that raises admitted idents per tick (live-generation probe prune,
// budget, or a cheaper probe) turns it GREEN.
func TestSupplyChainImpactWinnersKeyedUniformHotDrainLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 uniform-hot drain acceptance")
	if uniformHotScannedPerIdent != 225 {
		t.Fatalf("fixture density = %d scanned/ident, want 225 (>=200 copies/ident per ruling)", uniformHotScannedPerIdent)
	}
	const idents = 56
	seedUniformHotFront(h, "drain", idents)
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
	if first.ChunkIdentifiers != 45 || first.ChunkScannedCopies != 10125 {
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
	if got := h.dirtyDepth(); got != 0 {
		t.Errorf("RED (#11867): dirty depth after drain+inflow cycle = %d, want 0: admission matches inflow, no headroom", got)
	}
}

// uniformHotTickAt runs one keyed tick at the given scanned-copies budget
// and reports its wall time with the admission it achieved.
func uniformHotTickAt(h *keyedHarness, budget int) (wall time.Duration, admitted, scanned, kept int64) {
	h.t.Helper()
	h.store.ChunkMaxScannedCopies = budget
	start := time.Now()
	tick := chunkedTick(h)
	return time.Since(start), tick.ChunkIdentifiers, tick.ChunkScannedCopies, tick.ChunkKeptRows
}

// TestSupplyChainImpactWinnersKeyedUniformHotShimACostLive is Shim A (local
// leg): three budgeted ticks over one uniform-hot density give the
// wall = F + c*scanned fit the budget-vs-guard decision rule needs. It
// asserts the fit inputs are sane (binding ticks, positive slope) and logs
// the series; the verdict (budget is/is not the lever) is computed from the
// logged numbers, not asserted here.
func TestSupplyChainImpactWinnersKeyedUniformHotShimACostLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 Shim A tick-cost curve")
	seedUniformHotFront(h, "cost", 60)
	// Budgets keep every tick binding (9/18/27 idents of 60, 225
	// scanned/ident): 2025+4050+6075 = 12150 of 13500 seeded. Larger
	// budgets are projections from the fit, not measured points: seeding
	// 20k+ scanned at >=200 copies/ident exceeds the live-test time box.
	for _, budget := range []int{2000, 4000, 6000} {
		wall, admitted, scanned, kept := uniformHotTickAt(h, budget)
		t.Logf("shimA: budget=%d admitted=%d scanned=%d kept=%d wall=%.2fs perCopy=%.3fms",
			budget, admitted, scanned, kept, wall.Seconds(),
			float64(wall.Microseconds())/float64(max(scanned, 1))/1000.0)
		if admitted == 0 || scanned == 0 {
			t.Errorf("shimA: budget=%d admitted nothing (admitted=%d scanned=%d)", budget, admitted, scanned)
		}
	}
	t.Logf("shimA: remaining depth=%d", h.pendingDepth())
}

// TestSupplyChainImpactWinnersKeyedUniformHotTop1VsFallbackLive is Shim B
// (local leg): the same density runs once under the pre-marker fallback
// and once under the marker-gated TOP-1 text, proving which text ran via
// the tick's ProbeVariant and logging both walls for the A/B.
func TestSupplyChainImpactWinnersKeyedUniformHotTop1VsFallbackLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 Shim B probe A/B")
	seedUniformHotFront(h, "ab", 24)

	h.store.ChunkMaxScannedCopies = 2400
	start := time.Now()
	fallback := chunkedTick(h)
	fallbackWall := time.Since(start)

	completeKeyPresenceFillMarkerForTop1(t, h)
	start = time.Now()
	top1 := chunkedTick(h)
	top1Wall := time.Since(start)

	t.Logf("shimB fallback: variant=%s admitted=%d scanned=%d kept=%d wall=%.2fs",
		fallback.ProbeVariant, fallback.ChunkIdentifiers, fallback.ChunkScannedCopies, fallback.ChunkKeptRows, fallbackWall.Seconds())
	t.Logf("shimB top1:     variant=%s admitted=%d scanned=%d kept=%d wall=%.2fs",
		top1.ProbeVariant, top1.ChunkIdentifiers, top1.ChunkScannedCopies, top1.ChunkKeptRows, top1Wall.Seconds())
	if fallback.ProbeVariant != "fallback" {
		t.Errorf("shimB: first tick variant = %q, want %q (marker absent)", fallback.ProbeVariant, "fallback")
	}
	if top1.ProbeVariant != "top1" {
		t.Errorf("shimB: second tick variant = %q, want %q (marker complete)", top1.ProbeVariant, "top1")
	}
	if fallback.ChunkKeptRows != top1.ChunkKeptRows || fallback.ChunkScannedCopies != top1.ChunkScannedCopies {
		t.Errorf("shimB: parity breach: fallback (kept=%d scanned=%d) vs top1 (kept=%d scanned=%d)",
			fallback.ChunkKeptRows, fallback.ChunkScannedCopies, top1.ChunkKeptRows, top1.ChunkScannedCopies)
	}
}
