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
// dynamic winners builder), with a deterministic KEV-first tie-break in every
// list pick at the priority_score saturation.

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

func TestListWinnerPickBreaksScoreTiesByKEVFirst(t *testing.T) {
	t.Parallel()
	// The legacy source_winners DISTINCT ON pick breaks priority-score ties
	// KEV-first, deterministically, at the 100 saturation. The supports and
	// image reads derive the pick from this text, so one assertion covers
	// all three; the operator-overrides pick has no KEV signal (operator
	// suppression facts carry no known_exploited) and stays unchanged.
	folded := strings.Join(strings.Fields(ListFindingsQuery), " ")
	if got := strings.Count(folded, "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("winner picks with a KEV-first tie-break = %d, want 1 (source winners only)", got)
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
	// finding_id is unique, so the page stays deterministic; KEV-first lives
	// in the picks. Only the WHERE predicates are conditional.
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
