// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest exposes the
// shipped full carry SQL constant to postgres_test live EXPLAIN proofs so
// plans are always measured against the exact production statement.
const ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest = claimSupplyChainImpactWinnersEnrichmentCarryFullSQL

// TestClaimSupplyChainImpactWinnersEnrichmentCarrySQLShape pins the #13189
// query-shape contract on both the full and keyed resweep carry statements:
// materialized unchanged-row pre-filter before the LATERAL anchor lookup,
// winner-local evidence_fact_ids anchoring on the supply_chain partition,
// deterministic LIMIT 1 ordering, and full anchor upsert/clear on value flip.
func TestClaimSupplyChainImpactWinnersEnrichmentCarrySQLShape(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		sql       string
		wantKeyed bool
	}{
		{
			name:      "full",
			sql:       claimSupplyChainImpactWinnersEnrichmentCarryFullSQL,
			wantKeyed: false,
		},
		{
			name:      "keyed",
			sql:       claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL,
			wantKeyed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			required := []string{
				"WITH changed AS MATERIALIZED",
				"LEFT JOIN supply_chain_impact_winners_enrichment_first_carry AS existing",
				"existing.canonical_key IS NULL",
				"existing.value_identity IS DISTINCT FROM carried.value_identity",
				"'vulnerability.epss_score'",
				"'vulnerability.known_exploited'",
				"LEFT JOIN LATERAL",
				"jsonb_typeof(changed.evidence_fact_ids) = 'array'",
				"f.fact_id = ef.fact_id",
				"f.domain_family = 'supply_chain'",
				"f.fact_kind = changed.anchor_fact_kind",
				"JOIN scope_generations AS g",
				"ORDER BY g.ingested_at ASC, f.fact_id ASC",
				"LIMIT 1",
				"anchor_generation_id = EXCLUDED.anchor_generation_id",
				"anchor_ingested_at = EXCLUDED.anchor_ingested_at",
				"anchor_fact_id = EXCLUDED.anchor_fact_id",
				"WHERE supply_chain_impact_winners_enrichment_first_carry.value_identity IS DISTINCT FROM EXCLUDED.value_identity",
			}
			for _, fragment := range required {
				if !strings.Contains(tc.sql, fragment) {
					t.Errorf("%s carry SQL missing required fragment %q", tc.name, fragment)
				}
			}
			if strings.Contains(tc.sql, "reducer_supply_chain_impact_finding") {
				t.Errorf("%s carry SQL must never read reducer_supply_chain_impact_finding", tc.name)
			}

			// The pre-filter against existing rows must precede the LATERAL anchor lookup.
			preFilterIdx := strings.Index(tc.sql, "LEFT JOIN supply_chain_impact_winners_enrichment_first_carry AS existing")
			lateralIdx := strings.Index(tc.sql, "LEFT JOIN LATERAL")
			if preFilterIdx < 0 || lateralIdx < 0 || preFilterIdx >= lateralIdx {
				t.Errorf("%s carry SQL must pre-filter existing rows before LEFT JOIN LATERAL (preFilter=%d, lateral=%d)",
					tc.name, preFilterIdx, lateralIdx)
			}

			hasKeyedMatch := strings.Contains(tc.sql, winnersStoredIdentMatch)
			if hasKeyedMatch != tc.wantKeyed {
				t.Errorf("%s carry SQL contains winnersStoredIdentMatch = %v, want %v",
					tc.name, hasKeyedMatch, tc.wantKeyed)
			}
		})
	}
}
