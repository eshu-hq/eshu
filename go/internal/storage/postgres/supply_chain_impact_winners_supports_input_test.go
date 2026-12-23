// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestWinnersMaintainerStatementsReadNoFactRecords proves every statement
// the winners contract names reads the supports table and not fact_records:
// after the PR-C write stop the finding facts are no longer written, so a
// maintainer statement that still read them would read stale rows. This ban
// covers contract/winner-computation statements; the enrichment first-carry
// anchor claim sits outside the contract pin and is governed by
// TestWinnersKeyedTickReadsFactRecordsOnlyForEnrichmentCarry plus
// TestClaimSupplyChainImpactWinnersEnrichmentCarrySQLShape (#13189).
func TestWinnersMaintainerStatementsReadNoFactRecords(t *testing.T) {
	t.Parallel()

	for i, stmt := range supplyChainImpactWinnersContractStatements() {
		if strings.Contains(stmt, "fact_records") {
			t.Errorf("winners contract statement %d still names fact_records:\n%s", i, stmt)
		}
		if strings.Contains(stmt, "reducer_supply_chain_impact_finding") {
			t.Errorf("winners contract statement %d still names the finding fact kind", i)
		}
	}
	for name, stmt := range map[string]string{
		"scope idents":              buildWinnersKeyedScopeIdentsSQL,
		"keyed active":              buildWinnersKeyedActiveFactsNarrowSQL,
		"keyed operator":            addWinnersKeyedOperatorFactsNarrowSQL,
		"keyed narrow":              buildWinnersKeyedNarrowSQL,
		"keyed narrow key-presence": buildWinnersKeyedNarrowKeyPresenceSQL,
	} {
		if !strings.Contains(stmt, "supply_chain_impact_finding_supports AS ") {
			t.Errorf("%s statement does not read the supports table", name)
		}
	}
}

// TestWinnersSupportsInputReadsOnlyColumnsTheSupportsTableHas proves the winner
// body reads from its active_facts alias only columns the supports table carries
// (migration 338), so a statement cannot leave a column reference dangling.
func TestWinnersSupportsInputReadsOnlyColumnsTheSupportsTableHas(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("migrations/338_supply_chain_impact_finding_supports.sql")
	if err != nil {
		t.Fatalf("read migration 338: %v", err)
	}
	_, table, _ := strings.Cut(string(raw), "CREATE TABLE IF NOT EXISTS supply_chain_impact_finding_supports (")
	table, _, _ = strings.Cut(table, "\n);")
	has := map[string]bool{}
	for _, line := range strings.Split(table, "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && !strings.HasPrefix(fields[0], "--") {
			has[fields[0]] = true
		}
	}
	if !has["fact_id"] || !has["payload"] || len(has) < 20 {
		t.Fatalf("parsed supports columns = %v: the migration parse is broken", has)
	}
	used := regexp.MustCompile(`\bfact\.([a-z_]+)`)
	body := supplyChainImpactWinnerBodySQL
	for _, stmt := range []string{body, buildWinnersKeyedActiveFactsSQL, addWinnersKeyedOperatorFactsSQL, buildWinnersKeyedScopeIdentsSQL} {
		for _, m := range used.FindAllStringSubmatch(stmt, -1) {
			if m[1] != "*" && !has[m[1]] {
				t.Errorf("a maintainer statement reads fact.%s, which the supports table does not have", m[1])
			}
		}
	}
}

// TestWinnersKeyedTickReadsFactRecordsOnlyForEnrichmentCarry runs one keyed
// tick against the phase fake and enforces the #13189 arbiter-refined
// invariant: no statement in the tick names reducer_supply_chain_impact_finding,
// and exactly one statement names fact_records — the enrichment first-carry
// anchor claim (claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL), confined
// to winner-local evidence_fact_ids on the supply_chain partition behind the
// WITH changed AS MATERIALIZED unchanged-row pre-filter.
func TestWinnersKeyedTickReadsFactRecordsOnlyForEnrichmentCarry(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100, scanned: 187}
	store, _ := newPhaseStore(t, tx)
	res, err := store.ResweepWinnersKeyed(context.Background())
	if err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	if res.ChunkScannedCopies != 187 {
		t.Errorf("ChunkScannedCopies = %d, want 187: the count must still reach the tick result", res.ChunkScannedCopies)
	}
	requiredCarryFragments := []string{
		"INSERT INTO supply_chain_impact_winners_enrichment_first_carry",
		"WITH changed AS MATERIALIZED",
		"f.fact_id = ef.fact_id",
		"f.domain_family = 'supply_chain'",
		"f.fact_kind = changed.anchor_fact_kind",
		"'vulnerability.epss_score'",
		"'vulnerability.known_exploited'",
		"changed.anchor_fact_kind IS NOT NULL",
	}
	carryExemptions := 0
	for i, query := range tx.queries {
		if strings.Contains(query, "reducer_supply_chain_impact_finding") {
			t.Errorf("keyed tick statement %d names the finding fact kind:\n%s", i, query)
		}
		if query == claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL {
			carryExemptions++
			for _, frag := range requiredCarryFragments {
				if !strings.Contains(query, frag) {
					t.Errorf("keyed tick carry statement %d missing required anchor-safety fragment %q", i, frag)
				}
			}
			continue
		}
		if strings.Contains(query, "fact_records") {
			t.Errorf("keyed tick statement %d names fact_records:\n%s", i, query)
		}
	}
	if carryExemptions != 1 {
		t.Errorf("keyed tick carry exemptions = %d, want exactly 1 (claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL must run once per tick)", carryExemptions)
	}
}

// TestWinnersSupportsNarrowProbeMatchesTheSupportsBuild pins that the supports
// narrow probe keeps its five index equalities and drops the kind and tombstone
// filters the supports table makes implicit.
func TestWinnersSupportsNarrowProbeMatchesTheSupportsBuild(t *testing.T) {
	t.Parallel()

	for _, frag := range []string{
		"FROM supply_chain_impact_finding_supports AS f",
		"(f.payload->>'package_id' = ident.package_id OR (ident.package_id = '' AND (f.payload->>'package_id') IS NULL))",
		"(f.payload->>'repository_id' = ident.repository_id OR (ident.repository_id = '' AND (f.payload->>'repository_id') IS NULL))",
		"(f.payload->>'subject_digest' = ident.subject_digest OR (ident.subject_digest = '' AND (f.payload->>'subject_digest') IS NULL))",
		"COALESCE(NULLIF(f.payload->>'cve_id', ''), NULLIF(f.payload->>'advisory_id', ''), '') = ident.c0",
		"COALESCE(f.payload->>'advisory_id', '') = ident.advisory_id",
	} {
		if !strings.Contains(buildWinnersKeyedNarrowSQL, frag) {
			t.Errorf("supports narrow probe lost the probe fragment %q", frag)
		}
	}
	for _, gone := range []string{"f.fact_kind", "f.is_tombstone"} {
		if strings.Contains(buildWinnersKeyedNarrowSQL, gone) {
			t.Errorf("supports narrow probe still filters %s", gone)
		}
	}
}
