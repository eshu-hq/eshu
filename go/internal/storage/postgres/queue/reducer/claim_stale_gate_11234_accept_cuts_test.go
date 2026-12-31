// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"strings"
	"testing"
)

// staleGate11234CutsDoEqualWork reports whether both acceptance cuts end in
// staleGate11234FairTail, so each executes the shared active_reducer_work scan
// the real claim's base CTE runs. The shipped gate reads that scan and the
// frozen pre-#11234 gate does not; the fair tail reads it for both.
func staleGate11234CutsDoEqualWork(shipped, pre string) bool {
	return strings.HasSuffix(shipped, staleGate11234FairTail) && strings.HasSuffix(pre, staleGate11234FairTail)
}

// TestStaleGate11234AcceptanceCutsDoEqualWork pins the acceptance matrix's
// comparison: both cuts must execute the same shared active scan, or the
// strict time bar in TestStaleGate11234AcceptanceLive compares unequal work
// (the pre cut would skip a scan the shipped cut pays for). The seeded
// mutation is the unfair pair the matrix used before: raw cuts with the base
// tail, which the check must reject.
func TestStaleGate11234AcceptanceCutsDoEqualWork(t *testing.T) {
	t.Parallel()

	rawPre := staleGate11234SwapGate(t, staleGate11234ChainCut(), staleGate11234PreGate(t))
	rawShipped := staleGate11234ChainCut()
	if staleGate11234CutsDoEqualWork(rawShipped, rawPre) {
		t.Fatal("equal-work check accepted the raw cuts; it cannot see the unfair comparison it exists to catch")
	}
	if staleGate11234CutsDoEqualWork(staleGate11234FairCut(t, rawShipped), rawPre) {
		t.Fatal("equal-work check accepted a fair shipped cut paired with a raw pre cut")
	}

	shipped := staleGate11234FairCut(t, rawShipped)
	pre := staleGate11234FairCut(t, rawPre)
	if !staleGate11234CutsDoEqualWork(shipped, pre) {
		t.Fatal("acceptance cuts do not end in the shared active_reducer_work read")
	}
	// The tail is the only difference from the raw cuts, so the gate text and
	// every CTE ahead of it are unchanged.
	if strings.TrimSuffix(shipped, staleGate11234FairTail) != strings.TrimSuffix(rawShipped, staleGate11234CutTail) ||
		strings.TrimSuffix(pre, staleGate11234FairTail) != strings.TrimSuffix(rawPre, staleGate11234CutTail) {
		t.Fatal("fair cut changed text ahead of the tail")
	}
}
