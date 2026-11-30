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
// Two green legs share the seeder (both enrolled in the reducer-contention
// gate via the WinnersResweep alternation):
//   - UniformHotShimACostLive is Shim A (local leg): three budgeted ticks
//     over one density log the tick wall series the budget-vs-guard
//     decision rule fits as wall = F + c*scanned. The series is LOGGED,
//     not gated: wall timing is machine-dependent, so no slope assertion
//     rides it; each tick's scanned-copies truncation IS asserted.
//   - UniformHotProbeABLive is Shim B (local leg): fallback vs
//     marker-gated TOP-1 tick wall on the same density, with the variant
//     read back from the tick result, plus a per-identifier EXPLAIN
//     (ANALYZE, BUFFERS) pair reported, not pinned.
//
// The drain acceptance lives in
// supply_chain_impact_winners_keyed_uniform_hot_drain_live_test.go, held
// OUT of must-pass enrollment (RED by design until the lever lands), and
// the lever predicate's hermetic proof lives in
// supply_chain_impact_winners_keyed_uniform_hot_lever_test.go.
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
	uniformHotBumpAt(h, prefix, keys, 1000)
}

// uniformHotBumpAt re-marks every identifier of a seeded front using
// priorityBase+i so successive churn waves actually change stored priority
// past the writer's unchanged-row skip guard.
func uniformHotBumpAt(h *keyedHarness, prefix string, keys, priorityBase int) {
	h.t.Helper()
	for j := 0; j < keys; j++ {
		cve := fmt.Sprintf("CVE-2026-HOT-%s-%03d", prefix, j)
		pkg := fmt.Sprintf("pkg:npm/hot-%s-%03d", prefix, j)
		for i := 0; i < uniformHotScopesPerHot; i++ {
			scope := fmt.Sprintf("vuln-intel://uniform-hot/%s/%03d/%03d", prefix, j, i)
			live := fmt.Sprintf("%s/g%d", scope, uniformHotLiveGen)
			h.write(scope, live, keyedFinding(cve, pkg, priorityBase+i))
		}
	}
}

// uniformHotTickAt runs one keyed tick at the given scanned-copies budget
// and reports the tick result with its wall time. Every Shim A tick must
// stop at the scanned-copies budget (binding fixture), so the caller
// asserts the truncation the tick reports.
func uniformHotTickAt(h *keyedHarness, budget int) (wall time.Duration, tick supplychaincore.SupplyChainImpactWinnersResweep) {
	h.t.Helper()
	h.store.ChunkMaxScannedCopies = budget
	start := time.Now()
	tick = chunkedTick(h)
	return time.Since(start), tick
}

// TestSupplyChainImpactWinnersResweepUniformHotShimACostLive is Shim A (local
// leg): three budgeted ticks over one uniform-hot density log the
// wall = F + c*scanned series the budget-vs-guard decision rule fits. The
// series is LOGGED, not gated — wall timing is machine-dependent, so the
// slope verdict is computed from the logged numbers at lever time, never
// asserted here. Each tick's scanned-copies truncation IS asserted: the leg
// only means what it says when every tick stops at the scanned budget.
func TestSupplyChainImpactWinnersResweepUniformHotShimACostLive(t *testing.T) {
	h := newKeyedHarness(t, "#11867 Shim A tick-cost curve")
	seedStart := time.Now()
	seedUniformHotFront(h, "cost", 56)
	t.Logf("shimA: seeded 56 idents (12600 scanned) in %.1fs", time.Since(seedStart).Seconds())
	// Budgets keep every tick binding (9/18/27 idents of 56, 225
	// scanned/ident): 2025+4050+6075 = 12150 of 12600 seeded. Larger
	// budgets are projections from the fit, not measured points: seeding
	// 20k+ scanned at >=200 copies/ident exceeds the live-test time box.
	for _, budget := range []int{2000, 4000, 6000} {
		wall, tick := uniformHotTickAt(h, budget)
		t.Logf("shimA: budget=%d admitted=%d scanned=%d kept=%d wall=%.2fs perCopy=%.3fms truncated=%s",
			budget, tick.ChunkIdentifiers, tick.ChunkScannedCopies, tick.ChunkKeptRows, wall.Seconds(),
			float64(wall.Microseconds())/float64(max(tick.ChunkScannedCopies, 1))/1000.0,
			tick.ChunkTruncatedBy)
		if tick.ChunkIdentifiers == 0 || tick.ChunkScannedCopies == 0 {
			t.Errorf("shimA: budget=%d admitted nothing (admitted=%d scanned=%d)", budget, tick.ChunkIdentifiers, tick.ChunkScannedCopies)
		}
		if tick.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedCopies {
			t.Errorf("shimA: budget=%d truncated by = %q, want %q (every leg tick must stop at the scanned-copies budget)",
				budget, tick.ChunkTruncatedBy, supplychaincore.WinnersChunkTruncatedByScannedCopies)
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
	seedStart := time.Now()
	seedUniformHotFront(h, "ab", 24)
	t.Logf("shimB: seeded 24 idents (5400 scanned) in %.1fs", time.Since(seedStart).Seconds())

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
	if fallback.ProbeVariant != supplychaincore.WinnersProbeVariantFallback {
		t.Errorf("shimB: first tick variant = %q, want %q (marker absent)", fallback.ProbeVariant, supplychaincore.WinnersProbeVariantFallback)
	}
	if top1.ProbeVariant != supplychaincore.WinnersProbeVariantTop1 {
		t.Errorf("shimB: second tick variant = %q, want %q (marker complete)", top1.ProbeVariant, supplychaincore.WinnersProbeVariantTop1)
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
