// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReducerQueueClaimCanFilterByMultipleDomains(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 28, 14, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "code-graph-lane",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		ClaimDomains: []reducercontract.Domain{
			reducer.DomainSQLRelationshipMaterialization,
			reducer.DomainInheritanceMaterialization,
		},
	}

	_, claimed, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v, want nil", err)
	}
	if claimed {
		t.Fatal("Claim() claimed = true, want false from empty rows")
	}

	query := db.queries[0].query
	if !strings.Contains(query, "domain = ANY($2::text[])") {
		t.Fatalf("claim query missing domain allowlist predicate:\n%s", query)
	}
	want := []string{
		string(reducer.DomainSQLRelationshipMaterialization),
		string(reducer.DomainInheritanceMaterialization),
	}
	if got := db.queries[0].args[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("domain filter arg = %#v, want %#v", got, want)
	}
}

func TestClaimBatchCanFilterByMultipleDomains(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 28, 14, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "code-graph-lane",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		ClaimDomains: []reducercontract.Domain{
			reducer.DomainSQLRelationshipMaterialization,
			reducer.DomainInheritanceMaterialization,
		},
	}

	if _, err := queue.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v, want nil", err)
	}

	query := db.queries[0].query
	if !strings.Contains(query, "domain = ANY($2::text[])") {
		t.Fatalf("batch claim query missing domain allowlist predicate:\n%s", query)
	}
	// Pre-rank-once-rewrite (#3624 Track 2), the domain allowlist was
	// re-applied at each correlated "same" representative-picker call site
	// ("same.domain = ANY($2::text[])"). The rewrite applies the allowlist
	// exactly once in base's WHERE clause; every downstream representative
	// CTE (reps_ranked, reps) derives from base, and the conflict-key
	// representative is the reps.same_rn = 1 row selected in the candidate CTE,
	// so a domain-filtered row can never become a representative in the first
	// place — re-checking the filter there would be redundant, not a lost
	// guarantee. Confirm the shapes that make the single base-level filter
	// binding for the representative: reps_ranked derives from base's
	// readiness-filtered rows, and the representative is the reps.same_rn = 1
	// row (no separate correlated same-representative subquery).
	for _, want := range []string{
		"reps_ranked AS MATERIALIZED (",
		"FROM base\n",
		"\n    WHERE readiness_ok\n",
		"WHERE reps.same_rn = 1",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing rank-once representative %q deriving from the domain-filtered base:\n%s", want, query)
		}
	}
	want := []string{
		string(reducer.DomainSQLRelationshipMaterialization),
		string(reducer.DomainInheritanceMaterialization),
	}
	if got := db.queries[0].args[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("domain filter arg = %#v, want %#v", got, want)
	}
}

// TestClaimBatchLiveFenceKeysStayGlobalAcrossDomains pins #10935: the
// once-per-claim live-lease fence set must NOT carry the $2 domain
// predicate even when the claim itself is domain-filtered. The fence keys
// on (conflict_domain, ckey), not domain — a live holder in one deployment
// must fence a candidate sharing that key in another, and the locked-CTE
// EvalPlanQual recheck covers row-self arms only, so a scoped fence would
// surface as a 23505 batch abort instead of a skipped candidate.
func TestClaimBatchLiveFenceKeysStayGlobalAcrossDomains(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 28, 14, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "code-graph-lane",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		ClaimDomains: []reducercontract.Domain{
			reducer.DomainSQLRelationshipMaterialization,
			reducer.DomainInheritanceMaterialization,
		},
	}

	if _, err := queue.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v, want nil", err)
	}

	query := db.queries[0].query
	fenceBody := cteBody(query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
	if fenceBody == "" {
		t.Fatalf("batch claim query missing live_fence_keys CTE:\n%s", query)
	}
	for _, want := range []string{
		"work_item_id",
		"domain",
		"conflict_domain",
		"(COALESCE(conflict_key, scope_id) || '') AS ckey",
		"claim_until",
		"reducer_source_system",
		"WHERE stage = 'reducer'",
		"AND status IN ('claimed', 'running')",
	} {
		if !strings.Contains(fenceBody, want) {
			t.Fatalf("live_fence_keys CTE body missing fence predicate %q:\n%s", want, fenceBody)
		}
	}
	_, fenceWhere, hasWhere := strings.Cut(fenceBody, "WHERE ")
	if !hasWhere {
		t.Fatalf("live_fence_keys CTE missing WHERE clause:\n%s", fenceBody)
	}
	for _, forbidden := range []string{"claim_until", "$2", "ANY(", "domain ="} {
		if strings.Contains(fenceWhere, forbidden) {
			t.Fatalf("live_fence_keys CTE WHERE clause must stay global across domains and cover expired holds (#11916), found %q:\n%s", forbidden, fenceBody)
		}
	}
}
