// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"strings"
	"testing"
)

// The winners dirty-capture functions that read finding facts read the supports
// table instead (#10880 PR-C1 e). Migration 352 replaces the scope-delete
// capture; migration 353 replaces the scanner pair (public-only, like 311). Each
// new function body must be the previous migration's body with the row source
// swapped and nothing else changed: the tests derive the expected text from the
// previous migration file and compare byte for byte. Migration 355 reunites the
// scope-delete capture over both sources (a scope retired before backfill still
// stages): its body must be 352's with the single-source read replaced by the
// UNION of the fact arm (310's predicates) and the supports arm, derived the
// same way.

func readMigrationFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("migrations/" + name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	return string(raw)
}

// functionBody returns the text of one CREATE OR REPLACE FUNCTION statement,
// from its CREATE line through the closing $function$; delimiter.
func functionBody(t *testing.T, migration, function string) string {
	t.Helper()
	marker := "CREATE OR REPLACE FUNCTION " + function + "()"
	start := strings.Index(migration, marker)
	if start < 0 {
		t.Fatalf("function %s not found", function)
	}
	end := strings.Index(migration[start:], "$function$;\n")
	if end < 0 {
		t.Fatalf("function %s has no closing delimiter", function)
	}
	return migration[start : start+end+len("$function$;\n")]
}

const (
	scopeDeleteFunction     = "supply_chain_impact_winners_capture_scope_delete"
	scannerFunction         = "supply_chain_impact_winners_capture_scanner"
	scannerDeleteFunction   = "supply_chain_impact_winners_capture_scanner_delete"
	activationFunction      = "supply_chain_impact_winners_capture_activation"
	previousScopeDeleteFile = "310_supply_chain_impact_winners_staging_capture.sql"
	previousScannerFile     = "311_supply_chain_impact_winners_scanner_staging_capture.sql"
	supportsScopeDeleteFile = "352_supply_chain_impact_winners_supports_scope_capture.sql"
	supportsScannerFile     = "353_supply_chain_impact_winners_supports_scanner_capture.sql"
	reunitedScopeDeleteFile = "355_supply_chain_impact_winners_scope_capture_facts_and_supports.sql"
)
