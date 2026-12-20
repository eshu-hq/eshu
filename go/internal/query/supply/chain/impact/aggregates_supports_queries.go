// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"
)

// aggregateSupportsSourceCTE is the aggregates' source CTE over the supports
// table: the same builder and the same predicates as the granted list read, in
// the aggregates' bind order ($1-$7 key filters, $8-$10 runtime filters, $12
// profile, $17 image ref, $18/$19 allowed repository and scope ids, $21-$26 the
// caller authorization arguments).
var aggregateSupportsBinds = supportsSourceBinds{
	columns: `fact.fact_id, fact.scope_id, fact.suppression_state, fact.priority_score,
         fact.has_payload_finding_id, fact.canonical_key, fact.subject_digest, fact.impact_status,
         fact.priority_bucket, fact.severity_bucket, fact.repository_id, fact.ecosystem,
         fact.cve_id, fact.package_id,
         (COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited,
         COALESCE(fact.payload->'reachability'->>'state', '') AS reachability_state`,
	cve: "$1", pkg: "$2", repo: "$3", digest: "$4", status: "$5", advisory: "$6", ecosystem: "$7",
	service: "$8", workload: "$9", environment: "$10", profile: "$12", image: "$17",
	repoGrant: "$18", scopeGrant: "$19",
	protectedFlag: "$21", protected2: "$22", protected3: "$23", protected4: "$24", protected5: "$25", protectedList: "$26",
}
var aggregateSupportsSourceCTE = supportsSourceCTE(aggregateSupportsBinds)

// aggregateSupportsRankFilter is the canonical_facts predicate of the supports
// aggregates. The rank filters (severity $11, priority bucket $13, minimum
// priority score $14, KEV $27, reachability $28) apply to the picked row, ahead
// of the suppression filters, exactly as the list read does (arbiter ruling
// for #10880 PR-B1, Q2), so a count equals the number of rows the list returns
// for the same filter on the same route. Every source pick (read-time and the
// baked winners maintainer) uses the #12366 KEV-first order while operator
// picks stay frozen, so no route disagrees on which copy wins a key.
const aggregateSupportsRankFilter = `  WHERE ($11 = '' OR fact.severity_bucket = $11)
    AND ($13 = '' OR fact.priority_bucket = $13)
    AND ($14 = 0 OR fact.priority_score >= $14)
    AND ($15 = '' OR fact.suppression_state = $15)
    AND ($27 = '' OR fact.known_exploited = ($27 = 'true'))
    AND ($28 = '' OR ($28 = 'reachable' AND fact.reachability_state = 'reachable') OR ($28 = 'unreachable' AND fact.reachability_state = 'not_called') OR ($28 = 'unknown' AND fact.reachability_state NOT IN ('reachable', 'not_called')))`

// baseSupportsRankFilter is the canonical_facts replacement for supports reads
// that cannot bind the KEV ($27) and reachability ($28) filters: the grouped
// inventory SQL (grouped_inventory_sql.go, Lane 1D's file) binds 22 arguments
// and grows no new predicates in this lane, so the grouped handler rejects
// both filters with 400 before reading. Grouped calls keep the shipped rank
// filters; a kev/reachability value never reaches this derivation.
const baseSupportsRankFilter = `  WHERE ($11 = '' OR fact.severity_bucket = $11)
    AND ($13 = '' OR fact.priority_bucket = $13)
    AND ($14 = 0 OR fact.priority_score >= $14)
    AND ($15 = '' OR fact.suppression_state = $15)`

// canonicalFactsKEVReachabilityFilter is the legacy canonical_facts KEV and
// reachability block the supports derivation consumes: the marker it replaces
// covers the block, so a grouped derivation (baseSupportsRankFilter) drops both
// predicates while an aggregate derivation keeps them.
const canonicalFactsKEVReachabilityFilter = `  WHERE ($15 = '' OR fact.suppression_state = $15)
    AND ($27 = '' OR fact.known_exploited = ($27 = 'true'))
    AND ($28 = '' OR ($28 = 'reachable' AND fact.reachability_state = 'reachable') OR ($28 = 'unreachable' AND fact.reachability_state = 'not_called') OR ($28 = 'unknown' AND fact.reachability_state NOT IN ('reachable', 'not_called')))`

// AggregateSupportsCanonicalFactsCTE is the aggregates' canonical-facts CTE for a
// granted call, derived from the legacy AggregateCanonicalFactsCTE: the text
// before the source candidates, the winner pick, the suppression overlay and the
// canonical_facts tail are the legacy text unchanged. Each replaced block is
// located by an explicit marker; a marker that no longer matches panics at package
// initialization, and TestAggregateSupportsDerivationFailsOnALostMarker pins each.
var AggregateSupportsCanonicalFactsCTE = mustDeriveAggregateSupportsCTE(AggregateCanonicalFactsCTE)

// AggregateSupportsCombinedCountQuery is AggregateCombinedCountQuery over the
// supports CTE. The select that follows the CTE is the legacy text, taken from
// the legacy constant by prefix.
var AggregateSupportsCombinedCountQuery = AggregateSupportsCanonicalFactsCTE +
	strings.TrimPrefix(AggregateCombinedCountQuery, AggregateCanonicalFactsCTE)

// InventorySupportsQueryTemplate is InventoryQueryTemplate over the supports CTE.
var InventorySupportsQueryTemplate = AggregateSupportsCanonicalFactsCTE +
	strings.TrimPrefix(InventoryQueryTemplate, AggregateCanonicalFactsCTE)

func mustDeriveAggregateSupportsCTE(legacy string) string {
	query, err := deriveAggregateSupportsCTE(legacy)
	if err != nil {
		panic(err)
	}
	return query
}

// deriveAggregateSupportsCTE swaps each fact_records block of the legacy
// canonical-facts CTE for its supports equivalent, returning an error that names
// a marker the legacy text no longer carries.
func deriveAggregateSupportsCTE(legacy string) (string, error) {
	return deriveSupportsCanonicalFactsCTE(legacy, aggregateSupportsSourceCTE, aggregateSupportsRankFilter)
}

// deriveSupportsCanonicalFactsCTE is deriveAggregateSupportsCTE with the source
// CTE and the canonical_facts rank filter chosen by the caller, so the grouped
// inventory, which binds no caller authorization arguments and no KEV or
// reachability binds, shares the derivation with the base rank filter.
func deriveSupportsCanonicalFactsCTE(legacy, sourceCTE, rankFilter string) (string, error) {
	cut := func(text, from, to string) (before, after string, err error) {
		start := strings.Index(text, from)
		if start < 0 {
			return "", "", fmt.Errorf("legacy aggregate CTE lost the marker %q: update the supports derivation", from)
		}
		end := strings.Index(text[start:], to)
		if end < 0 {
			return "", "", fmt.Errorf("legacy aggregate CTE lost the marker %q after %q: update the supports derivation", to, from)
		}
		return text[:start], text[start+end:], nil
	}
	// source_candidates and operator_candidates become the supports source CTE.
	head, rest, err := cut(legacy, "\nsource_candidates AS (", "\nsource_winners AS (")
	if err != nil {
		return "", err
	}
	query := head + sourceCTE + "," + rest
	// The legacy operator_overrides CTE and its join become the lateral probe.
	head, rest, err = cut(query, "operator_overrides AS (", "joined_winners AS (")
	if err != nil {
		return "", err
	}
	query = head + rest
	const overrideJoin = "LEFT JOIN operator_overrides AS override\n    ON override.canonical_key = source.canonical_key"
	if !strings.Contains(query, overrideJoin) {
		return "", fmt.Errorf("legacy aggregate CTE lost the operator_overrides join: update the supports derivation")
	}
	query = strings.Replace(query, overrideJoin, supportsListOverrideLateral, 1)
	// joined_winners carries the priority score so canonical_facts can rank-filter.
	const joinedSelect = "SELECT source.impact_status,"
	if !strings.Contains(query, joinedSelect) {
		return "", fmt.Errorf("legacy aggregate CTE lost the joined_winners select: update the supports derivation")
	}
	query = strings.Replace(query, joinedSelect, "SELECT source.priority_score,\n         source.canonical_key,\n         source.subject_digest,\n         source.impact_status,", 1)
	const canonicalHead = "canonical_facts AS (\n  SELECT impact_status,"
	if !strings.Contains(query, canonicalHead) {
		return "", fmt.Errorf("legacy aggregate CTE lost the canonical_facts select: update the supports derivation")
	}
	query = strings.Replace(query, canonicalHead, "canonical_facts AS (\n  SELECT priority_score,\n         canonical_key,\n         subject_digest,\n         impact_status,", 1)
	if !strings.Contains(query, canonicalFactsKEVReachabilityFilter) {
		return "", fmt.Errorf("legacy aggregate CTE lost the canonical_facts filter: update the supports derivation")
	}
	return strings.Replace(query, canonicalFactsKEVReachabilityFilter, rankFilter, 1), nil
}
