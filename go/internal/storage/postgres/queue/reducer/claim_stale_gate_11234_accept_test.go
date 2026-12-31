// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// staleGate11234Runs is the number of measured runs per cell
// (arbiter-11234-accept decision 3: six runs, minimum time).
const staleGate11234Runs = 6

// staleGate11234FairTail is the acceptance cuts' tail. Beyond the stale count
// it reads active_reducer_work once, as the real claim's base CTE does, so the
// shipped gate (which reads that scan) and the frozen pre-#11234 gate (which
// scans fact_work_items itself and never touches it) pay for the same shared
// work. Without the read the pre cut skips a scan the shipped cut executes,
// and a strict time bar compares unequal work (#13722).
const staleGate11234FairTail = "\nSELECT (SELECT count(*) FROM active_reducer_work) + (SELECT count(*) FROM stale_reducer_candidates WHERE ($1::timestamptz IS NULL OR $1::timestamptz IS NOT NULL))"

// staleGate11234FairCut rewrites a chain cut's tail to staleGate11234FairTail,
// failing unless the cut ends in the base tail exactly once.
func staleGate11234FairCut(t testing.TB, cut string) string {
	t.Helper()
	if n := strings.Count(cut, staleGate11234CutTail); n != 1 || !strings.HasSuffix(cut, staleGate11234CutTail) {
		t.Fatalf("chain cut carries the base tail %d times (suffix=%v), want once at the end", n, strings.HasSuffix(cut, staleGate11234CutTail))
	}
	return strings.TrimSuffix(cut, staleGate11234CutTail) + staleGate11234FairTail
}

// staleGate11234Best runs the chain cut once to warm the cache, then
// staleGate11234Runs times, and returns the minimum execution time and the
// minimum buffers, plus the last plan for the ingestion_scopes figures.
func staleGate11234Best(ctx context.Context, t testing.TB, conn *sql.Conn, query string, domains any) (float64, int64, staleGate11234Plan) {
	t.Helper()
	_ = explainStaleGate11234(ctx, t, conn, nil, query, nil, domains)
	bestMS, bestBuffers := -1.0, int64(-1)
	var last staleGate11234Plan
	for range staleGate11234Runs {
		plan := explainStaleGate11234(ctx, t, conn, nil, query, nil, domains)
		if bestMS < 0 || plan.execMS < bestMS {
			bestMS = plan.execMS
		}
		if bestBuffers < 0 || plan.buffers < bestBuffers {
			bestBuffers = plan.buffers
		}
		last = plan
	}
	return bestMS, bestBuffers, last
}

// TestStaleGate11234AcceptanceLive is the #11234 acceptance matrix on the
// QA-shaped fixture over the full bootstrap schema (arbiter-11234-accept
// decisions 3 and 4): the shipped gate chain against the frozen
// pre-#11234 chain, with fresh ANALYZE and with no statistics, with 0, 200,
// 2,000 and 10,000 stale rows (10,000 with fresh statistics only), and the
// domain filter NULL and set: fourteen cells. The 10,000 cells stand for a
// fleet re-ingest that leaves every pending row of the fixture on a
// superseded generation. Three bars: in every cell the shipped chain takes
// no longer. With fresh statistics (production's state) it reads at most
// one third of the buffers up to 2,000 stale rows, and no more than the
// pre-#11234 text at 10,000, where its fixed per-row lookup narrows the
// gain; the 10,000 cells also hold the pin's loop and rescan bounds. With
// no statistics it reads at most 1.25 times the buffers, because there the
// pre-#11234 text is either catastrophic or cheap in buffers and slow in
// CPU, so time ranks the two texts. Which regime the no-statistics cells hit
// depends on the planner state the bootstrap leaves on the untouched tables
// (the squashed baseline leaves them at reltuples -1, where the pre text is
// cheap; the pre-squash bootstrap left reltuples 1, where it was
// catastrophic), so both cuts end in staleGate11234FairTail and pay for the
// same shared active_reducer_work scan. Figures are logged for the evidence
// note. Operator-gated like the other #11234 live proofs.
func TestStaleGate11234AcceptanceLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Minute)
	defer cancel()
	preCut := staleGate11234FairCut(t, staleGate11234SwapGate(t, staleGate11234ChainCut(), staleGate11234PreGate(t)))
	shippedCut := staleGate11234FairCut(t, staleGate11234ChainCut())
	for _, noStats := range []bool{false, true} {
		for _, staleRows := range []int{0, 200, 2000, 10000} {
			if noStats && staleRows > 2000 {
				// The 10,000 cell is a fresh-statistics cell only: it
				// answers a fleet re-ingest on an analyzed table, and the
				// no-statistics cells already show the residual growth.
				continue
			}
			name := fmt.Sprintf("stats=%v/stale=%d", !noStats, staleRows)
			t.Run(name, func(t *testing.T) {
				sqlConn, conn := openStaleGate11234Live(ctx, t, fmt.Sprintf("acc%d", staleRows), true)
				shape := staleGate11234QAShape()
				shape.staleRows = staleRows
				shape.noStats = noStats
				seedStaleGate11234(ctx, t, conn, shape)
				nonActive := staleGate11234NonActiveRows(ctx, t, sqlConn)
				if nonActive != int64(staleRows) {
					t.Fatalf("%s: seed planted %d non-active pending/retrying rows, want %d", name, nonActive, staleRows)
				}
				for _, domains := range []any{nil, staleGate11234Domains[:2]} {
					preMS, preBuffers, _ := staleGate11234Best(ctx, t, sqlConn, preCut, domains)
					gotMS, gotBuffers, plan := staleGate11234Best(ctx, t, sqlConn, shippedCut, domains)
					t.Logf("%s domains=%v pre: %.1f ms %d buffers; shipped: %.1f ms %d buffers (ingestion_scopes loops=%d buffers=%d, max index loops=%d, max rescans=%d)",
						name, domains != nil, preMS, preBuffers, gotMS, gotBuffers, plan.scopeLoops, plan.scopeBuffers, plan.maxIndexLoops, plan.maxRescanLoops)
					if gotMS > preMS {
						t.Errorf("%s domains=%v: shipped chain %.1f ms > pre-#11234 %.1f ms", name, domains != nil, gotMS, preMS)
					}
					switch {
					case !noStats && staleRows <= 2000 && gotBuffers*3 > preBuffers:
						t.Errorf("%s domains=%v: shipped chain buffers %d > one third of pre-#11234 %d", name, domains != nil, gotBuffers, preBuffers)
					case !noStats && staleRows > 2000 && gotBuffers > preBuffers:
						// Above 2,000 stale rows the gate's fixed per-row
						// lookup narrows the gain, so the bar there is
						// buffers no higher than the pre-#11234 text's.
						t.Errorf("%s domains=%v: shipped chain buffers %d > pre-#11234 %d", name, domains != nil, gotBuffers, preBuffers)
					}
					if staleRows > 2000 && (plan.maxIndexLoops > nonActive+staleGate11234LoopSlack || plan.maxRescanLoops > staleGate11234RescanBound) {
						t.Errorf("%s domains=%v: index loops %d (bound %d), rescans %d (bound %d)", name, domains != nil,
							plan.maxIndexLoops, nonActive+staleGate11234LoopSlack, plan.maxRescanLoops, staleGate11234RescanBound)
					}
					if noStats && gotBuffers*4 > preBuffers*5 {
						t.Errorf("%s domains=%v: shipped chain buffers %d > 1.25x pre-#11234 %d", name, domains != nil, gotBuffers, preBuffers)
					}
				}
			})
		}
	}
}
