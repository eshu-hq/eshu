// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func testKEVReachabilityReadAt() time.Time {
	return time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
}

// Lane 2A sibling surface (#12259): kev and reachability filters on the
// impact-findings list reads (legacy, supports, image, static winners and the
// dynamic winners builder) as rank filters on the picked row. Per the arbiter
// ruling on #12350 (RULING1) the picks keep the pre-existing order (no
// KEV-first tie-break).

func TestListQueriesFilterPickedRowByKEVAndReachability(t *testing.T) {
	t.Parallel()
	kev := "($31 = '' OR known_exploited = ($31 = 'true'))"
	partitions := []string{
		"($32 = 'reachable' AND reachability_state = 'reachable')",
		"($32 = 'unreachable' AND reachability_state = 'not_called')",
		"($32 = 'unknown' AND reachability_state NOT IN ('reachable', 'not_called'))",
	}
	for name, query := range map[string]string{
		"legacy list":   ListFindingsQuery,
		"supports list": ListFindingsFromSupportsQuery,
		"image list":    ListFindingsFromSupportsImageQuery,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(query, kev) {
				t.Fatalf("query never filters the picked row by KEV:\nwant %s", kev)
			}
			for _, partition := range partitions {
				if !strings.Contains(query, partition) {
					t.Fatalf("query never partitions reachability %q", partition)
				}
			}
		})
	}
}

func TestListWinnerPickSourceKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()
	// #12366 supersedes the #12350 RULING1 freeze for source picks only:
	// every list source pick ranks known_exploited DESC between
	// priority_score and has_payload_finding_id exactly once; the operator
	// pick (legacy CTE or supports lateral) keeps the frozen order exactly
	// once. Removing KEV from a source pick or adding it to the operator
	// pick must fail this test (symmetric mutation pin). The supports and
	// image reads derive their picks from the legacy text, so asserting
	// all three covers every list pick.
	const kevOrder = "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"
	const legacyOrder = "priority_score DESC, has_payload_finding_id DESC, fact_id ASC"
	for name, tc := range map[string]struct {
		query      string
		wantLegacy int
	}{
		// Legacy keeps the operator DISTINCT ON pick; supports and image
		// replace it with the aliased lateral probe (fact.* order), so the
		// unaliased legacy order appears zero times there.
		"legacy list":   {ListFindingsQuery, 1},
		"supports list": {ListFindingsFromSupportsQuery, 0},
		"image list":    {ListFindingsFromSupportsImageQuery, 0},
	} {
		folded := strings.Join(strings.Fields(tc.query), " ")
		if got := strings.Count(folded, kevOrder); got != 1 {
			t.Fatalf("%s source picks with the KEV-first order = %d, want 1", name, got)
		}
		if got := strings.Count(folded, legacyOrder); got != tc.wantLegacy {
			t.Fatalf("%s unaliased frozen-order picks = %d, want %d", name, got, tc.wantLegacy)
		}
		if got := strings.Count(folded, "fact.priority_score DESC, fact.has_payload_finding_id DESC, fact.fact_id ASC"); tc.wantLegacy == 0 && got != 1 {
			t.Fatalf("%s operator laterals with the frozen order = %d, want 1", name, got)
		}
		if strings.Contains(folded, "fact.known_exploited DESC") {
			t.Fatalf("%s operator pick ranks by KEV: operator picks stay frozen", name)
		}
	}
}

func TestStaticWinnersListFiltersByKEVAndReachability(t *testing.T) {
	t.Parallel()
	query := ListFindingsFromWinnersQuery
	if !strings.Contains(query, "$31 = ''") || !strings.Contains(query, "known_exploited") {
		t.Fatalf("static winners list never filters by KEV on $31")
	}
	for _, partition := range []string{"= 'reachable'", "= 'not_called'", "NOT IN ('reachable', 'not_called')"} {
		if !strings.Contains(query, partition) {
			t.Fatalf("static winners list never partitions reachability %q on $32", partition)
		}
	}
	if !strings.Contains(query, "$32 = ''") {
		t.Fatalf("static winners list never admits the empty reachability filter on $32")
	}
	assertEveryBoundArgReferenced(t, query, 32)
}

func TestDynamicWinnersListFiltersByKEVAndReachabilityOnlyWhenSet(t *testing.T) {
	t.Parallel()
	plain := FindingFilter{Limit: 10, Sort: "priority_score_desc"}
	query, args := BuildListFindingsFromWinnersQuery(plain, testKEVReachabilityReadAt())
	// The page ORDER BY carries no KEV key by design: the composite winners
	// index serves (priority_score, finding_id) without a Sort step and
	// finding_id is unique, so the page stays deterministic; the picks keep
	// the legacy order too. Only the WHERE predicates are conditional.
	if strings.Contains(query, "known_exploited") {
		t.Fatalf("dynamic winners page ORDER BY must not key on KEV (composite-index Sort gate):\n%s", query)
	}
	if strings.Contains(query, "= ($") || strings.Contains(query, "reachability'->>'state'") {
		t.Fatalf("dynamic winners list emits KEV/reachability predicates without the filters:\n%s", query)
	}
	filtered := FindingFilter{Limit: 10, KEV: "true", Reachability: "unreachable"}
	fquery, fargs := BuildListFindingsFromWinnersQuery(filtered, testKEVReachabilityReadAt())
	if !strings.Contains(fquery, "= ($") {
		t.Fatalf("dynamic winners list never filters by KEV when set:\n%s", fquery)
	}
	if !strings.Contains(fquery, "NOT IN ('reachable', 'not_called')") {
		t.Fatalf("dynamic winners list never partitions reachability when set:\n%s", fquery)
	}
	if len(fargs) != len(args)+2 {
		t.Fatalf("dynamic winners list binds %d args with filters set, want %d (two more than unset)", len(fargs), len(args)+2)
	}
	assertEveryBoundArgReferenced(t, fquery, len(fargs))
}

func TestDynamicWinnersReachabilityPredicateIsOneOperand(t *testing.T) {
	t.Parallel()
	// The dynamic winners WHERE joins every predicate with AND, so the
	// reachability OR group must be one parenthesized operand. Without the
	// outer parentheses Postgres reduces `A AND B AND (X) OR (Y) OR (Z) AND
	// C` to a single OR arm, discarding the repository, grant, suppression
	// and profile predicates on the default winners list route.
	for name, filter := range map[string]FindingFilter{
		"repository id": {Limit: 10, Sort: "priority_score_desc", RepositoryID: "repo-a", Reachability: "unreachable"},
		"grant":         {Limit: 10, Sort: "priority_score_desc", AllowedRepositoryIDs: []string{"repo-a"}, Reachability: "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			query, args := BuildListFindingsFromWinnersQuery(filter, testKEVReachabilityReadAt())
			normal := normalizeSQL(query)
			if !strings.Contains(normal, "AND (($") {
				t.Fatalf("reachability OR group is not one parenthesized AND operand:\n%s", query)
			}
			if !strings.Contains(normal, "NOT IN ('reachable', 'not_called'))) AND") {
				t.Fatalf("reachability OR group does not close before the next AND operand:\n%s", query)
			}
			assertEveryBoundArgReferenced(t, query, len(args))
		})
	}
}

func TestListSupplementBranchBFiltersPickByKEVAndReachability(t *testing.T) {
	t.Parallel()
	// Branch B rule 4 (ruling decision 2): KEV and reachability apply to the
	// picked support, never to the candidate winner row.
	normal := normalizeSQL(ListFindingsFromWinnersSupplementQuery)
	for _, want := range []string{
		"($31 = '' OR source.known_exploited = ($31 = 'true'))",
		"($32 = 'reachable' AND source.reachability_state = 'reachable')",
	} {
		if !strings.Contains(normal, want) {
			t.Fatalf("list supplement branch_b lost %q", want)
		}
	}
	candidates := normal[strings.Index(normal, "b_candidates AS ("):strings.Index(normal, "branch_b AS (")]
	for _, banned := range []string{"known_exploited", "reachability_state"} {
		if strings.Contains(candidates, banned) {
			t.Fatalf("list supplement tests %q on the candidate winner row; rank filters belong to the pick", banned)
		}
	}
}

type kevReachabilityListFakeStore struct {
	queries []string
	args    [][]any
}

func (q *kevReachabilityListFakeStore) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return &cov7StoreRows{rows: [][]any{{"f-1", "high", []byte(`{}`)}}}, nil
}

func (*kevReachabilityListFakeStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return nil
}

func (*kevReachabilityListFakeStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, errKEVReachabilityNoSnapshot
}

func TestListStoreBindsKEVAndReachability(t *testing.T) {
	t.Parallel()
	probe := &kevReachabilityListFakeStore{}
	store := NewPostgresFindingStoreWithReadStore(probe, false)
	filter := FindingFilter{
		RepositoryID: "repo-1",
		Limit:        11,
		KEV:          "false",
		Reachability: "unknown",
	}
	if _, err := store.ListSupplyChainImpactFindings(context.Background(), filter); err != nil {
		t.Fatalf("list = %v", err)
	}
	if len(probe.args) != 1 {
		t.Fatalf("list issued %d statements, want one", len(probe.args))
	}
	args := probe.args[0]
	if len(args) != 32 {
		t.Fatalf("list bound %d args, want 32 ($1-$30 plus kev $31 and reachability $32)", len(args))
	}
	if args[30] != "false" || args[31] != "unknown" {
		t.Fatalf("kev/reachability args = %#v/%#v, want false/unknown", args[30], args[31])
	}
}
