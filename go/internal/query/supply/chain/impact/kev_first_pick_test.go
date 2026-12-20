// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

// The #12366 symmetric pick pins for the read-time statements not already
// covered by the aggregate/list KEV tests: the shared split CTEs (explain
// source pick), the Route-V supplement probe, and the decide-first
// ranked_copies. Source picks rank KEV between priority_score and
// has_payload_finding_id; operator picks stay frozen. Every read derives
// the flag from the payload — none reads the typed supports column (the
// Option C reader matrix reserves that for the keyed TOP-1 probe).

const (
	kevFirstOrder = "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"
	frozenOpOrder = "priority_score DESC, has_payload_finding_id DESC, fact_id ASC"
)

func kevFoldSQL(stmt string) string { return strings.Join(strings.Fields(stmt), " ") }

// TestSplitCTESourcePickIsKEVFirstOperatorFrozen covers the shared split
// CTE behind the explain reads.
func TestSplitCTESourcePickIsKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()

	folded := kevFoldSQL(supplyChainImpactSplitCanonicalWinnerCTEs("$13::timestamptz"))
	if got := strings.Count(folded, kevFirstOrder); got != 1 {
		t.Fatalf("split source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(folded, frozenOpOrder); got != 1 {
		t.Fatalf("split operator picks with the frozen order = %d, want 1", got)
	}
	for name, query := range map[string]string{
		"legacy explain":            ExplainFindingQuery,
		"legacy explain by id":      ExplainFindingByPublicIDQuery,
		"supports explain":          ExplainFindingFromSupportsQuery,
		"supports explain by id":    ExplainFindingByPublicIDFromSupportsQuery,
		"supports explain image":    ExplainFindingFromImageQuery,
		"identity-first explain":    ExplainFindingIdentityFirstQuery,
		"ungranted explain cve":     ExplainFindingUngrantedByKeyQuery[explainKeyCVE],
		"ungranted explain advisor": ExplainFindingUngrantedByKeyQuery[explainKeyAdvisory],
	} {
		f := kevFoldSQL(query)
		if got := strings.Count(f, kevFirstOrder); got != 1 {
			t.Errorf("%s: source picks with the KEV-first order = %d, want 1", name, got)
		}
		if strings.Contains(query, "s.known_exploited") || strings.Contains(query, "fact.known_exploited") {
			t.Errorf("%s: reads the typed known_exploited column: wide paths derive it from the payload", name)
		}
	}
}

// TestSupplementProbePickIsKEVFirstFromPayload covers the Route-V probe.
func TestSupplementProbePickIsKEVFirstFromPayload(t *testing.T) {
	t.Parallel()

	want := "ORDER BY s.priority_score DESC, (COALESCE(s.payload->>'known_exploited', 'false') = 'true') DESC, s.has_payload_finding_id DESC, s.fact_id ASC"
	if !strings.Contains(supplementProbe, want) {
		t.Fatalf("supplement probe lost the payload KEV-first order:\n%s", supplementProbe)
	}
	if strings.Contains(supplementProbe, "s.known_exploited") {
		t.Fatal("supplement probe reads the typed column: Option C reserves it for the TOP-1 probe")
	}
}

// TestRankedCopiesPickIsKEVFirstFromPayload covers explain ranked_copies.
func TestRankedCopiesPickIsKEVFirstFromPayload(t *testing.T) {
	t.Parallel()

	want := "ORDER BY fact.priority_score DESC, (COALESCE(ranked_support.payload->>'known_exploited', 'false') = 'true') DESC, fact.has_payload_finding_id DESC, fact.fact_id ASC"
	for name, query := range map[string]string{
		"cve":      ExplainFindingUngrantedByKeyQuery[explainKeyCVE],
		"advisory": ExplainFindingUngrantedByKeyQuery[explainKeyAdvisory],
		"identity": ExplainFindingIdentityFirstQuery,
	} {
		if got := strings.Count(query, want); got != 1 {
			t.Errorf("%s: ranked_copies KEV-first orders = %d, want 1", name, got)
		}
	}
}

// TestExplainOperatorLateralsStayFrozen proves no explain operator lateral
// gained a KEV term.
func TestExplainOperatorLateralsStayFrozen(t *testing.T) {
	t.Parallel()

	for name, stmt := range map[string]string{
		"supports list lateral":    supportsListOverrideLateral,
		"supports explain lateral": supportsExplainOverrideLateral,
	} {
		folded := kevFoldSQL(stmt)
		aliasedFact := "fact.priority_score DESC, fact.has_payload_finding_id DESC, fact.fact_id ASC"
		aliasedOp := "operator.priority_score DESC, operator.has_payload_finding_id DESC, operator.fact_id ASC"
		switch {
		case strings.Contains(folded, aliasedFact), strings.Contains(folded, aliasedOp):
		default:
			t.Errorf("%s: lost the frozen operator order:\n%s", name, stmt)
		}
		if strings.Contains(stmt, "known_exploited") {
			t.Errorf("%s: carries known_exploited: operator picks stay frozen", name)
		}
	}
}

// TestGroupedSupportsAndImageSourcePickCoalescesKnownExploited pins #12366's
// NULLS-FIRST guard on grouped inventory supports and image queries: without
// COALESCE(..., 'false'), a row missing known_exploited or carrying JSON null
// evaluates to NULL, which sorts ahead of TRUE under known_exploited DESC.
func TestGroupedSupportsAndImageSourcePickCoalescesKnownExploited(t *testing.T) {
	t.Parallel()

	const wantExpr = "(COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited"
	const badExpr = "(fact.payload->>'known_exploited' = 'true') AS known_exploited"
	supportsQ, err := groupedInventorySupportsQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventorySupportsQuery: %v", err)
	}
	imageQ, err := groupedInventoryImageQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventoryImageQuery: %v", err)
	}
	for name, sqlText := range map[string]string{
		"grouped supports CTE":   groupedSupportsCanonicalFactsCTE,
		"grouped supports query": supportsQ,
		"grouped image CTE":      groupedImageCanonicalFactsCTE,
		"grouped image query":    imageQ,
	} {
		if !strings.Contains(sqlText, wantExpr) {
			t.Errorf("%s: missing coalesced known_exploited projection %q", name, wantExpr)
		}
		if strings.Contains(sqlText, badExpr) {
			t.Errorf("%s: contains un-coalesced known_exploited projection %q (NULL sorts first under DESC)", name, badExpr)
		}
		if got := strings.Count(kevFoldSQL(sqlText), kevFirstOrder); got != 1 {
			t.Errorf("%s: source picks with KEV-first order = %d, want 1", name, got)
		}
	}
}
