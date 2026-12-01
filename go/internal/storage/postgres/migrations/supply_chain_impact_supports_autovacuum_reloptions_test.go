// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"strings"
	"testing"
)

const (
	supportsKeyedTripleGuardDropName = "drop_supply_chain_impact_supports_keyed_triple_guard_idx"
	supportsAutovacuumName           = "supply_chain_impact_supports_autovacuum_reloptions"
	supportsAutovacuumPath           = "go/internal/storage/postgres/migrations/380_supply_chain_impact_supports_autovacuum_reloptions.sql"
	// supportsAutovacuumStatement is the single statement #11905 ruled for
	// supply_chain_impact_finding_supports: two autovacuum scale factors at
	// 0.02 so visibility-map maintenance keeps TOP-1 ticks on Index Only Scan,
	// with no analyze, cost, or toast.* knobs.
	supportsAutovacuumStatement = "ALTER TABLE supply_chain_impact_finding_supports SET (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.02);"
)

// TestSupplyChainImpactSupportsAutovacuumReloptionsMigrationShape pins the
// #11905 Option W2a ruling: migration 380 runs strictly after migration 379
// and is one catalog-only ALTER setting exactly the two 0.02 scale factors on
// supply_chain_impact_finding_supports.
func TestSupplyChainImpactSupportsAutovacuumReloptionsMigrationShape(t *testing.T) {
	defs := BootstrapDefinitions()
	dropIdx, autoIdx := -1, -1
	var def Definition
	for i, d := range defs {
		switch d.Name {
		case supportsKeyedTripleGuardDropName:
			dropIdx = i
		case supportsAutovacuumName:
			autoIdx = i
			def = d
		}
	}
	if dropIdx < 0 {
		t.Fatalf("BootstrapDefinitions() has no %q migration", supportsKeyedTripleGuardDropName)
	}
	if autoIdx < 0 {
		t.Fatalf("BootstrapDefinitions() has no %q migration", supportsAutovacuumName)
	}
	if autoIdx <= dropIdx {
		t.Fatalf("migration %q (index %d) must order after %q (index %d)",
			supportsAutovacuumName, autoIdx, supportsKeyedTripleGuardDropName, dropIdx)
	}
	if def.Path != supportsAutovacuumPath {
		t.Fatalf("migration path = %q, want %q", def.Path, supportsAutovacuumPath)
	}
	if got := path.Base(def.Path); !strings.HasPrefix(got, "380_") {
		t.Fatalf("migration file %q must take sequence 380", got)
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")
	if code != supportsAutovacuumStatement {
		t.Fatalf("migration statement =\n%q\nwant exactly\n%q", code, supportsAutovacuumStatement)
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("migration must be a single statement, found %d semicolons", strings.Count(code, ";"))
	}

	for _, banned := range []string{
		"cost_delay", "cost_limit", "toast.", "analyze", "reset", "vacuum full", "fillfactor",
	} {
		if strings.Contains(strings.ToLower(code), banned) {
			t.Errorf("migration statement must not carry %q", banned)
		}
	}
}
