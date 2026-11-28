// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"strings"
	"testing"
)

// TestListCatalogFilteredQueryKeepsBoundedShape pins the #11492 filtered
// catalog reshape. The filtered query keeps the bounded single-pass shape
// (one GROUP BY over per-kind UNION ALL legs, FILTERed aggregates, no
// MATERIALIZED CTEs, no rollup joins) and adds a candidate-key prefilter
// that bounds the grouped input on selective filtered pages. The keyset
// cursor stays post-aggregation in the outer WHERE: cvss_score is a
// post-aggregation value, so pushing the cursor into the legs would change
// page boundaries.
func TestListCatalogFilteredQueryKeepsBoundedShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		// Per-kind legs unioned into one input, then one grouped pass.
		"UNION ALL",
		"GROUP BY advisory_key",
		// Spine identity preserved: an advisory still requires a cve fact.
		"HAVING bool_or(fact_kind = 'vulnerability.cve')",
		// Per-kind rollups are FILTERed aggregates over the single group.
		"FILTER (WHERE fact_kind = 'vulnerability.cve')",
		"FILTER (WHERE fact_kind = 'vulnerability.affected_package')",
		// Newest-copy election still guards the legs.
		"ghsa_newest_copy AS (",
		// Candidate-key prefilter bounds the grouped input on filtered pages.
		"catalog_candidate_keys AS (",
		// The keyset cursor stays post-aggregation on the grouped output.
		"cvss_score < $5",
		"(cvss_score = $5 AND advisory_key > $6)",
		// Page stays bounded with truncation detection.
		"LIMIT $7",
	} {
		if !strings.Contains(ListCatalogFilteredQuery, want) {
			t.Fatalf("ListCatalogFilteredQuery missing bounded-shape marker %q", want)
		}
	}

	// Regression guard: the old nested-loop-prone shape must stay gone, and
	// the prefilter must not become a second rollup join.
	for _, banned := range []string{
		"AS MATERIALIZED",
		"LEFT JOIN affected_rollup",
		"LEFT JOIN kev",
	} {
		if strings.Contains(ListCatalogFilteredQuery, banned) {
			t.Fatalf("ListCatalogFilteredQuery still contains unbounded-shape construct %q", banned)
		}
	}
}

// TestListCatalogFilteredQueryKeepsPerKindActiveScanAnchor pins the bounded
// per-fact-kind scan shape for the filtered query, mirroring
// TestAdvisoryCatalogQueryKeepsPerFactKindActiveScanAnchor: each leg keeps
// its single-fact_kind predicate plus is_tombstone = FALSE and the
// active-generation join so the #3402 partial indexes stay eligible.
func TestListCatalogFilteredQueryKeepsPerKindActiveScanAnchor(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WHERE fact.fact_kind = 'vulnerability.cve'\n      AND fact.is_tombstone = FALSE",
		"WHERE fact.fact_kind = 'vulnerability.affected_package'\n      AND fact.is_tombstone = FALSE",
		"WHERE fact.fact_kind = 'vulnerability.known_exploited'\n      AND fact.is_tombstone = FALSE",
		"ON fact.scope_id = scope.scope_id\n     AND scope.active_generation_id = fact.generation_id",
	} {
		if !strings.Contains(ListCatalogFilteredQuery, want) {
			t.Fatalf("ListCatalogFilteredQuery missing #3389 bounded-scan anchor %q", want)
		}
	}
}

// TestListCatalogFilteredQueryUsesSamePageContract pins that the filtered
// query takes the same seven parameters in the same order as
// ListCatalogQuery: severity, ecosystem, query, kev flag, cursor cvss,
// cursor key, page limit. The store passes one argument list to either
// query text.
func TestListCatalogFilteredQueryUsesSamePageContract(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		// $1 severity, $2 ecosystem, $3 query prefix, $4 kev flag in the
		// outer filter, byte-identical to ListCatalogQuery.
		"WHERE ($1 = '' OR LOWER(COALESCE(severity_label, '')) = LOWER($1))",
		"AND ($4 = FALSE OR kev = TRUE)",
		"e = LOWER(($2) COLLATE \"C\") COLLATE \"default\"",
		"advisory_key LIKE UPPER($3) || '%'",
		// $5 cursor cvss, $6 cursor key, $7 page limit.
		"$6 = ''\n        OR cvss_score < $5\n        OR (cvss_score = $5 AND advisory_key > $6)",
		"LIMIT $7",
	} {
		if !strings.Contains(ListCatalogFilteredQuery, want) {
			t.Fatalf("ListCatalogFilteredQuery missing page-contract marker %q", want)
		}
	}

	// The two queries share the same seven-parameter contract: no $8, and
	// every one of $1..$7 appears in both texts.
	if strings.Contains(ListCatalogFilteredQuery, "$8") {
		t.Fatal("ListCatalogFilteredQuery uses a parameter beyond the seven-parameter page contract")
	}
	for _, param := range []string{"$1", "$2", "$3", "$4", "$5", "$6", "$7"} {
		if !strings.Contains(ListCatalogFilteredQuery, param) || !strings.Contains(ListCatalogQuery, param) {
			t.Fatalf("parameter %s missing from ListCatalogQuery or ListCatalogFilteredQuery", param)
		}
	}
}
