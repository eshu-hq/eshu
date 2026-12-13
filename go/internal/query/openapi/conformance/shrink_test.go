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
// origin/main) the pending ledger must only shrink against. CI sets it; when
// it is unset the comparison does not run and the test says so.
const ledgerBaseEnv = "ESHU_PAGINATION_LEDGER_BASE"

// pendingLedgerRepoPath is the ledger's path from the repository root, the
// form git show takes.
const pendingLedgerRepoPath = "go/internal/query/openapi/conformance/" + pendingRoutesFile

// ledgerGrowth returns one message per way head grew past base: a new row or
// a new facet on an existing row. A nil base is the landing case and allows
// any head.
func ledgerGrowth(base, head map[string][]string) []string {
	if base == nil {
		return nil
	}
	var out []string
	for key, facets := range head {
		before, ok := base[key]
		if !ok {
			out = append(out, fmt.Sprintf("%s: new pending row; the ledger only shrinks, make the route compliant instead", key))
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

	base := map[string][]string{"GET /a": {facetLimitMinimumAbsent, facetResponsePagination}}
	if got := ledgerGrowth(base, map[string][]string{"GET /a": {facetResponsePagination}}); len(got) != 0 {
		t.Fatalf("shrinking a row reported growth: %v", got)
	}
	if got := ledgerGrowth(base, map[string][]string{}); len(got) != 0 {
		t.Fatalf("deleting a row reported growth: %v", got)
	}
	if got := ledgerGrowth(base, map[string][]string{"GET /b": {facetContinuationAbsent}}); len(got) != 1 {
		t.Fatalf("new row growth = %v, want one message", got)
	}
	grown := map[string][]string{"GET /a": {facetContinuationAbsent, facetLimitMinimumAbsent}}
	if got := ledgerGrowth(base, grown); len(got) != 1 {
		t.Fatalf("new facet growth = %v, want one message", got)
	}
	if got := ledgerGrowth(nil, grown); len(got) != 0 {
		t.Fatalf("landing case reported growth: %v", got)
	}
}

// TestPendingLedgerOnlyShrinksAgainstBase compares the working ledger with
// the one at $ESHU_PAGINATION_LEDGER_BASE. A ledger absent at the base is the
// landing case.
func TestPendingLedgerOnlyShrinksAgainstBase(t *testing.T) {
	base := os.Getenv(ledgerBaseEnv)
	if base == "" {
		t.Skipf("%s is unset; set it to the merge-base with origin/main to enforce shrink-only", ledgerBaseEnv)
	}
	head := loadLedgers(t).pending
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
