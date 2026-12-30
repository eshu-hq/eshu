// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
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
	state := RecordSupplyChainImpactFanOutStateQuery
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

	if pgshared.FanOutReadTimeout != 10*time.Second {
		t.Fatalf("holder read timeout = %v, want 10s (the per-statement guard H2 must keep)", pgshared.FanOutReadTimeout)
	}
	if !strings.Contains(pgshared.SetFanOutReadTimeoutQuery, "statement_timeout") {
		t.Fatalf("guard query does not set statement_timeout:\n%s", pgshared.SetFanOutReadTimeoutQuery)
	}

	fakeExec := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{},                                     // statement_timeout
		{Data: [][]any{{"force_custom_plan"}}}, // plan_cache_mode
		{Data: [][]any{{"scope-a"}}},           // holder read
	}}
	store := SupplyChainImpactFanOutStore{
		Beginner: massProbeBeginner{massProbeTx{fakeExec}},
		DB:       fakeExec,
	}
	got, err := store.FindHolderScopes(context.Background(), "own", []string{"CVE-2026-1"})
	if err != nil {
		t.Fatalf("FindHolderScopes() error = %v", err)
	}
	if len(got) != 1 || got[0] != "scope-a" {
		t.Fatalf("FindHolderScopes() = %v, want [scope-a]", got)
	}
	if len(fakeExec.Execs) == 0 || fakeExec.Execs[0].Query != SetHolderKeyRangeSnapshotQuery {
		t.Fatalf("first exec = %+v, want the read-only snapshot %q", fakeExec.Execs, SetHolderKeyRangeSnapshotQuery)
	}
	if len(fakeExec.Queries) != 3 {
		t.Fatalf("holder read ran %d statements, want 3 (timeout, plan_mode, holder)", len(fakeExec.Queries))
	}
	if !strings.Contains(fakeExec.Queries[0].Query, "statement_timeout") {
		t.Fatalf("first statement = %q, want the statement timeout", fakeExec.Queries[0].Query)
	}
	if len(fakeExec.Queries[0].Args) != 1 || fakeExec.Queries[0].Args[0] != "10000ms" {
		t.Fatalf("guard args = %v, want [10000ms]", fakeExec.Queries[0].Args)
	}
	if fakeExec.Queries[1].Query != SetHolderKeyRangePlanModeQuery {
		t.Fatalf("second statement = %q, want plan_cache_mode", fakeExec.Queries[1].Query)
	}
	if fakeExec.Queries[2].Query != FindSupplyChainImpactHolderOpenKeyRangeQuery {
		t.Fatal("holder read is not FindSupplyChainImpactHolderOpenKeyRangeQuery: the guard test must run the statement it guards")
	}
}
