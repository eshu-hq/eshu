// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestSupplyChainImpactSupportsKeyedTripleGuardIndexRetired pins the #11905
// Option W2a retirement of supply_chain_impact_finding_supports_keyed_triple_guard_idx.
// Migration 366's covering_winner_idx shares the exact five-column identifier
// prefix and covers every output column of the TOP-1, full-sweep, and
// key-presence probes. Dropping the narrower 363 index concurrently eliminates
// the planner tie when visibility-map maintenance lags, while leaving 363
// byte-identical (#7002), TOP-1 SQL unchanged, and the winners contract at v9.
func TestSupplyChainImpactSupportsKeyedTripleGuardIndexRetired(t *testing.T) {
	t.Parallel()

	const (
		retired  = "supply_chain_impact_finding_supports_keyed_triple_guard_idx"
		covering = "supply_chain_impact_finding_supports_covering_winner_idx"
		dropName = "drop_supply_chain_impact_supports_keyed_triple_guard_idx"
		dropPath = "go/internal/storage/postgres/migrations/379_drop_supply_chain_impact_supports_keyed_triple_guard_idx.sql"
		autoName = "supply_chain_impact_supports_autovacuum_reloptions"
	)

	defs := BootstrapDefinitions()
	idx363, idx366, idx379, idx380 := -1, -1, -1, -1
	var dropSQL string
	for i, def := range defs {
		switch def.Name {
		case "supply_chain_impact_supports_keyed_triple_guard_idx":
			idx363 = i
		case "supply_chain_impact_supports_covering_winner_idx":
			idx366 = i
		case dropName:
			idx379 = i
			dropSQL = def.SQL
			if def.Path != dropPath {
				t.Fatalf("drop migration path = %q, want %q", def.Path, dropPath)
			}
		case autoName:
			idx380 = i
		}
	}
	if idx379 < 0 {
		t.Fatalf("drop migration %q missing; create %s", dropName, dropPath)
	}
	if idx363 < 0 || idx366 < 0 || idx380 < 0 {
		t.Fatalf("expected migrations 363 (%d), 366 (%d), 380 (%d) in BootstrapDefinitions()", idx363, idx366, idx380)
	}
	if idx363 >= idx366 || idx366 >= idx379 || idx379 >= idx380 {
		t.Fatalf("migration order invalid: 363=%d 366=%d 379=%d 380=%d, want 363 < 366 < 379 < 380",
			idx363, idx366, idx379, idx380)
	}

	wantStmt := "DROP INDEX CONCURRENTLY IF EXISTS " + retired + ";"
	stmt := migrationStatement(dropSQL)
	if stmt != wantStmt {
		t.Fatalf("drop migration statement = %q, want exactly %q", stmt, wantStmt)
	}
	if !coordination.IsSoleConcurrentIndexStatement(dropSQL) {
		t.Fatalf("drop migration is not one isolated concurrent-index statement:\n%s", dropSQL)
	}

	// Surviving covering_winner_idx must be created once and never dropped, and
	// its leading five keys must cover both the key-presence and TOP-1 probes.
	creates, drops := migrationIndexCreateDropCounts()
	if creates[covering] != 1 || drops[covering] != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0", covering, creates[covering], drops[covering])
	}
	if creates[retired] != 1 || drops[retired] != 1 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 1", retired, creates[retired], drops[retired])
	}

	ddl366 := keyedIndexStatement(t, "migrations/366_supply_chain_impact_supports_covering_winner_idx.sql")
	if err := keyedProbeCoveredByIndex(buildWinnersKeyedNarrowKeyPresenceSQL, ddl366); err != nil {
		t.Errorf("migration 366 does not cover buildWinnersKeyedNarrowKeyPresenceSQL: %v", err)
	}
	if err := keyedProbeCoveredByIndex(winnersTop1NarrowProbeSelect(winnersKeyedBatchIdentsTable), ddl366); err != nil {
		t.Errorf("migration 366 does not cover winnersTop1NarrowProbeSelect: %v", err)
	}

	// Option W2a does not edit TOP-1 SQL or bump the winners contract version.
	if SupplyChainImpactWinnersContractVersion != 9 {
		t.Errorf("SupplyChainImpactWinnersContractVersion = %d, want 9 (unchanged)", SupplyChainImpactWinnersContractVersion)
	}
}
