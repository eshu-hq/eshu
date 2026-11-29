// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestSupplyChainImpactFindingSupportsCanonicalKeyIndexShape pins that
// migration 370 builds the plain canonical-key btree the identity-first
// explain's arms 3 and 4 descend through (#11370): one concurrent statement,
// keyed (canonical_key) with no predicate (arm 4 carries no canonical_key
// <> ” guard, so a partial index could not serve it), named exactly the
// index the plan-shape live test asserts.
func TestSupplyChainImpactFindingSupportsCanonicalKeyIndexShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "supply_chain_impact_finding_supports_canonical_key_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no supply_chain_impact_finding_supports_canonical_key_idx migration")
	}
	sql := found.SQL
	const createLine = "CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_canonical_key_idx"
	if !strings.Contains(sql, createLine) {
		t.Fatalf("370 must build concurrently with %q", createLine)
	}
	const exprLine = "ON supply_chain_impact_finding_supports (canonical_key)"
	if !strings.Contains(sql, exprLine) {
		t.Fatalf("370 must index exactly the canonical-key column, want %q", exprLine)
	}
	if strings.Contains(strings.ToUpper(sql), "WHERE") {
		t.Fatalf("370 must carry no predicate: arm 4 has no canonical_key <> '' guard for the planner to prove")
	}
	// Sole-statement pin: a second statement in the file would put the
	// whole file in one implicit transaction and fail the concurrent
	// build. Comment prose is stripped first so header punctuation cannot
	// trip it.
	var code strings.Builder
	for line := range strings.Lines(sql) {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		code.WriteString(line + "\n")
	}
	if strings.Count(code.String(), ";") != 1 {
		t.Fatalf("370 must hold exactly one statement, got %d semicolons", strings.Count(code.String(), ";"))
	}
}
