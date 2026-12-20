// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Lane 2A (#12259) failing-first: kev and reachability filters across the
// count/inventory aggregate reads as rank filters on the picked row. Per the
// arbiter ruling on #12350 (RULING1) the picks keep the pre-existing order
// (no KEV-first tie-break).

func TestParseKEVFilter(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw     string
		want    string
		wantErr bool
	}{
		"empty disables": {raw: "", want: ""},
		"true":           {raw: "true", want: "true"},
		"false":          {raw: "false", want: "false"},
		"yes rejected":   {raw: "yes", wantErr: true},
		"one rejected":   {raw: "1", wantErr: true},
		"TRUE rejected":  {raw: "TRUE", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest("GET", "/x?kev="+tc.raw, nil)
			got, err := ParseKEVFilter(req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseKEVFilter(%q) = %q, want an error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseKEVFilter(%q) error = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseKEVFilter(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseReachabilityFilter(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw     string
		want    string
		wantErr bool
	}{
		"empty disables":     {raw: "", want: ""},
		"reachable":          {raw: "reachable", want: "reachable"},
		"unreachable":        {raw: "unreachable", want: "unreachable"},
		"unknown":            {raw: "unknown", want: "unknown"},
		"Reachable rejected": {raw: "Reachable", wantErr: true},
		"deployed rejected":  {raw: "deployed", wantErr: true},
		"notcalled rejected": {raw: "not_called", wantErr: true},
		"bool rejected":      {raw: "true", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest("GET", "/x?reachability="+tc.raw, nil)
			got, err := ParseReachabilityFilter(req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseReachabilityFilter(%q) = %q, want an error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseReachabilityFilter(%q) error = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseReachabilityFilter(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestAggregateQueriesFilterByKEVAndReachability(t *testing.T) {
	t.Parallel()
	kev := "($27 = '' OR fact.known_exploited = ($27 = 'true'))"
	// The coarse partition: reachable admits only state='reachable',
	// unreachable only state='not_called', unknown everything else.
	partitions := []string{
		"($28 = 'reachable' AND fact.reachability_state = 'reachable')",
		"($28 = 'unreachable' AND fact.reachability_state = 'not_called')",
		"($28 = 'unknown' AND fact.reachability_state NOT IN ('reachable', 'not_called'))",
	}
	queries := map[string]string{
		"legacy count":   AggregateCombinedCountQuery,
		"supports count": AggregateSupportsCombinedCountQuery,
		"image count":    AggregateSupportsImageCombinedCountQuery,
	}
	for name, query := range queries {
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

func TestAggregateWinnersQueriesFilterByKEVAndReachability(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"winners count":    AggregateWinnersCombinedCountQuery,
		"supplement count": AggregateSupplementCombinedCountQuery,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(query, "$27 = ''") || !strings.Contains(query, "known_exploited") {
				t.Fatalf("winners query never filters by KEV on $27")
			}
			for _, partition := range []string{"= 'reachable'", "= 'not_called'", "NOT IN ('reachable', 'not_called')"} {
				if !strings.Contains(query, partition) {
					t.Fatalf("winners query never partitions reachability %q on $28", partition)
				}
			}
			if !strings.Contains(query, "$28 = ''") {
				t.Fatalf("winners query never admits the empty reachability filter on $28")
			}
			// Branch B rule 4 (ruling decision 2): the supplement's KEV and
			// reachability rank filters apply to the picked support, so the
			// predicates must sit on the branch_b slice. Asserting on the
			// whole statement cannot distinguish the branches: the winners
			// CTE (branch A) already carries $27/$28, so a deleted branch_b
			// insertion would sail through a whole-text assertion.
			if name == "supplement count" {
				normal := normalizeSQL(query)
				head, tail, found := strings.Cut(normal, "branch_b AS (")
				if !found {
					t.Fatalf("supplement count has no branch_b CTE")
				}
				for _, want := range []string{
					"($27 = '' OR source.known_exploited = ($27 = 'true'))",
					"($28 = 'reachable' AND source.reachability_state = 'reachable')",
				} {
					if !strings.Contains(tail, want) {
						t.Fatalf("supplement branch_b lost %q", want)
					}
					if strings.Contains(head, want) {
						t.Fatalf("supplement branch_b predicate %q leaks into the pre-branch_b text; the assertion no longer isolates the pick", want)
					}
				}
			}
		})
	}
}

func TestAggregateInventoryBindsLimitOffsetAfterFilters(t *testing.T) {
	t.Parallel()
	if !strings.Contains(InventoryQueryTemplate, "LIMIT $29 OFFSET $30") {
		t.Fatalf("flat inventory template does not bind limit/offset at $29/$30")
	}
	if !strings.Contains(AggregateWinnersInventoryQueryTemplate, "LIMIT $29 OFFSET $30") {
		t.Fatalf("winners inventory template does not bind limit/offset at $29/$30")
	}
}

func TestAggregateWinnerPickSourceKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()
	// #12366 supersedes the #12350 RULING1 freeze for source picks only:
	// the source DISTINCT ON ranks known_exploited DESC between
	// priority_score and has_payload_finding_id exactly once, while the
	// operator-overrides pick (and the supports lateral) keeps the legacy
	// order exactly once. Removing KEV from the source pick or adding it
	// to the operator pick must fail this test (symmetric mutation pin).
	const kevOrder = "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"
	const legacyOrder = "priority_score DESC, has_payload_finding_id DESC, fact_id ASC"
	folded := strings.Join(strings.Fields(AggregateCanonicalFactsCTE), " ")
	if got := strings.Count(folded, kevOrder); got != 1 {
		t.Fatalf("legacy source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(folded, legacyOrder); got != 1 {
		t.Fatalf("legacy operator picks with the frozen order = %d, want 1", got)
	}
	supports := strings.Join(strings.Fields(AggregateSupportsCanonicalFactsCTE), " ")
	if got := strings.Count(supports, kevOrder); got != 1 {
		t.Fatalf("supports source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(supports, "fact.priority_score DESC, fact.has_payload_finding_id DESC, fact.fact_id ASC"); got != 1 {
		t.Fatalf("supports operator laterals with the frozen order = %d, want 1", got)
	}
	if strings.Contains(supports, "fact.known_exploited DESC") {
		t.Fatal("supports operator lateral ranks by KEV: operator picks stay frozen")
	}
}

type kevReachabilityFakeQueryer struct {
	queries []string
	args    [][]any
	row     db.Row
}

func (q *kevReachabilityFakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return &cov7StoreRows{}, nil
}

func (q *kevReachabilityFakeQueryer) QueryRowContext(_ context.Context, query string, args ...any) db.Row {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return q.row
}

func (*kevReachabilityFakeQueryer) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, errKEVReachabilityNoSnapshot
}

type kevReachabilitySnapshotError struct{}

func (kevReachabilitySnapshotError) Error() string {
	return "snapshot unused on the kev/reachability aggregate path"
}

var errKEVReachabilityNoSnapshot = kevReachabilitySnapshotError{}

func TestAggregateStoreBindsKEVAndReachability(t *testing.T) {
	t.Parallel()
	probe := &kevReachabilityFakeQueryer{row: aggregateSupportsCountRow()}
	store := NewPostgresAggregateStoreWithReadStore(probe, false)
	filter := AggregateFilter{KEV: "true", Reachability: "reachable"}
	if _, err := store.CountSupplyChainImpactFindings(context.Background(), filter); err != nil {
		t.Fatalf("count = %v", err)
	}
	if len(probe.queries) != 1 {
		t.Fatalf("count issued %d statements, want one", len(probe.queries))
	}
	args := probe.args[0]
	if len(args) != 28 {
		t.Fatalf("count bound %d args, want 28 ($1-$26 plus kev $27 and reachability $28)", len(args))
	}
	if args[26] != "true" || args[27] != "reachable" {
		t.Fatalf("kev/reachability args = %#v/%#v, want true/reachable", args[26], args[27])
	}

	invProbe := &kevReachabilityFakeQueryer{}
	invStore := NewPostgresAggregateStoreWithReadStore(invProbe, false)
	if _, err := invStore.SupplyChainImpactInventory(context.Background(), filter, InventoryByStatus, 10, 0); err != nil {
		t.Fatalf("inventory = %v", err)
	}
	invArgs := invProbe.args[0]
	if len(invArgs) != 30 {
		t.Fatalf("inventory bound %d args, want 30", len(invArgs))
	}
	if invArgs[26] != "true" || invArgs[27] != "reachable" {
		t.Fatalf("inventory kev/reachability args = %#v/%#v, want true/reachable", invArgs[26], invArgs[27])
	}
	if invArgs[28] != 10 || invArgs[29] != 0 {
		t.Fatalf("inventory limit/offset args = %#v/%#v, want 10/0", invArgs[28], invArgs[29])
	}
}

func TestGroupedSupportsDerivationCarriesNoKEVBinds(t *testing.T) {
	t.Parallel()
	// The grouped inventory SQL (Lane 1D's file) binds 22 arguments and cannot
	// grow KEV/reachability predicates in this lane, so the grouped supports
	// derivation must stay free of $27/$28: grouped calls ignore the new
	// filters until that surface lands.
	for name, query := range map[string]string{
		"grouped supports": groupedSupportsCanonicalFactsCTE,
		"grouped image":    groupedImageCanonicalFactsCTE,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(query, "$27") || strings.Contains(query, "$28") {
				t.Fatalf("grouped derivation references filter binds the grouped store never binds")
			}
		})
	}
}
