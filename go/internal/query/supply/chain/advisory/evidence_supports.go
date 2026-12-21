// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"errors"
	"fmt"
	"strings"
)

// ErrEvidenceSupportsUnavailable is the sentinel the evidence handler maps to
// the 503 backend_unavailable envelope for a supports-served advisory
// evidence call that cannot serve an exact answer. Nothing produces it since
// #12921 retired the supports readiness gate (supports are unconditionally
// ready); it stays so the handler mapping keeps one name for the class.
var ErrEvidenceSupportsUnavailable = errors.New(
	"advisory evidence supports read model is unavailable",
)

// ListEvidenceFromSupportsQuery is ListEvidenceQuery with the two reads of impact
// finding facts, the repository probe and the active-generation scan, swapped for
// reads of supply_chain_impact_finding_supports. The advisory facts themselves
// (vulnerability.*) still read from the fact table. Advisory evidence is
// per-support (arbiter ruling for #10880 PR-B, decision 3): the advisory and
// package anchors of every live support in the selected scope feed the lookup, as
// every live finding fact did, so a key whose supports carry different anchors
// contributes all of them.
//
// It is derived from the shipped constant, not copied; a marker the legacy text
// lost fails the derivation at package initialization.
var ListEvidenceFromSupportsQuery = mustDeriveEvidenceSupportsQuery(ListEvidenceQuery)

func mustDeriveEvidenceSupportsQuery(legacy string) string {
	query, err := deriveEvidenceSupportsQuery(legacy)
	if err != nil {
		panic(err)
	}
	return query
}

func deriveEvidenceSupportsQuery(legacy string) (string, error) {
	const repositoryProbe = `    JOIN fact_records AS fact
      ON fact.fact_kind = 'reducer_supply_chain_impact_finding'
     AND fact.is_tombstone = FALSE AND fact.domain_family = 'reducer_derived'
     AND fact.payload->>'repository_id' = selector.repository_id
`
	const scopeScan = `        JOIN fact_records AS fact
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        WHERE fact.fact_kind = 'reducer_supply_chain_impact_finding'
          AND fact.is_tombstone = FALSE AND fact.domain_family = 'reducer_derived'
`
	for name, marker := range map[string]string{"repository probe": repositoryProbe, "scope scan": scopeScan} {
		if strings.Count(legacy, marker) != 1 {
			return "", fmt.Errorf("legacy advisory evidence query lost the %s marker: update the supports derivation", name)
		}
	}
	query := strings.Replace(legacy, repositoryProbe, `    JOIN supply_chain_impact_finding_supports AS fact
      ON fact.repository_id = selector.repository_id
     AND fact.repository_id <> ''
`, 1)
	return strings.Replace(query, scopeScan, `        JOIN supply_chain_impact_finding_supports AS fact
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
`, 1), nil
}

// readsFromSupports reports whether one call derives its anchors from impact
// findings, and so reads the per-support table when the gate is on. A bare
// cve_id, advisory_id, or package_id call reads no impact finding.
func (s PostgresEvidenceStore) readsFromSupports(filter EvidenceFilter) bool {
	return s.ReadFromWinners && filter.hasImpactScope()
}
