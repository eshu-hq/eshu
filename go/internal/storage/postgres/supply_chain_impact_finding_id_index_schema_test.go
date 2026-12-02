// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

func TestSupplyChainImpactFindingIDIndexRetiredPost358(t *testing.T) {
	t.Parallel()

	var createMig, dropMig Definition
	for _, definition := range BootstrapDefinitions() {
		switch definition.Name {
		case "supply_chain_impact_finding_id_index":
			createMig = definition
		case "drop_fact_records_supply_chain_impact_finding_id_idx":
			dropMig = definition
		}
	}
	if createMig.Name == "" {
		t.Fatal("supply_chain_impact_finding_id_index definition missing")
	}
	if dropMig.Name == "" {
		t.Fatal("drop_fact_records_supply_chain_impact_finding_id_idx definition missing")
	}

	const indexName = "fact_records_supply_chain_impact_finding_id_idx"
	if strings.Contains(factRecordSchemaSQL, indexName) {
		t.Fatalf("factRecordSchemaSQL must not recreate retired index %s", indexName)
	}
	for _, want := range []string{
		indexName,
		"(payload->>'finding_id')",
		"fact_kind = 'reducer_supply_chain_impact_finding'",
		"is_tombstone = FALSE",
	} {
		if !strings.Contains(createMig.SQL, want) {
			t.Fatalf("historical migration 084 SQL missing %q:\n%s", want, createMig.SQL)
		}
	}
	if count := strings.Count(createMig.SQL, "CREATE INDEX CONCURRENTLY IF NOT EXISTS"); count != 1 {
		t.Fatalf("migration 084 has %d concurrent index statements, want 1:\n%s", count, createMig.SQL)
	}
	if count := strings.Count(createMig.SQL, ";"); count != 1 {
		t.Fatalf("migration 084 has %d SQL statements, want one isolated concurrent index:\n%s", count, createMig.SQL)
	}
	if want := "DROP INDEX CONCURRENTLY IF EXISTS " + indexName + ";"; !strings.Contains(dropMig.SQL, want) {
		t.Fatalf("drop migration 396 missing %q:\n%s", want, dropMig.SQL)
	}
}
