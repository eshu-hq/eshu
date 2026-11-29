// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// Budgeted keyed scope expansion proofs (#11836, T1-T3). A keyed tick expands
// its admitted scope pairs oldest first, one pair per statement from the
// supports plain identifier columns, and stops admitting once the pairs it
// expanded hold ChunkMaxScopeRows supports rows. The first pair is always
// admitted and a pair is never split. A pair it did not expand keeps its
// dirty-log row (seq and dirty_version unchanged), the watermark stays under
// it, and the tick reports Bounded.

// scopeBudgetMark is one queued scope mark of the dirty log.
type scopeBudgetMark struct {
	seq, version      int64
	scope, generation string
	captured          time.Time
}

// scopeBudgetMarks reads the queued scope marks oldest first, the order the
// tick admits and expands them.
func scopeBudgetMarks(h *keyedHarness) []scopeBudgetMark {
	h.t.Helper()
	rows, err := h.db.QueryContext(h.ctx, `SELECT seq, dirty_version, scope_id, generation_id, captured_at
FROM supply_chain_impact_winners_dirty_log WHERE kind = 'scope' ORDER BY captured_at, seq`)
	if err != nil {
		h.t.Fatalf("read scope marks: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var marks []scopeBudgetMark
	for rows.Next() {
		var m scopeBudgetMark
		if err := rows.Scan(&m.seq, &m.version, &m.scope, &m.generation, &m.captured); err != nil {
			h.t.Fatalf("scan scope mark: %v", err)
		}
		m.captured = m.captured.UTC()
		marks = append(marks, m)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read scope marks: %v", err)
	}
	return marks
}

// scopeBudgetPairRows counts the supports rows one scope pair holds.
func scopeBudgetPairRows(h *keyedHarness, m scopeBudgetMark) int64 {
	h.t.Helper()
	return int64(h.count(`SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id = $1 AND generation_id = $2`,
		m.scope, m.generation))
}

// scopeBudgetCollapse folds every staged row into the dirty log so the proof
// can read the seq and dirty_version the tick must leave untouched.
func scopeBudgetCollapse(h *keyedHarness) {
	h.t.Helper()
	if err := postgres.CollapseWinnersStagingForTest(h.ctx, h.db, 1<<30); err != nil {
		h.t.Fatalf("collapse staging: %v", err)
	}
	if n := h.stagingDepth(); n != 0 {
		h.t.Fatalf("staging depth after the collapse = %d, want 0", n)
	}
}

// scopeBudgetStage stages one scope mark for (scope, generation), the row
// shape the activation trigger writes.
func scopeBudgetStage(h *keyedHarness, scope, generation string) {
	h.t.Helper()
	h.exec(`INSERT INTO supply_chain_impact_winners_dirty_staging (kind, source, scope_id, generation_id)
VALUES ('scope', 'activation', $1, $2)`, scope, generation)
}

// scopeBudgetRequireUnder fails unless the committed watermark is below the
// oldest queued scope mark.
func scopeBudgetRequireUnder(h *keyedHarness, label string, oldest scopeBudgetMark) {
	h.t.Helper()
	if wm := chunkedWatermark(h); !wm.Before(oldest.captured) {
		h.t.Fatalf("%s: watermark %s is not under the oldest deferred scope mark %s",
			label, wm.Format(time.RFC3339Nano), oldest.captured.Format(time.RFC3339Nano))
	}
}

// TestSupplyChainImpactWinnersResweepScopeBudgetBoundsTheExpansionLive is T1:
// twelve scope pairs of four supports rows each and a ten-row budget. One
// tick expands the oldest pairs until the sum reaches the budget, so it reads
// at most the budget plus the largest admitted pair, and every later mark
// keeps its seq and dirty_version with the watermark under it.
func TestSupplyChainImpactWinnersResweepScopeBudgetBoundsTheExpansionLive(t *testing.T) {
	h := newKeyedHarness(t, "#11836 scope budget bound proof")
	const budget, triples = 10, 4
	var scopes, prefixes []string
	var sizes []int
	for i := range 6 {
		scopes = append(scopes, fmt.Sprintf("vuln-intel://11836-bound/s%d", i))
		prefixes = append(prefixes, fmt.Sprintf("sb%d", i))
		sizes = append(sizes, triples)
	}
	scopeRemainderBase(h, scopes, prefixes, sizes)
	for i, scope := range scopes {
		scopeRemainderScope(h, scope, prefixes[i], triples)
	}
	scopeBudgetCollapse(h)
	before := scopeBudgetMarks(h)
	if len(before) != 2*len(scopes) {
		t.Fatalf("queued scope marks = %d, want %d (old and new generation per activation)", len(before), 2*len(scopes))
	}
	var sum, largest int64
	expanded := 0
	for i, m := range before {
		if i > 0 && sum >= budget {
			break
		}
		n := scopeBudgetPairRows(h, m)
		sum += n
		largest = max(largest, n)
		expanded++
	}

	h.store.ChunkMaxScopeRows = budget
	result := chunkedTick(h)
	if result.ScopePairsExpanded != int64(expanded) || result.ScopePairsDeferred != int64(len(before)-expanded) ||
		result.ScopeRowsExpanded != sum {
		t.Fatalf("tick expanded %d pairs (%d rows) and deferred %d, want %d pairs (%d rows) and %d deferred",
			result.ScopePairsExpanded, result.ScopeRowsExpanded, result.ScopePairsDeferred, expanded, sum, len(before)-expanded)
	}
	if result.ScopeRowsExpanded > budget+largest {
		t.Fatalf("tick expanded %d supports rows, over the budget %d plus the largest admitted pair %d",
			result.ScopeRowsExpanded, budget, largest)
	}
	if !result.Bounded {
		t.Fatalf("a tick that deferred scope pairs reported Bounded=false (%+v)", result)
	}
	after := scopeBudgetMarks(h)
	if !slices.Equal(after, before[expanded:]) {
		t.Fatalf("queued scope marks after the tick:\n got %+v\nwant %+v (the deferred pairs, seq and dirty_version unchanged)",
			after, before[expanded:])
	}
	scopeBudgetRequireUnder(h, "bounded tick", after[0])
}

// TestSupplyChainImpactWinnersResweepScopeBudgetKeepsDeferredEmptyPairsLive
// is T2: the oldest pair alone is over the budget, then a non-empty pair,
// then a pair with no supports at all. One tick expands only the oldest; the
// other two marks stay queued. Without the deferred split (B2) the empty and
// the unexpanded pair both look fully applied to the settle predicate (they
// have no expansion rows) and the drain deletes them.
func TestSupplyChainImpactWinnersResweepScopeBudgetKeepsDeferredEmptyPairsLive(t *testing.T) {
	h := newKeyedHarness(t, "#11836 deferred empty pair proof")
	const (
		scopeA = "vuln-intel://11836-empty/a"
		scopeB = "vuln-intel://11836-empty/b"
		scopeC = "vuln-intel://11836-empty/c"
	)
	scopeRemainderBase(h, []string{scopeA, scopeB}, []string{"ea", "eb"}, []int{6, 3})
	h.seedScope(scopeC, scopeC+"/g1")
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log`)
	h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging`)
	for _, scope := range []string{scopeA, scopeB, scopeC} {
		scopeBudgetStage(h, scope, scope+"/g1")
		time.Sleep(2 * time.Millisecond)
	}
	scopeBudgetCollapse(h)
	before := scopeBudgetMarks(h)
	if len(before) != 3 || before[0].scope != scopeA || before[1].scope != scopeB || before[2].scope != scopeC {
		t.Fatalf("queued scope marks = %+v, want a, b, c oldest first", before)
	}
	if n := scopeBudgetPairRows(h, before[2]); n != 0 {
		t.Fatalf("pair c holds %d supports rows, want an empty pair", n)
	}

	h.store.ChunkMaxScopeRows = 5
	result := chunkedTick(h)
	if result.ScopePairsExpanded != 1 || result.ScopePairsDeferred != 2 || result.ScopeRowsExpanded != 6 {
		t.Fatalf("tick expanded %d pairs (%d rows), deferred %d; want the over-budget oldest pair alone (6 rows) and 2 deferred",
			result.ScopePairsExpanded, result.ScopeRowsExpanded, result.ScopePairsDeferred)
	}
	after := scopeBudgetMarks(h)
	if !slices.Equal(after, before[1:]) {
		t.Fatalf("queued scope marks after the tick:\n got %+v\nwant %+v (b and c still queued, unchanged)", after, before[1:])
	}
	if !result.Bounded {
		t.Fatalf("a tick that deferred scope pairs reported Bounded=false (%+v)", result)
	}
	scopeBudgetRequireUnder(h, "deferred empty pair", after[0])
}

// scopeBudgetSharedKey is the canonical key two scopes hold one copy of each,
// so its stored source_count is 2 until one copy leaves the active set.
const scopeBudgetSharedPackage = "pkg:npm/11836-shared"

// TestSupplyChainImpactWinnersResweepScopeBudgetDrainsToParityLive is T3:
// at every budget the keyed ticks drain the log to empty and the stored
// winners equal the shipped full select over the supports, EXCEPT ALL both
// ways. One activation supersedes the generation that holds one copy of a
// two-copy key, so the expansion of that superseded pair must recompute the
// key and drop its source_count to 1: skipping superseded generations would
// leave it at 2.
func TestSupplyChainImpactWinnersResweepScopeBudgetDrainsToParityLive(t *testing.T) {
	for _, budget := range []int{1, 7, 50, 1000, 0, 1 << 40} {
		t.Run(fmt.Sprintf("budget_%d", budget), func(t *testing.T) {
			h := newKeyedHarness(t, "#11836 scope budget drain parity proof")
			scopes := []string{"vuln-intel://11836-drain/s0", "vuln-intel://11836-drain/s1", "vuln-intel://11836-drain/s2"}
			prefixes := []string{"dr0", "dr1", "dr2"}
			const sharedA, sharedB = "vuln-intel://11836-drain/shared-a", "vuln-intel://11836-drain/shared-b"
			for _, scope := range []string{sharedA, sharedB} {
				h.seedScope(scope, scope+"/g1")
				h.write(scope, scope+"/g1", keyedFinding("CVE-2026-11836", scopeBudgetSharedPackage, 50))
			}
			scopeRemainderBase(h, scopes, prefixes, []int{3, 5, 2})
			if n := h.count(`SELECT source_count FROM supply_chain_impact_canonical_winners WHERE package_id = $1`, scopeBudgetSharedPackage); n != 2 {
				t.Fatalf("shared key source_count before the activation = %d, want 2", n)
			}
			for i, scope := range scopes {
				scopeRemainderScope(h, scope, prefixes[i], []int{3, 5, 2}[i])
			}
			h.addGeneration(sharedA, sharedA+"/g2", "pending")
			h.write(sharedA, sharedA+"/g2", keyedFinding("CVE-2026-11837", "pkg:npm/11836-other", 10))
			h.exec(`DELETE FROM supply_chain_impact_winners_dirty_log WHERE kind = 'fact'`)
			h.exec(`DELETE FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact'`)
			h.activate(sharedA, sharedA+"/g1", sharedA+"/g2")

			h.store.ChunkMaxScopeRows = budget
			var deferred int64
			for tick := 0; h.pendingDepth() > 0; tick++ {
				if tick == 400 {
					t.Fatalf("budget %d: the log did not drain in 400 ticks (pending %d)", budget, h.pendingDepth())
				}
				r := chunkedTick(h)
				deferred = max(deferred, r.ScopePairsDeferred)
			}
			if budget == 1 && deferred == 0 {
				t.Fatal("budget 1: no tick deferred a scope pair, so the budget did not bind")
			}
			label := fmt.Sprintf("budget %d", budget)
			if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, label); f != 0 || r != 0 || stored != oracle {
				t.Fatalf("%s: supports-minus-stored=%d stored-minus-supports=%d stored=%d oracle=%d, want 0/0",
					label, f, r, stored, oracle)
			}
			if n := h.count(`SELECT source_count FROM supply_chain_impact_canonical_winners WHERE package_id = $1`, scopeBudgetSharedPackage); n != 1 {
				t.Fatalf("%s: shared key source_count after the drain = %d, want 1 (the superseded copy left)", label, n)
			}
		})
	}
}
