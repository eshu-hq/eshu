// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestStaleGate11234NoPerScopeLoopLive is the #11234 plan-shape pin on the
// QA shape (12,236 active scopes, 13,366 older generations, 10,000 live
// reducer rows), with no stale row and with 200, on the claim-benchmark
// schema (fast guard) and on the full bootstrap schema (production index
// set): in the shipped gate chain, derived from the constants, index loops
// on fact_work_items and scope_generations stay within the non-active row
// count plus a constant, and no nested loop rescans a CTE or table
// thousands of times, with hash and merge joins on and off. Before #11234
// the planner's 1-row estimate for claim_active_generations drove a nested
// loop with 12,236 and 13,366 index loops (QA replica and primary,
// 2026-11-22); on the full schema the frozen pre-#11234 chain must still
// breach the pin in the same run (the RED half). Buffers, time and the
// ingestion_scopes probes are logged, not pinned.
func TestStaleGate11234NoPerScopeLoopLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	for _, full := range []bool{false, true} {
		for _, staleRows := range []int{0, 200} {
			t.Run(fmt.Sprintf("full=%v/stale=%d", full, staleRows), func(t *testing.T) {
				sqlConn, conn := openStaleGate11234Live(ctx, t, fmt.Sprintf("pin%d", staleRows), full)
				shape := staleGate11234QAShape()
				shape.staleRows = staleRows
				seedStaleGate11234(ctx, t, conn, shape)
				bound := staleGate11234NonActiveRows(ctx, t, sqlConn) + staleGate11234LoopSlack
				for _, v := range staleGate11234PinViolations(ctx, t, sqlConn, "shipped", staleGate11234ChainCut(), bound) {
					t.Error(v)
				}
				if !full {
					return
				}
				pre := staleGate11234SwapGate(t, staleGate11234ChainCut(), staleGate11234PreGate(t))
				if len(staleGate11234PinViolations(ctx, t, sqlConn, "pre-11234", pre, bound)) == 0 {
					t.Error("the frozen pre-#11234 chain no longer breaches the pin: the pin cannot tell the fix from the bug")
				}
			})
		}
	}
}
