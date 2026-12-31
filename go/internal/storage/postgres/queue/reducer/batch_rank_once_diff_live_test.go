// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason rank-once rewrite differential proof (the new candidate SELECT returns the identical work_item_id set as the pre-rewrite correlated-subquery candidate SELECT, in the identical order up to the intentional reclaim-first reorder, on multiple pending siblings sharing a conflict key, an expired claimed holder over an older pending sibling, and multi-domain fairness competition), gated by the ESHU_REDUCER_FAIRNESS_PROOF_DSN env Skip; Postgres only; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestClaimBatchRankOnceRewriteMatchesPreRewriteCandidateSetAndOrder is the
// 0/0 differential proof for the #3624 Track 2 rank-once window rewrite: the
// new candidate SELECT must return the IDENTICAL work_item_id set as the
// pre-rewrite correlated-subquery candidate SELECT, in the identical order up
// to the intentional #10865 reclaim-first reorder (expired claimed/running
// holds float first, stable within each class), on a fixture that exercises:
//
//   - multiple pending siblings sharing a conflict key,
//   - an expired claimed/running holder with an older pending sibling on the
//     same conflict key (the #4137 peer_flag=0 non-member edge — the expired
//     holder must remain the representative even though it is not the
//     fair_same_rn=1 fairness peer),
//   - multiple domains competing for per-domain fairness rank.
//
// This mirrors the live shim's bidirectional EXCEPT diff (0/0 on the full
// backlog and on a seeded expired-lease fixture) at the Go test level so the
// equivalence proof runs in CI without a live corpus. It executes against a
// disposable Postgres; skipped unless a DSN is provided so the package unit
// suite stays hermetic.
func TestClaimBatchRankOnceRewriteMatchesPreRewriteCandidateSetAndOrder(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the rank-once rewrite differential proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)

	now := time.Date(2026, time.July, 4, 12, 0, 0, 0, time.UTC)
	seedReducerFairnessScope(t, ctx, db, "scope-rank-once-diff", now)

	const domainA = "supply_chain_impact"
	const domainB = "aws_cloud_runtime_drift"

	// Multiple pending siblings on one conflict key: only the earliest
	// (updated_at, work_item_id) may become the representative.
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "diff-multi-sib-a", scopeID: "scope-rank-once-diff", generationID: "gen-fair",
		domain: domainA, conflictDomain: ReducerConflictDomainScope, conflictKey: "diff-multi-key",
		updatedAt: now.Add(1 * time.Second),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "diff-multi-sib-b", scopeID: "scope-rank-once-diff", generationID: "gen-fair",
		domain: domainA, conflictDomain: ReducerConflictDomainScope, conflictKey: "diff-multi-key",
		updatedAt: now.Add(2 * time.Second),
	})

	// Expired claimed/running holder + an older pending sibling on the same
	// conflict key: #4137 requires the expired holder stay the
	// representative (same_rn = 1) even though the older pending sibling
	// would otherwise sort first by (updated_at, work_item_id), and even
	// though the holder is not necessarily the fair_same_rn = 1 fairness
	// peer (the fair_same window orders by is_search_doc/updated_at/id only,
	// ignoring claimed_running_first).
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "diff-expired-older-pending", scopeID: "scope-rank-once-diff", generationID: "gen-fair",
		domain: domainA, conflictDomain: ReducerConflictDomainScope, conflictKey: "diff-expired-key",
		updatedAt: now.Add(-time.Hour),
	})
	insertReducerFairnessClaimedWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "diff-expired-holder", scopeID: "scope-rank-once-diff", generationID: "gen-fair",
		domain: domainA, conflictDomain: ReducerConflictDomainScope, conflictKey: "diff-expired-key",
		updatedAt: now.Add(-30 * time.Minute),
	}, now.Add(-time.Minute)) // claim_until in the past: an expired, reclaimable lease.

	// Multi-domain competition for per-domain fairness rank: an older,
	// larger backlog in domainA and a newer, smaller set in domainB, each
	// row in its own conflict group.
	for i := 0; i < 6; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("diff-domainA-%02d", i), scopeID: "scope-rank-once-diff", generationID: "gen-fair",
			domain: domainA, conflictDomain: ReducerConflictDomainScope, conflictKey: fmt.Sprintf("diff-domainA-key-%02d", i),
			updatedAt: now.Add(time.Duration(i) * time.Minute),
		})
	}
	for i := 0; i < 3; i++ {
		insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("diff-domainB-%02d", i), scopeID: "scope-rank-once-diff", generationID: "gen-fair",
			domain: domainB, conflictDomain: ReducerConflictDomainScope, conflictKey: fmt.Sprintf("diff-domainB-key-%02d", i),
			updatedAt: now.Add(10*time.Minute + time.Duration(i)*time.Minute),
		})
	}

	// The frozen OLD query keeps its $1..$8 list (with the NornicDB gates at
	// $5..$7 bypassed); the shipped query renumbered its limit to $5 in
	// #12918, so the two sides take separate arg slices.
	oldArgs := []any{
		now.Add(2 * time.Hour), // $1 p_now
		nil,                    // $2 domain filter (nil => no restriction)
		"n/a",                  // $3 lease owner (unused by read-only candidate select)
		now.Add(3 * time.Hour), // $4 claim_until (unused by read-only candidate select)
		false,                  // $5 require projector drain (frozen OLD only)
		0,                      // $6 expected source-local projectors (frozen OLD only)
		0,                      // $7 semantic entity claim limit (frozen OLD only)
		100,                    // $8 batch limit (large enough to cover the whole fixture)
	}
	newArgs := []any{
		now.Add(2 * time.Hour), // $1 p_now
		nil,                    // $2 domain filter (nil => no restriction)
		"n/a",                  // $3 lease owner (unused by read-only candidate select)
		now.Add(3 * time.Hour), // $4 claim_until (unused by read-only candidate select)
		100,                    // $5 batch limit (large enough to cover the whole fixture)
	}

	oldIDs := queryCandidateWorkItemIDs(t, ctx, db, oldReducerBatchCandidateSelectQuery, oldArgs)
	newIDs := queryCandidateWorkItemIDs(t, ctx, db, newReducerBatchCandidateSelectQuery, newArgs)

	if len(oldIDs) == 0 {
		t.Fatal("fixture produced zero candidates from the OLD query; fixture is not exercising the claim path")
	}

	onlyInOld := diffStringSlices(oldIDs, newIDs)
	onlyInNew := diffStringSlices(newIDs, oldIDs)
	if len(onlyInOld) != 0 || len(onlyInNew) != 0 {
		t.Fatalf(
			"rank-once rewrite candidate set diverges from pre-rewrite candidate set (want 0/0): "+
				"only in OLD = %v, only in NEW = %v\nOLD order = %v\nNEW order = %v",
			onlyInOld, onlyInNew, oldIDs, newIDs,
		)
	}
	// #11916 intentionally narrowed which rows count as fairness peers: a
	// pending sibling fenced by an expired claimed holder on its conflict key
	// stays out of candidate AND out of the domain fair rank, while the frozen
	// OLD query still counts it as a peer. Set equality above already covers
	// that edge; terminalize the fenced sibling so the ORDER comparison below
	// runs on rows whose rank both queries compute the same way.
	if _, err := db.ExecContext(ctx,
		`UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = 'diff-expired-older-pending'`); err != nil {
		t.Fatalf("terminalize fenced sibling: %v", err)
	}
	oldIDs = queryCandidateWorkItemIDs(t, ctx, db, oldReducerBatchCandidateSelectQuery, oldArgs)
	newIDs = queryCandidateWorkItemIDs(t, ctx, db, newReducerBatchCandidateSelectQuery, newArgs)
	if onlyInOld, onlyInNew := diffStringSlices(oldIDs, newIDs), diffStringSlices(newIDs, oldIDs); len(onlyInOld) != 0 || len(onlyInNew) != 0 {
		t.Fatalf("candidate set diverges after the fenced sibling is terminal: only in OLD = %v, only in NEW = %v", onlyInOld, onlyInNew)
	}
	// #10865 intentionally reorders: expired holds float first. The new
	// order must be the old order stable-partitioned by the expired set at
	// the query clock — same membership, same relative order within each
	// class, holds first.
	if want := reclaimFirstExpectedOrder(oldIDs, expiredClaimedWorkItemIDs(t, ctx, db, newArgs[0].(time.Time))); fmt.Sprint(newIDs) != fmt.Sprint(want) {
		t.Fatalf("rank-once rewrite candidate ORDER diverges from the #10865 reclaim-first order:\nOLD = %v\nNEW = %v\nwant = %v", oldIDs, newIDs, want)
	}
}

// insertReducerFairnessClaimedWorkItem seeds a work item already in
// 'claimed' status with the given claim_until, reusing
// insertReducerFairnessWorkItem's column shape via a follow-up UPDATE so the
// #4137 expired-holder fixture does not need its own bespoke INSERT.
func insertReducerFairnessClaimedWorkItem(
	t *testing.T, ctx context.Context, db *sql.DB, item reducerFairnessWorkItem, claimUntil time.Time,
) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, item)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'claimed', lease_owner = 'expired-holder', claim_until = $2
WHERE work_item_id = $1`, item.workItemID, claimUntil); err != nil {
		t.Fatalf("mark fairness work item %q claimed: %v", item.workItemID, err)
	}
}

func queryCandidateWorkItemIDs(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query candidate work_item_ids: %v\nquery:\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan candidate work_item_id: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate candidate work_item_ids: %v", err)
	}
	return ids
}

// diffStringSlices returns the elements of a that do not appear in b,
// preserving a's order. Used for the "only in OLD" / "only in NEW" 0/0 report.
func diffStringSlices(a, b []string) []string {
	inB := make(map[string]struct{}, len(b))
	for _, v := range b {
		inB[v] = struct{}{}
	}
	var diff []string
	for _, v := range a {
		if _, ok := inB[v]; !ok {
			diff = append(diff, v)
		}
	}
	return diff
}

// TestClaimBatchPrioritizesDeploymentMappingOverPlatformGraphConsumersLive
// proves on real Postgres that ready deployment_mapping work wins conflict-key
// representative election (w_fairsame) ahead of older ready
// workload_materialization and platform_infra_materialization siblings sharing
// the same platform_graph conflict key (#12991), while preserving:
//   - expired-lease reclaim priority (claimed_running_first stays first, #4137),
//   - live-lease fencing (deployment_mapping never claims concurrently with a
//     live workload_materialization lease on the same conflict key, #3672),
//   - consumer fallback when deployment_mapping is not claimable (future
//     visible_at / absent, #7597).
func TestClaimBatchPrioritizesDeploymentMappingOverPlatformGraphConsumersLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the platform_graph producer priority proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)

	now := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	claimNow := now.Add(2 * time.Hour)
	seedReducerFairnessScope(t, ctx, db, "scope-pg-priority", now)
	seedGateScope(t, ctx, db, "scope-pg-expired", "gen-pg-expired", now)
	seedGateScope(t, ctx, db, "scope-pg-live", "gen-pg-live", now)
	seedGateScope(t, ctx, db, "scope-pg-future", "gen-pg-future", now)

	// 1. Positive case: older pending + retrying workload_materialization and
	// older platform_infra_materialization share platform-node-writer:<scope>
	// with a newer deployment_mapping row. ClaimBatch must elect
	// deployment_mapping first so consumers cannot livelock behind it.
	sharedKey := reducerPlatformNodeWriterConflictKey("scope-pg-priority")
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-wm-older-pending", scopeID: "scope-pg-priority", generationID: "gen-fair",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: sharedKey, sourceSystem: "git", updatedAt: now,
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-wm-older-retrying", scopeID: "scope-pg-priority", generationID: "gen-fair",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: sharedKey, sourceSystem: "reducer", updatedAt: now.Add(10 * time.Minute),
	})
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'retrying', attempt_count = 1, visible_at = $1
WHERE work_item_id = 'pg-wm-older-retrying'`, now.Add(15*time.Minute)); err != nil {
		t.Fatalf("mark retrying workload_materialization: %v", err)
	}
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-infra-older", scopeID: "scope-pg-priority", generationID: "gen-fair",
		domain: string(reducer.DomainPlatformInfraMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: sharedKey, sourceSystem: "git", updatedAt: now.Add(20 * time.Minute),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-dm-newer", scopeID: "scope-pg-priority", generationID: "gen-fair",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: sharedKey, sourceSystem: "git", updatedAt: now.Add(time.Hour),
	})

	// 2. Expired-holder invariant (#4137/#11916): expired claimed
	// workload_materialization must still beat deployment_mapping on the same key.
	expiredKey := reducerPlatformNodeWriterConflictKey("scope-pg-expired")
	insertReducerFairnessClaimedWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-expired-wm-holder", scopeID: "scope-pg-expired", generationID: "gen-pg-expired",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: expiredKey, sourceSystem: "git", updatedAt: now.Add(30 * time.Minute),
	}, claimNow.Add(-time.Minute))
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-expired-dm-sibling", scopeID: "scope-pg-expired", generationID: "gen-pg-expired",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: expiredKey, sourceSystem: "git", updatedAt: now,
	})

	// 3. Live-lease fence invariant (#3672): live-leased workload_materialization
	// must still fence ready deployment_mapping on the same conflict key.
	liveKey := reducerPlatformNodeWriterConflictKey("scope-pg-live")
	insertReducerFairnessClaimedWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-live-wm-holder", scopeID: "scope-pg-live", generationID: "gen-pg-live",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: liveKey, sourceSystem: "git", updatedAt: now,
	}, claimNow.Add(time.Hour))
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-live-dm-fenced", scopeID: "scope-pg-live", generationID: "gen-pg-live",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: liveKey, sourceSystem: "git", updatedAt: now.Add(time.Minute),
	})

	// 4. Non-claimable producer fallback (#7597): future-visible
	// deployment_mapping must not shadow ready workload_materialization.
	futureKey := reducerPlatformNodeWriterConflictKey("scope-pg-future")
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-future-wm", scopeID: "scope-pg-future", generationID: "gen-pg-future",
		domain: string(reducer.DomainWorkloadMaterialization), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: futureKey, sourceSystem: "git", updatedAt: now.Add(5 * time.Minute),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: "pg-future-dm-hidden", scopeID: "scope-pg-future", generationID: "gen-pg-future",
		domain: string(reducer.DomainDeploymentMapping), conflictDomain: ReducerConflictDomainPlatformGraph,
		conflictKey: futureKey, sourceSystem: "git", updatedAt: now,
	})
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'retrying', visible_at = $1
WHERE work_item_id = 'pg-future-dm-hidden'`, claimNow.Add(time.Hour)); err != nil {
		t.Fatalf("defer future deployment_mapping: %v", err)
	}

	q := NewReducerQueue(pgshared.SQLDB{DB: db}, "pg-priority-worker", 5*time.Minute)
	q.Now = func() time.Time { return claimNow }

	claimed, err := q.ClaimBatch(ctx, 16)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	gotIDs := make([]string, 0, len(claimed))
	claimedSet := make(map[string]reducercontract.Intent, len(claimed))
	for _, intent := range claimed {
		gotIDs = append(gotIDs, intent.IntentID)
		claimedSet[intent.IntentID] = intent
	}
	wantClaimed := []string{"pg-expired-wm-holder", "pg-dm-newer", "pg-future-wm"}
	if onlyGot, onlyWant := diffStringSlices(gotIDs, wantClaimed), diffStringSlices(wantClaimed, gotIDs); len(onlyGot) != 0 || len(onlyWant) != 0 {
		t.Fatalf("ClaimBatch() claimed = %v, want set %v (unexpected=%v, missing=%v)", gotIDs, wantClaimed, onlyGot, onlyWant)
	}
	if _, liveFenced := claimedSet["pg-live-dm-fenced"]; liveFenced {
		t.Fatalf("ClaimBatch() breached live-lease fence by claiming pg-live-dm-fenced: %v", gotIDs)
	}

	// Once deployment_mapping completes, the next ClaimBatch claims the oldest
	// consumer on scope-pg-priority.
	dmIntent := claimedSet["pg-dm-newer"]
	if err := q.Ack(ctx, dmIntent, reducercontract.Result{IntentID: dmIntent.IntentID, Domain: dmIntent.Domain}); err != nil {
		t.Fatalf("Ack(pg-dm-newer) error = %v", err)
	}
	nextBatch, err := q.ClaimBatch(ctx, 16)
	if err != nil {
		t.Fatalf("second ClaimBatch() error = %v", err)
	}
	if len(nextBatch) != 1 || nextBatch[0].IntentID != "pg-wm-older-pending" {
		t.Fatalf("second ClaimBatch() = %v, want [pg-wm-older-pending]", nextBatch)
	}
}
