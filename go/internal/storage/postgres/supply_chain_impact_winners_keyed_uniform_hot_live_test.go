// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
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

// TestSupplyChainImpactWinnersResweepUniformHotDrainLive is the #11867
// failing-first acceptance test: a binding uniform-hot front plus sustained
// churn inflow must drain to zero. On current defaults the tick admits
// budget/scannedPerIdent idents per tick while the inflow re-dirties at
// least that many, so the depth stays flat and this test FAILS. Any lever
// that raises admitted idents per tick (live-generation probe prune,
// budget, or a cheaper probe) turns it GREEN.
func TestSupplyChainImpactWinnersResweepUniformHotDrainLive(t *testing.T) {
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
	// Pre-fill gate pinned: the key-presence marker is absent on the
	// disposable database, so both ticks must run the shipped fallback text.
	// TOP-1 must never run on unfilled rows (arbiter decision 3).
	for name, tick := range map[string]struct {
		variant   string
		truncated string
	}{
		"tick1": {first.ProbeVariant, first.ChunkTruncatedBy},
		"tick2": {second.ProbeVariant, second.ChunkTruncatedBy},
	} {
		if tick.variant != supplychaincore.WinnersProbeVariantFallback {
			t.Errorf("%s probe variant = %q, want %q (marker absent: TOP-1 must never run on unfilled rows)", name, tick.variant, supplychaincore.WinnersProbeVariantFallback)
		}
		if tick.truncated != supplychaincore.WinnersChunkTruncatedByScannedCopies {
			t.Errorf("%s truncated by = %q, want %q (the binding fixture must stop at the scanned-copies budget)", name, tick.truncated, supplychaincore.WinnersChunkTruncatedByScannedCopies)
		}
	}
	// Physical rate, not metered scanned: wall per admitted identifier is the
	// local proxy for the per-copy cost the budget-vs-guard co-design fits.
	// A metering-only scanned reduction leaves this flat, so it can never
	// satisfy the acceptance below (Decision-6 negative leg).
	firstPerAdmitted := firstWall.Seconds() / float64(max(first.ChunkIdentifiers, 1))
	secondPerAdmitted := secondWall.Seconds() / float64(max(second.ChunkIdentifiers, 1))
	t.Logf("drain rate: tick1 wall/admitted=%.3fs tick2 wall/admitted=%.3fs", firstPerAdmitted, secondPerAdmitted)
	if got := h.dirtyDepth(); got != 0 {
		t.Errorf("RED (#11867): dirty depth after drain+inflow cycle = %d, want 0: admission matches inflow, no headroom", got)
	}
	if !uniformHotLeverAccepts(first.ChunkIdentifiers, second.ChunkIdentifiers, firstPerAdmitted, secondPerAdmitted) {
		t.Errorf("RED (#11867): no physical lever this cycle: admitted %d->%d, wall/admitted %.3fs->%.3fs (need admitted up AND physical cost per admitted down; a metered scanned cut alone stays RED per Decision-6)",
			first.ChunkIdentifiers, second.ChunkIdentifiers, firstPerAdmitted, secondPerAdmitted)
	}
}

// uniformHotLeverAccepts reports whether a before/after tick pair proves a
// real drain lever: admission per tick rose AND a physical per-admitted cost
// fell. The cost must be a physical rate — shared buffers or wall per
// admitted identifier — never metered scanned copies. Decision-6 is the
// negative shape this encodes: a ~9x metered scanned cut (225->25) with flat
// admission and flat buffers (73->71 fallback, 23->23 TOP-1, issue record)
// must stay RED, so accounting-only shaping can never flip it.
func uniformHotLeverAccepts(admittedBefore, admittedAfter int64, costPerAdmittedBefore, costPerAdmittedAfter float64) bool {
	if admittedBefore <= 0 || admittedAfter <= 0 {
		return false
	}
	if costPerAdmittedBefore <= 0 || costPerAdmittedAfter <= 0 {
		return false
	}
	return admittedAfter > admittedBefore && costPerAdmittedAfter < costPerAdmittedBefore
}

// TestSupplyChainImpactWinnersResweepUniformHotMeteringOnlyStaysRedLive is
// the Decision-6 negative leg: it feeds the recorded live-generation-prune
// numbers (metered scanned 225->25 per ident, buffers ~flat, admission flat
// at the 10k budget) into the drain acceptance predicate and requires RED,
// plus the degenerate-input and real-lever calibration rows. Hermetic on
// purpose: the prune it encodes was rejected as a drain fix, so no live
// re-run of it may green anything.
func TestSupplyChainImpactWinnersResweepUniformHotMeteringOnlyStaysRedLive(t *testing.T) {
	t.Parallel()
	// Decision-6 issue-record numbers: the prune cut metered scanned copies
	// 225->25 per identifier while shared buffers per admitted identifier
	// barely moved and admission stayed flat — accounting only, must stay RED.
	if uniformHotLeverAccepts(45, 45, 73.0/45, 71.0/45) {
		t.Error("metering-only cut accepted on the fallback arm (45->45 admitted, buffers 73->71): Decision-6 must stay RED")
	}
	if uniformHotLeverAccepts(45, 45, 23.0/45, 23.0/45) {
		t.Error("metering-only cut accepted on the TOP-1 arm (45->45 admitted, buffers 23->23): Decision-6 must stay RED")
	}
	// Degenerate inputs never accept.
	for name, tc := range map[string][4]float64{
		"zero baseline admission":  {0, 45, 2, 1},
		"zero current admission":   {45, 0, 2, 1},
		"zero baseline cost":       {45, 90, 0, 1},
		"zero current cost":        {45, 90, 2, 0},
		"negative baseline cost":   {45, 90, -2, 1},
		"admission flat cost down": {45, 45, 2, 1},
		"admission up cost flat":   {45, 90, 1, 1},
		"admission down cost down": {90, 45, 2, 1},
	} {
		if uniformHotLeverAccepts(int64(tc[0]), int64(tc[1]), tc[2], tc[3]) {
			t.Errorf("%s accepted: admitted %v->%v cost %v->%v must stay RED", name, tc[0], tc[1], tc[2], tc[3])
		}
	}
	// A real lever — admission rises AND physical cost per admitted falls —
	// accepts: the shape the fill-completion plus budget co-design must show.
	if !uniformHotLeverAccepts(45, 135, 200.0, 100.0) {
		t.Error("real lever rejected: admitted 45->135 with cost/admitted 200->100 must accept")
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

// TestSupplyChainImpactWinnersResweepUniformHotShimACostLive is Shim A (local
// leg): three budgeted ticks over one uniform-hot density give the
// wall = F + c*scanned fit the budget-vs-guard decision rule needs. It
// asserts the fit inputs are sane (binding ticks, positive slope) and logs
// the series; the verdict (budget is/is not the lever) is computed from the
// logged numbers, not asserted here.
func TestSupplyChainImpactWinnersResweepUniformHotShimACostLive(t *testing.T) {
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

// TestSupplyChainImpactWinnersResweepUniformHotProbeABLive is Shim B
// (local leg): the same density runs once under the pre-marker fallback
// and once under the marker-gated TOP-1 text, proving which text ran via
// the tick's ProbeVariant and logging both walls for the A/B.
func TestSupplyChainImpactWinnersResweepUniformHotProbeABLive(t *testing.T) {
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
	// Buffers leg (arbiter decision 2a): wall alone cannot distinguish a
	// cheaper probe from a faster disk, so each budgeted probe text runs once
	// under EXPLAIN (ANALYZE, BUFFERS) over one staged uniform-hot
	// identifier at the same 225-copy density the ticks above admitted. The
	// pair reports physical shared buffers; the EXCEPT both ways proves both
	// texts probe the same copies. Lab numbers are reported, not pinned as
	// acceptance: the decision-grade comparison is the post-fill QA
	// before/after tick pair, not this leg.
	buffers := measureUniformHotProbeBuffers(t, h)
	t.Logf("shimB buffers: fallback=%d top1=%d shared buffers per staged identifier (%.1fx), rows fallback=%d top1=%d",
		buffers.fallback, buffers.top1,
		float64(buffers.fallback)/float64(max(buffers.top1, 1)),
		buffers.fallbackRows, buffers.top1Rows)
	if buffers.fallback <= 0 || buffers.top1 <= 0 {
		t.Errorf("shimB buffers: fallback=%d top1=%d, want both positive (an empty probe would report ~zero and vacate the leg)", buffers.fallback, buffers.top1)
	}
	if buffers.fallbackRows != uniformHotScannedPerIdent || buffers.top1Rows != uniformHotScannedPerIdent {
		t.Errorf("shimB buffers: probed rows fallback=%d top1=%d, want %d each (the leg must run at the QA density the ticks admitted)",
			buffers.fallbackRows, buffers.top1Rows, uniformHotScannedPerIdent)
	}
}

// uniformHotProbeBuffersAB holds one EXPLAIN (ANALYZE, BUFFERS) shared-buffer
// total per budgeted probe text over the same staged uniform-hot identifier,
// with the rows each probe insert staged.
type uniformHotProbeBuffersAB struct {
	fallback, top1         int64
	fallbackRows, top1Rows int
}

// measureUniformHotProbeBuffers runs both budgeted probe texts over one
// staged uniform-hot identifier in a single rolled-back transaction, so the
// EXCEPT both ways compares the two fact sets over the same snapshot. The
// staged identifier comes from the seeded front: the probes must read the
// fixture density, not a hand-built tuple. The seeded front is unchanged
// afterwards.
func measureUniformHotProbeBuffers(t *testing.T, h *keyedHarness) uniformHotProbeBuffersAB {
	t.Helper()
	var out uniformHotProbeBuffersAB
	// A fresh disposable database has no planner statistics while production
	// carries them through autovacuum: analyze the probe's row source first,
	// mirroring the streaming buffer proof, so the explained plans are the
	// planned shape, not the missing-statistics shape.
	h.exec(`VACUUM (ANALYZE) supply_chain_impact_finding_supports`)
	conn, err := h.db.Conn(h.ctx)
	if err != nil {
		t.Fatalf("open probe connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	var tx *sql.Tx
	if tx, err = conn.BeginTx(h.ctx, nil); err != nil {
		t.Fatalf("begin probe transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for name, stmt := range map[string]string{
		"batch idents":    postgres.CreateWinnersKeyedBatchIdentsSQLForTest,
		"fallback narrow": postgres.CreateWinnersKeyedNarrowSQLForTest,
		"top1 narrow":     postgres.CreateWinnersKeyedTop1NarrowSQLForTest,
	} {
		if _, err := tx.ExecContext(h.ctx, stmt); err != nil {
			t.Fatalf("create %s temp table: %v", name, err)
		}
	}
	// The c0 expression is the probe's own five-tuple shape (package,
	// repository, digest, c0, advisory).
	if _, err := tx.ExecContext(h.ctx, `INSERT INTO `+postgres.WinnersKeyedBatchIdentsTableForTest+`
SELECT package_id, repository_id, subject_digest,
  COALESCE(NULLIF(cve_id, ''), NULLIF(advisory_id, ''), ''), advisory_id
FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'vuln-intel://uniform-hot/ab/%' LIMIT 1`); err != nil {
		t.Fatalf("stage uniform-hot identifier: %v", err)
	}
	// EXPLAIN ANALYZE executes each insert into its own narrow table; both
	// read the same staged identifier row.
	out.fallback = streamExplainSharedBuffers(t, h, tx, postgres.WinnersKeyedBatchFallbackInsertSQLForTest)
	out.top1 = streamExplainSharedBuffers(t, h, tx, postgres.WinnersKeyedBatchTop1InsertSQLForTest)
	for name, tc := range map[string]struct {
		table string
		rows  *int
	}{
		"fallback": {postgres.WinnersKeyedNarrowTableForTest, &out.fallbackRows},
		"top1":     {postgres.WinnersKeyedTop1NarrowTableForTest, &out.top1Rows},
	} {
		if err := tx.QueryRowContext(h.ctx, `SELECT count(*) FROM `+tc.table).Scan(tc.rows); err != nil {
			t.Fatalf("count %s probed rows: %v", name, err)
		}
	}
	// Set parity: both texts must probe the same copies (the tick-level parity
	// above compares counts; this compares the copy sets).
	for name, q := range map[string]string{
		"fallback-only": `SELECT count(*) FROM (SELECT fact_id FROM ` + postgres.WinnersKeyedNarrowTableForTest +
			` EXCEPT SELECT fact_id FROM ` + postgres.WinnersKeyedTop1NarrowTableForTest + `) AS d`,
		"top1-only": `SELECT count(*) FROM (SELECT fact_id FROM ` + postgres.WinnersKeyedTop1NarrowTableForTest +
			` EXCEPT SELECT fact_id FROM ` + postgres.WinnersKeyedNarrowTableForTest + `) AS d`,
	} {
		var n int
		if err := tx.QueryRowContext(h.ctx, q).Scan(&n); err != nil {
			t.Fatalf("except %s: %v", name, err)
		}
		if n != 0 {
			t.Errorf("shimB buffers: EXCEPT %s = %d, want 0 (both probe texts must reach the same copies)", name, n)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback probe transaction: %v", err)
	}
	return out
}
