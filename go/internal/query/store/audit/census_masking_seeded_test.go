// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestCensusUnionHidesSiblingCapabilityRead is the seeded RED/GREEN pair for
// the census residual: a fixture package whose SQL reads a reducer kind is
// served by two sibling capabilities, of which only sibling A declares the
// reducer read. The package-union floor compares against the union of both
// declarations, so it passes (RED: the floor cannot say which capability a
// literal serves); the per-capability inventory check flags sibling B
// (GREEN: the read is caught once attributed). A control asserts the honest
// sibling A passes the same check.
func TestCensusUnionHidesSiblingCapabilityRead(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := "package fixture\n\nconst kind = \"reducer_supply_chain_impact_finding\"\n\nconst query = `\nSELECT fact.payload\nFROM fact_records AS fact\nJOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id\nWHERE fact.fact_kind = $1\n`\n"
	if err := os.WriteFile(filepath.Join(dir, "store.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := audit.Census(root, map[string]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	used, ok := found["fixture"]
	if !ok {
		t.Fatalf("census missed the fixture package: %v", found)
	}
	union := []string{audit.StoreFactRecordsReducer, audit.StoreGraph}
	if got := censusViolations(nil, used, union, nil); len(got) != 0 {
		t.Fatalf("RED setup broken: union floor should pass on sibling masking: %v", got)
	}
	if got := audit.UndeclaredFor("sibling-b", []string{audit.StoreGraph}, used); len(got) == 0 {
		t.Fatal("GREEN: sibling B reading a reducer store passed under a graph-only declaration")
	}
	if got := audit.UndeclaredFor("sibling-a", []string{audit.StoreFactRecordsReducer}, used); len(got) != 0 {
		t.Fatalf("control: honest sibling A flagged under its declared store: %v", got)
	}
}
