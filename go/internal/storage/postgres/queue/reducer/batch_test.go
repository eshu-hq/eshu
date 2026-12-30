// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
)

func TestClaimBatchValidationRejectsEmptyQueue(t *testing.T) {
	t.Parallel()

	q := ReducerQueue{}
	_, err := q.ClaimBatch(context.Background(), 5)
	if err == nil {
		t.Fatal("ClaimBatch() with zero-value queue should fail validation")
	}
}

func TestAckBatchValidationRejectsEmptyQueue(t *testing.T) {
	t.Parallel()

	q := ReducerQueue{}
	err := q.AckBatch(context.Background(), []reducercontract.Intent{{IntentID: "test"}}, nil)
	if err == nil {
		t.Fatal("AckBatch() with zero-value queue should fail validation")
	}
}

func TestAckBatchEmptyIsNoop(t *testing.T) {
	t.Parallel()

	q := ReducerQueue{
		database:      &fakeExecQueryer{},
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
	}

	err := q.AckBatch(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("AckBatch(nil) error = %v, want nil", err)
	}
}

func TestAckBatchClearsProvenanceEdgeIdentityUpgradeFence(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	containerQuery, _ := AckContainerImageIdentityReducerWorkBatchQuery(
		now,
		"upgrade-worker",
		[]reducercontract.Intent{{
			IntentID:   "container-upgrade",
			Domain:     reducer.DomainContainerImageIdentity,
			ClaimEpoch: 1,
		}},
		[]string{"container-upgrade"},
	)
	for name, query := range map[string]string{
		"container image identity":   containerQuery,
		"package source correlation": AckReducerWorkBatchQuery(),
	} {
		if !strings.Contains(query, "provenance_edge_identity_upgrade_required = FALSE") {
			t.Fatalf("%s batch ACK does not clear the upgrade fence:\n%s", name, query)
		}
	}
}

func TestClaimBatchReturnsEmptyFromEmptyDB(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil}, // empty result set
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC) },
	}

	intents, err := q.ClaimBatch(context.Background(), 5)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	if len(intents) != 0 {
		t.Fatalf("ClaimBatch() returned %d intents from empty db, want 0", len(intents))
	}
}

func TestClaimBatchReturnsClaimedIntents(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"item-1", "scope-1", "gen-1", "code_call_materialization", 1, int64(0), now, now, now, []byte(`{"entity_key":"key-1","reason":"test","fact_id":"f1","source_system":"git"}`)},
				{"item-2", "scope-2", "gen-2", "code_call_materialization", 1, int64(0), now, now, now, []byte(`{"entity_key":"key-2","reason":"test","fact_id":"f2","source_system":"git"}`)},
			}},
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	intents, err := q.ClaimBatch(context.Background(), 5)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	if got, want := len(intents), 2; got != want {
		t.Fatalf("ClaimBatch() returned %d intents, want %d", got, want)
	}
	if intents[0].IntentID != "item-1" {
		t.Fatalf("intents[0].IntentID = %q, want %q", intents[0].IntentID, "item-1")
	}
	if intents[1].IntentID != "item-2" {
		t.Fatalf("intents[1].IntentID = %q, want %q", intents[1].IntentID, "item-2")
	}
}

func TestClaimBatchFencesSameConflictCandidates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	if _, err := q.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	query := db.queries[0].query
	for _, want := range []string{
		// The #4137 live-lease fence reads the once-per-claim
		// live_fence_keys set (#10630 step 2) instead of re-probing
		// fact_work_items once per representative (the per-row
		// correlated NOT EXISTS below is the removed shape; the
		// single-claim query keeps it — see
		// TestReducerQueueClaimAndBatchFenceOnConflictKey).
		"live_fence_keys AS MATERIALIZED (",
		"NOT EXISTS (",
		"FROM live_fence_keys",
		// #10916: the fence key reads base's snapshot of the same
		// conflict_domain / COALESCE(conflict_key, scope_id) pair when
		// reps_ranked derives not_live_fenced once from the live set;
		// source_heads and candidate then read that boolean.
		"lfk.conflict_domain = base.conflict_domain",
		"lfk.ckey = base.ckey",
		"AS not_live_fenced",
		// The pre-rewrite query selected the one representative per conflict key
		// with a correlated per-candidate-row subquery
		// (work_item_id = (SELECT same.work_item_id ... ORDER BY ... LIMIT 1)),
		// which re-scanned and re-gated the candidate set per row — the O(N^2)
		// cost the #3624 rank-once rewrite eliminates. The representative is now
		// the reps.same_rn = 1 row, derived alongside fair_same_rn from the
		// single w_fairsame window (#12919 PR 3b): an expired claimed/running
		// holder wins via array_agg FILTER (WHERE claimed_running_first = 0),
		// falling back to first_value(base.work_item_id) OVER w_fairsame.
		"reps.same_rn = 1",
		"(array_agg(base.work_item_id) FILTER (WHERE claimed_running_first = 0) OVER w_fairsame)[1]",
		"first_value(base.work_item_id) OVER w_fairsame",
		"w_fairsame AS (PARTITION BY base.conflict_domain, base.ckey",
		"ORDER BY is_search_doc ASC, conflict_producer_rank ASC, updated_at ASC, work_item_id ASC",
		// The rank-once rewrite (#3624) moves FOR UPDATE SKIP LOCKED to an
		// outer `locked` CTE that joins back to `candidate` by primary key
		// (window functions are forbidden at the same query level as FOR
		// UPDATE SKIP LOCKED, but are legal in the inner CTEs this level
		// joins against). "FOR UPDATE OF lock_target SKIP LOCKED" is the
		// same lease-safe skip-locked claim property, expressed with an
		// explicit lock target instead of an implicit single-relation lock.
		"FOR UPDATE OF lock_target SKIP LOCKED",
		// Because the lock now sits on lock_target (joined to the snapshot
		// candidate set by id) rather than directly on the predicate-bearing
		// candidate SELECT, the row-self lease/visibility/status predicates MUST
		// be re-applied on lock_target so PostgreSQL's Read Committed
		// EvalPlanQual recheck drops a row another worker claimed and committed
		// between our snapshot and this lock (otherwise its fresh lease is
		// overwritten — lease theft). See TestClaimBatchLockRecheckDropsConcurrentlyClaimedRow.
		"WHERE lock_target.stage = 'reducer'",
		"AND lock_target.status IN ('pending', 'retrying', 'claimed', 'running')",
		"AND (lock_target.claim_until IS NULL OR lock_target.claim_until <= $1)",
		// #6828: the lock recheck matches the base filter's stamp-clock
		// visibility; a Go-only recheck would reintroduce the skew flake.
		"AND (lock_target.visible_at IS NULL OR lock_target.visible_at <= $1 OR (lock_target.status = 'pending' AND lock_target.visible_at <= clock_timestamp()))",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing %q:\n%s", want, query)
		}
	}
	// #10630 step 2, #11916: the lease-fence predicate arms (stage, claimed/running
	// regardless of claim_until, carrying work_item_id for self-exclusion) live in
	// the live_fence_keys CTE body. Pinned scoped to the CTE body: the status text
	// legitimately appears in base and the in-flight tallies, so a whole-query
	// contains proves nothing about which CTE carries the fence set.
	fenceBody := cteBody(query, "live_fence_keys AS MATERIALIZED (", "reducer_source_inflight AS MATERIALIZED (")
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
	_, fenceWhere, _ := strings.Cut(fenceBody, "WHERE ")
	if strings.Contains(fenceWhere, "claim_until") {
		t.Fatalf("live_fence_keys CTE WHERE clause must not filter on claim_until (#11916):\n%s", fenceBody)
	}
	if got := strings.Count(stripSQLComments(query), "AND reps.not_live_fenced"); got != 2 {
		t.Fatalf("batch claim not_live_fenced fence count = %d, want 2 (source_heads and candidate)", got)
	}
	if got := strings.Count(stripSQLComments(query), "lfk.holder_work_item_id = base.work_item_id"); got != 1 {
		t.Fatalf("batch claim live-fence self-exclusion count = %d, want 1 (reps_ranked)", got)
	}
	// #6828 (F4, F5), #11941 Wave 11B-PR1: active_reducer_work consolidates the
	// active reducer scan once per claim (carrying the stamp-clock visibility
	// and lease expiry filters) and feeds stale_gate_rows and base.
	activeBody := cteBody(query, "active_reducer_work AS MATERIALIZED (", "stale_gate_rows AS MATERIALIZED")
	for _, want := range []string{
		"(status = 'pending' AND visible_at <= clock_timestamp())",
		"(claim_until IS NULL OR claim_until <= $1)",
	} {
		if !strings.Contains(activeBody, want) {
			t.Fatalf("active_reducer_work CTE body missing filter %q:\n%s", want, activeBody)
		}
	}
	if got := strings.Count(query, "(status = 'pending' AND visible_at <= clock_timestamp())"); got != 1 {
		t.Fatalf("stamp-clock visibility appears %d times, want 1 (active_reducer_work; locked carries the lock_target-aliased form)", got)
	}
}

// cteBody slices the body of the CTE that starts at startMarker from the
// shipped query, ending before endMarker. It scopes a pin to one CTE when
// the pinned text legitimately appears in several.
func cteBody(query, startMarker, endMarker string) string {
	start := strings.Index(query, startMarker)
	if start < 0 {
		return ""
	}
	rest := query[start:]
	end := strings.Index(rest, endMarker)
	if end < 0 {
		return rest
	}
	return rest[:end]
}

func TestClaimBatchOrdersSearchDocumentCatchupAfterGraphTruth(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	// The rank-once rewrite (#3624) computes the search-document deprioritization
	// flag exactly once in the base CTE (is_search_doc) instead of re-deriving a
	// `CASE WHEN same.domain = ...` at a correlated same-representative call site.
	searchRank := "CASE WHEN w.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS is_search_doc"
	if !strings.Contains(query, searchRank) {
		t.Fatalf("batch claim query missing search-document deprioritization rank:\n%s", query)
	}
	// The conflict-key representative (same_rn = 1) must deprioritize search
	// documents: w_fairsame orders by is_search_doc ASC, so a
	// non-search-document sibling outranks a search document on the same
	// conflict key and becomes the representative (both for claimed/running
	// holds via array_agg FILTER and for pending rows via first_value).
	for _, want := range []string{
		"w_fairsame AS (PARTITION BY base.conflict_domain, base.ckey",
		"ORDER BY is_search_doc ASC, conflict_producer_rank ASC, updated_at ASC, work_item_id ASC",
		"END AS same_rn,",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("same-conflict representative window missing search-document deprioritization order %q:\n%s", want, query)
		}
	}
	if !strings.Contains(query, "ORDER BY candidate.reclaim_rank ASC, gate_boost ASC, candidate.reducer_domain_priority ASC, candidate.reducer_source_inflight_count ASC, candidate.reducer_source_fair_rank ASC, candidate.reducer_domain_fair_rank ASC, candidate.reducer_domain_inflight_count ASC, candidate.updated_at ASC, candidate.work_item_id ASC") {
		t.Fatalf("batch claim query missing domain-priority and fairness ordering:\n%s", query)
	}
	// #10568 reserved search-doc slot: the claim carries a bounded
	// priority-1 bypass (one row per batch) in front of the ordering above,
	// because that ordering alone starves eshu_search_document behind any
	// priority-0 backlog deeper than the batch LIMIT. The pins below assert
	// the mechanism shape, not just the marker: the reserved arm filters to
	// priority-1 candidates and takes the oldest, the rest arm keeps the
	// pinned ordering byte-identical and fills LIMIT minus the reserved
	// take (falling back to the full LIMIT when nothing reserved), and the
	// two arms union without duplicating the reserved row.
	for _, want := range []string{
		"search_doc_reserved",
		"locked_search_doc_reserved AS",
		"WHERE candidate.reducer_domain_priority = 1",
		"ORDER BY candidate.reclaim_rank ASC, candidate.updated_at ASC, candidate.work_item_id ASC",
		"locked_rest AS",
		"WHERE search_doc_taken.work_item_id IS NULL",
		"LIMIT ($5 - (SELECT COUNT(*) FROM locked_search_doc_reserved))",
		"SELECT * FROM locked_search_doc_reserved",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing reserved search-doc slot fragment %q:\n%s", want, query)
		}
	}
	// The per-domain fairness rank (#3385) must round-robin ready domains so a
	// high-volume older backlog cannot starve a newer, lower-volume domain.
	if !strings.Contains(query, "AS reducer_domain_fair_rank") {
		t.Fatalf("batch claim query missing per-domain fairness rank:\n%s", query)
	}
}

func TestClaimBatchCanReclaimExpiredClaims(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	if _, err := q.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	query := db.queries[0].query
	for _, want := range []string{
		// Expired claimed/running holders enter the base candidate set...
		"status IN ('pending', 'retrying', 'claimed', 'running')",
		// ...only when their lease is unset or already expired (the reclaim gate)...
		"claim_until IS NULL OR claim_until <= $1",
		// ...and the #4137 rank-once representative order keeps the expired holder
		// the conflict-key representative (same_rn = 1) ahead of any pending sibling
		// via the claimed_running_first = 0 array_agg FILTER over w_fairsame.
		"CASE WHEN w.status IN ('claimed', 'running') THEN 0 ELSE 1 END AS claimed_running_first",
		"(array_agg(base.work_item_id) FILTER (WHERE claimed_running_first = 0) OVER w_fairsame)[1]",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing expired-claim reclaim predicate %q:\n%s", want, query)
		}
	}
}

func TestClaimBatchGatesAWSRelationshipsOnCanonicalCloudResourceReadiness(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 31, 10, 5, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	intents, err := queue.ClaimBatch(context.Background(), 5)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	if len(intents) != 0 {
		t.Fatalf("ClaimBatch() returned %d intents from empty db, want 0", len(intents))
	}

	query := db.queries[0].query
	if !queryHasBoundedReadinessRequirement(
		query,
		string(reducer.DomainAWSRelationshipMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
	) {
		t.Fatalf("batch claim query missing AWS relationship readiness requirement:\n%s", query)
	}
	// #10565 step 1: the readiness gate lives inline in base over the
	// active scan (work alias "w") as readiness_ok.
	if !queryHasPayloadReadinessLookup(query, "w", "readiness_req", "readiness_phase") {
		t.Fatalf("batch claim query missing AWS relationship payload readiness lookup:\n%s", query)
	}
	if !queryHasRankOnceRepresentativeReadinessGate(query, "w", "readiness_req", "readiness_phase") {
		t.Fatalf("batch claim query missing AWS relationship representative readiness lookup:\n%s", query)
	}
}

func TestClaimBatchCanFilterByDomain(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 28, 14, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "sql-lane",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		ClaimDomain:   reducer.DomainSQLRelationshipMaterialization,
	}

	if _, err := q.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	got, ok := db.queries[0].args[1].([]string)
	if !ok || len(got) != 1 || got[0] != string(reducer.DomainSQLRelationshipMaterialization) {
		t.Fatalf("domain filter arg = %#v, want [%q]", db.queries[0].args[1], reducer.DomainSQLRelationshipMaterialization)
	}
}

func TestClaimBatchPrioritizesDeploymentMappingOverSharedPlatformGraphConsumers(t *testing.T) {
	t.Parallel()

	query := ClaimReducerWorkBatchQuery
	for _, want := range []string{
		"CASE WHEN w.domain = 'deployment_mapping' THEN 0 ELSE 1 END AS conflict_producer_rank",
		"w_fairsame AS (PARTITION BY base.conflict_domain, base.ckey\n                       ORDER BY is_search_doc ASC, conflict_producer_rank ASC, updated_at ASC, work_item_id ASC",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("batch claim query missing shared platform_graph producer ordering %q:\n%s", want, query)
		}
	}
}

func TestReducerQueueImplementsBatchInterfaces(t *testing.T) {
	t.Parallel()

	q := NewReducerQueue(&fakeExecQueryer{}, "test", time.Minute)

	// Compile-time check that ReducerQueue implements both batch interfaces.
	var _ engine.BatchWorkSource = q
	var _ engine.BatchWorkSink = q
}
