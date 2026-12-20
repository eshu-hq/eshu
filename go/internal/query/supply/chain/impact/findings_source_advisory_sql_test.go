// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// #11103/#11116: every advisory_id filter must also match a canonical-CVE
// winner whose provenance.advisory_group_members carries the source id.
// The ? arm must use the exact indexed expression
// (payload #> '{provenance,advisory_group_members}') with no COALESCE
// wrapper, because only that expression matches the supports GIN index (proven on
// live PG 18.7: COALESCE falls back to Seq Scan).

func TestSourceAdvisoryWideningSQLShape(t *testing.T) {
	t.Parallel()

	grouped, err := groupedInventoryQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventoryQuery: %v", err)
	}
	groupedSupp, err := groupedInventorySupplementQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventorySupplementQuery: %v", err)
	}
	built, _ := BuildListFindingsFromWinnersQuery(
		FindingFilter{AdvisoryID: "GHSA-xxxx-yyyy-zzzz", RepositoryID: "repository:r1", Limit: 10},
		time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC),
	)

	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"winners list static", ListFindingsFromWinnersQuery, "($7 = '' OR w.advisory_id = $7 OR (w.payload #> '{provenance,advisory_group_members}') ? $7)"},
		{"winners list built", built, "OR (w.payload #> '{provenance,advisory_group_members}') ?"},
		{"fact list split", ListFindingsQuery, "($7 = '' OR fact.payload->>'advisory_id' = $7 OR (fact.payload #> '{provenance,advisory_group_members}') ? $7)"},
		{"supports list", ListFindingsFromSupportsQuery, "OR (fact.payload #> '{provenance,advisory_group_members}') ?"},
		{"fact aggregates", AggregateCombinedCountQuery, "($6 = '' OR fact.payload->>'advisory_id' = $6 OR (fact.payload #> '{provenance,advisory_group_members}') ? $6)"},
		{"supports aggregates", AggregateSupportsCombinedCountQuery, "OR (fact.payload #> '{provenance,advisory_group_members}') ?"},
		{"winners aggregates", AggregateWinnersCombinedCountQuery, "($6 = '' OR w.advisory_id = $6 OR (w.payload #> '{provenance,advisory_group_members}') ? $6)"},
		{"grouped winners", grouped, "($6 = '' OR w.advisory_id = $6 OR (w.payload #> '{provenance,advisory_group_members}') ? $6)"},
		{"grouped supplement branch B", groupedSupp, "OR (w.payload #> '{provenance,advisory_group_members}') ?"},
		{"aggregate supplement CTE", aggregateSupplementFindingsCTE, "($6 = '' OR w.advisory_id = $6 OR (w.payload #> '{provenance,advisory_group_members}') ? $6)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(tc.sql, tc.want) {
				t.Errorf("SQL missing widened arm %q", tc.want)
			}
			if !regexp.MustCompile(`\([^()]*advisory_id[^()]*OR \([^()]*advisory_group_members[^()]*\) \? [^()]*\)`).MatchString(tc.sql) {
				t.Errorf("SQL widened OR clause is not wrapped in outer parentheses")
			}
			if strings.Contains(tc.sql, "COALESCE(w.payload #>") || strings.Contains(tc.sql, "COALESCE(fact.payload #>") {
				t.Errorf("SQL wraps the members expression in COALESCE, which the GIN index cannot match")
			}
		})
	}
}
