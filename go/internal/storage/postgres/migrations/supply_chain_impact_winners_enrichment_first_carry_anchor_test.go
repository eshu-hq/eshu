// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"path"
	"strings"
	"testing"
)

// TestSupplyChainImpactWinnersEnrichmentFirstCarryAnchorMigration553Shape pins
// the #13189 additive migration contract: one catalog-only re-runnable
// ALTER TABLE adding the three nullable anchor columns with no defaults, no
// backfill, no CHECK, no FKs, no indexes, and table/column comments.
func TestSupplyChainImpactWinnersEnrichmentFirstCarryAnchorMigration553Shape(t *testing.T) {
	t.Parallel()

	const wantFile = "553_supply_chain_impact_winners_enrichment_first_carry_anchor.sql"
	var sqlText string
	for _, def := range BootstrapDefinitions() {
		if path.Base(def.Path) == wantFile {
			sqlText = def.SQL
			break
		}
	}
	if sqlText == "" {
		t.Fatalf("migration %q not found in BootstrapDefinitions()", wantFile)
	}

	// Strip single-line comments so assertions inspect executable DDL only.
	var ddlLines []string
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		ddlLines = append(ddlLines, trimmed)
	}
	ddl := strings.Join(ddlLines, "\n")
	upper := strings.ToUpper(ddl)

	if count := strings.Count(upper, "ALTER TABLE"); count != 1 {
		t.Fatalf("ALTER TABLE count = %d, want exactly 1 catalog-only statement:\n%s", count, ddl)
	}
	for _, required := range []string{
		"ALTER TABLE supply_chain_impact_winners_enrichment_first_carry",
		"ADD COLUMN IF NOT EXISTS anchor_generation_id TEXT",
		"ADD COLUMN IF NOT EXISTS anchor_ingested_at TIMESTAMPTZ",
		"ADD COLUMN IF NOT EXISTS anchor_fact_id TEXT",
		"COMMENT ON TABLE supply_chain_impact_winners_enrichment_first_carry IS",
		"COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_generation_id IS",
		"COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_ingested_at IS",
		"COMMENT ON COLUMN supply_chain_impact_winners_enrichment_first_carry.anchor_fact_id IS",
	} {
		if !strings.Contains(ddl, required) {
			t.Errorf("migration %s missing required DDL fragment %q", wantFile, required)
		}
	}

	// Ban defaults, NOT NULL, CHECK, FKs, indexes, and DML backfill in executable DDL.
	for _, forbidden := range []string{
		"DEFAULT",
		"NOT NULL",
		"CHECK",
		"REFERENCES",
		"FOREIGN KEY",
		"CREATE INDEX",
		"CREATE UNIQUE INDEX",
		"UPDATE ",
		"INSERT ",
		"DELETE ",
	} {
		if strings.Contains(upper, forbidden) {
			t.Errorf("migration %s contains forbidden DDL/DML token %q:\n%s", wantFile, forbidden, ddl)
		}
	}
}
