// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// H2 lane-split contract, claim and guard surface (#11520): what the
// hot/cold lane split must NOT change on the queue-claim and statement-guard
// surface. All GREEN on base. The LIMIT half of the claim bound is pinned by
// TestClaimBatchQueryStaysBatchBounded; this file pins the ORDER BY half and
// both fences, plus the per-statement timeout wiring.

// TestH2ClaimOrderByUntouched pins the claim ORDER BYs H2 must not reorder:
// the representative window (claimed/running first, then updated_at), the
// fairness window, and the source-heads window. Any claim order over the
// same inputs converges to the same graph, so an ordering regression is
// invisible to graph truth — these pins are the only thing that catches it.
func TestH2ClaimOrderByUntouched(t *testing.T) {
	t.Parallel()

	// The query embeds comments that name historical shapes (e.g.
	// "ORDER BY ... LIMIT 1"), so strip line comments before pinning: only
	// live clauses may satisfy the bound.
	uncommented := regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(reducerqueue.ClaimReducerWorkBatchQuery, "")
	for _, want := range []string{
		// Single-sort representative + fairness window (#12919 PR 3b, #12991):
		// expired claimed/running holds win same_rn via array_agg FILTER
		// over w_fairsame, with priority-0 and deployment_mapping sorting ahead.
		"(array_agg(base.work_item_id) FILTER (WHERE claimed_running_first = 0) OVER w_fairsame)[1]",
		"ORDER BY is_search_doc ASC, conflict_producer_rank ASC, updated_at ASC, work_item_id ASC",
	} {
		if !strings.Contains(uncommented, want) {
			t.Fatalf("batch claim query lost its ordering %q:\n%s", want, reducerqueue.ClaimReducerWorkBatchQuery)
		}
	}
}

// TestH2ClaimFencesUntouched pins the two fences H2 must not move. The
// representative fence admits exactly one row per conflict key; the
// live-lease fence drops representatives another live claim owns. The fan-out
// state write stays fenced on the pass's own item (owner, live lease,
// attempt), so a lost lease fails instead of writing another worker's row.
func TestH2ClaimFencesUntouched(t *testing.T) {
	t.Parallel()

	fence := reducerqueue.ReducerClaimLiveFenceKeysCTE()
	for _, want := range []string{
		"live_fence_keys AS MATERIALIZED",
		"status IN ('claimed', 'running')",
		"work_item_id",
	} {
		if !strings.Contains(fence, want) {
			t.Fatalf("live-lease fence lost %q:\n%s", want, fence)
		}
	}
	// #11941 Wave 11B-PR1 projects claim_until in live_fence_keys' SELECT
	// list for downstream inflight tallies; the WHERE predicate itself must
	// still never exclude expired holds (#11916).
	_, fenceWhere, hasWhere := strings.Cut(fence, "WHERE ")
	if !hasWhere {
		t.Fatalf("live-lease fence missing WHERE clause:\n%s", fence)
	}
	if strings.Contains(fenceWhere, "claim_until") {
		t.Fatalf("live-lease fence WHERE clause must not exclude expired holds (#11916):\n%s", fence)
	}
	reps := reducerqueue.ReducerClaimBatchRepresentativeCTEs()
	for _, want := range []string{
		"reps.same_rn = 1",
		"live_fence_keys",
		"lfk.holder_work_item_id = base.work_item_id",
		"AND reps.not_live_fenced",
	} {
		if !strings.Contains(reps, want) {
			t.Fatalf("representative fence lost %q", want)
		}
	}
	state := recordSupplyChainImpactFanOutStateQuery
	for _, want := range []string{
		"lease_owner = $3",
		"claim_until > clock_timestamp()",
		"last_attempt_at = $4",
		"stage = 'reducer'",
	} {
		if !strings.Contains(state, want) {
			t.Fatalf("fan-out state write lost its lease fence %q", want)
		}
	}
}

// TestH2HolderGuardBounded pins the 10s per-statement guard H2 must keep on
// every holder statement: the bound itself, and the wiring that makes the
// timeout the FIRST statement of the read transaction, before the readiness
// check and the holder read, so a regressed plan can pin a connection and a
// snapshot for at most 10s on ANY arm of the split.
func TestH2HolderGuardBounded(t *testing.T) {
	t.Parallel()

	if supplyChainImpactFanOutReadTimeout != 10*time.Second {
		t.Fatalf("holder read timeout = %v, want 10s (the per-statement guard H2 must keep)", supplyChainImpactFanOutReadTimeout)
	}
	if !strings.Contains(setSupplyChainImpactFanOutReadTimeoutQuery, "statement_timeout") {
		t.Fatalf("guard query does not set statement_timeout:\n%s", setSupplyChainImpactFanOutReadTimeoutQuery)
	}

	fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{},                                     // statement_timeout
		{rows: [][]any{{"force_custom_plan"}}}, // plan_cache_mode
		{rows: [][]any{{"scope-a"}}},           // holder read
	}}
	store := SupplyChainImpactFanOutStore{
		Beginner: massProbeBeginner{massProbeTx{fake}},
		DB:       fake,
	}
	got, err := store.FindHolderScopes(context.Background(), "own", []string{"CVE-2026-1"})
	if err != nil {
		t.Fatalf("FindHolderScopes() error = %v", err)
	}
	if len(got) != 1 || got[0] != "scope-a" {
		t.Fatalf("FindHolderScopes() = %v, want [scope-a]", got)
	}
	if len(fake.execs) == 0 || fake.execs[0].query != setHolderKeyRangeSnapshotQuery {
		t.Fatalf("first exec = %+v, want the read-only snapshot %q", fake.execs, setHolderKeyRangeSnapshotQuery)
	}
	if len(fake.queries) != 3 {
		t.Fatalf("holder read ran %d statements, want 3 (timeout, plan_mode, holder)", len(fake.queries))
	}
	if !strings.Contains(fake.queries[0].query, "statement_timeout") {
		t.Fatalf("first statement = %q, want the statement timeout", fake.queries[0].query)
	}
	if len(fake.queries[0].args) != 1 || fake.queries[0].args[0] != "10000ms" {
		t.Fatalf("guard args = %v, want [10000ms]", fake.queries[0].args)
	}
	if fake.queries[1].query != setHolderKeyRangePlanModeQuery {
		t.Fatalf("second statement = %q, want plan_cache_mode", fake.queries[1].query)
	}
	if fake.queries[2].query != FindSupplyChainImpactHolderOpenKeyRangeQuery {
		t.Fatal("holder read is not FindSupplyChainImpactHolderOpenKeyRangeQuery: the guard test must run the statement it guards")
	}
}
