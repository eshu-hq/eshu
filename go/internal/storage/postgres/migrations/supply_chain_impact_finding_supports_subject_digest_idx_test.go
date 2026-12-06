// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestSupplyChainImpactFindingSupportsSubjectDigestIndexShape pins that
// migration 427 builds the partial subject-digest btree the grouped inventory
// hidden-by-grant digest probe uses (#12160): one concurrent statement keyed
// on (subject_digest) with WHERE subject_digest <> `”`.
func TestSupplyChainImpactFindingSupportsSubjectDigestIndexShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "supply_chain_impact_finding_supports_subject_digest_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no supply_chain_impact_finding_supports_subject_digest_idx migration")
	}
	sql := found.SQL
	const createLine = "CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_subject_digest_idx"
	if !strings.Contains(sql, createLine) {
		t.Fatalf("427 must build concurrently with %q", createLine)
	}
	const exprLine = "ON supply_chain_impact_finding_supports (subject_digest)"
	if !strings.Contains(sql, exprLine) {
		t.Fatalf("427 must index exactly subject_digest, want %q", exprLine)
	}
	const predLine = "WHERE subject_digest <> ''"
	if !strings.Contains(sql, predLine) {
		t.Fatalf("427 must carry partial predicate %q", predLine)
	}
	var code strings.Builder
	for line := range strings.Lines(sql) {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		code.WriteString(line + "\n")
	}
	if strings.Count(code.String(), ";") != 1 {
		t.Fatalf("427 must hold exactly one statement, got %d semicolons", strings.Count(code.String(), ";"))
	}
}
