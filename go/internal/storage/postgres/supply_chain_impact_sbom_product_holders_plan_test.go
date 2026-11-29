// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

const sbomProductHolderIndex = "fact_records_sbom_component_cpe_product_idx"

// TestSBOMProductHolderIndexMatchesQueryAndMigration pins #11743: the partial
// expression index expression and predicate in bootstrap schema and migration
// 374 stay byte-identical to FindSBOMProductHolderCandidatesQuery so PostgreSQL
// always proves the partial index under both custom and generic plans.
func TestSBOMProductHolderIndexMatchesQueryAndMigration(t *testing.T) {
	t.Parallel()

	exprNorm := strings.Join(strings.Fields(SBOMComponentCPEProductKeyExpr), " ")
	if exprNorm == "" {
		t.Fatal("SBOMComponentCPEProductKeyExpr is empty")
	}

	queryNorm := strings.Join(strings.Fields(FindSBOMProductHolderCandidatesQuery), " ")
	if !strings.Contains(queryNorm, exprNorm) {
		t.Fatalf("FindSBOMProductHolderCandidatesQuery drifted from SBOMComponentCPEProductKeyExpr:\nexpr:  %s\nquery: %s", exprNorm, queryNorm)
	}
	for _, pred := range []string{
		"fact.fact_kind = 'sbom.component'",
		"fact.is_tombstone = FALSE",
		"COALESCE(fact.payload->>'cpe', '') <> ''",
	} {
		if !strings.Contains(queryNorm, pred) {
			t.Fatalf("FindSBOMProductHolderCandidatesQuery missing partial-index predicate %q", pred)
		}
	}

	unqualifiedExpr := strings.ReplaceAll(exprNorm, "fact.payload", "payload")
	schemaNorm := strings.Join(strings.Fields(supplyChainImpactFactRecordReadIndexesSQL), " ")
	if !strings.Contains(schemaNorm, sbomProductHolderIndex) {
		t.Fatalf("supplyChainImpactFactRecordReadIndexesSQL missing %s", sbomProductHolderIndex)
	}
	if !strings.Contains(schemaNorm, unqualifiedExpr) {
		t.Fatalf("bootstrap index drifted from SBOMComponentCPEProductKeyExpr:\nwant: %s", unqualifiedExpr)
	}

	var migSQL string
	for _, def := range migrations.BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "/374_fact_records_sbom_component_cpe_product_idx.sql") {
			migSQL = def.SQL
			break
		}
	}
	if migSQL == "" {
		t.Fatal("migration 374_fact_records_sbom_component_cpe_product_idx.sql not found in BootstrapDefinitions")
	}
	migNorm := strings.Join(strings.Fields(migSQL), " ")
	if !strings.Contains(migNorm, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+sbomProductHolderIndex) {
		t.Fatalf("migration 374 must use CREATE INDEX CONCURRENTLY IF NOT EXISTS %s", sbomProductHolderIndex)
	}
	if !strings.Contains(migNorm, unqualifiedExpr) {
		t.Fatalf("migration 374 expression drifted from SBOMComponentCPEProductKeyExpr:\nwant: %s\nmig:  %s", unqualifiedExpr, migNorm)
	}
}
