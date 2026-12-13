// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"testing"
)

// ledgerBaseEnv names the git revision (for example the merge-base with
// origin/main) the pending ledger must only shrink against. It is the same
// variable the HTTP gate reads.
const ledgerBaseEnv = "ESHU_PAGINATION_LEDGER_BASE"

// pendingLedgerRepoPath is the ledger's path from the repository root.
const pendingLedgerRepoPath = "go/internal/mcp/conformance/" + pendingToolsFile

// ledgerGrowth returns one message per new row or new facet in head that
// base does not hold. A nil base is the landing case.
func ledgerGrowth(base, head map[string][]string) []string {
	if base == nil {
		return nil
	}
	var out []string
	for key, facets := range head {
		before, ok := base[key]
		if !ok {
			out = append(out, fmt.Sprintf("%s: new pending row; the ledger only shrinks", key))
			continue
		}
		for _, facet := range facets {
			if !slices.Contains(before, facet) {
				out = append(out, fmt.Sprintf("%s: new pending facet %s; the ledger only shrinks", key, facet))
			}
		}
	}
	sort.Strings(out)
	return out
}

func TestLedgerGrowthRejectsNewRowsAndFacets(t *testing.T) {
	t.Parallel()

	base := map[string][]string{"tool_a": {facetLimitMinimumAbsent}}
	if got := ledgerGrowth(base, map[string][]string{}); len(got) != 0 {
		t.Fatalf("deleting a row reported growth: %v", got)
	}
	if got := ledgerGrowth(base, map[string][]string{"tool_b": {facetContinuationAbsent}}); len(got) != 1 {
		t.Fatalf("new row growth = %v, want one message", got)
	}
	if got := ledgerGrowth(base, map[string][]string{"tool_a": {facetContinuationAbsent, facetLimitMinimumAbsent}}); len(got) != 1 {
		t.Fatalf("new facet growth = %v, want one message", got)
	}
	if got := ledgerGrowth(nil, base); len(got) != 0 {
		t.Fatalf("landing case reported growth: %v", got)
	}
}

// TestPendingToolLedgerOnlyShrinksAgainstBase compares the working ledger with
// the one at $ESHU_PAGINATION_LEDGER_BASE.
func TestPendingToolLedgerOnlyShrinksAgainstBase(t *testing.T) {
	base := os.Getenv(ledgerBaseEnv)
	if base == "" {
		t.Skipf("%s is unset; set it to the merge-base with origin/main to enforce shrink-only", ledgerBaseEnv)
	}
	head := loadToolLedgers(t).pending
	raw, err := exec.Command("git", "show", base+":"+pendingLedgerRepoPath).Output()
	var baseLedger map[string][]string
	if err == nil {
		if err := json.Unmarshal(raw, &baseLedger); err != nil {
			t.Fatalf("decode %s at %s: %v", pendingLedgerRepoPath, base, err)
		}
	} else if exec.Command("git", "cat-file", "-e", base+"^{commit}").Run() != nil {
		t.Fatalf("%s=%q is not a commit in this checkout: %v", ledgerBaseEnv, base, err)
	}
	for _, growth := range ledgerGrowth(baseLedger, head) {
		t.Error(growth)
	}
}
