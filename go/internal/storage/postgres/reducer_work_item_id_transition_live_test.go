// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11215 disposable PostgreSQL proof of the injective reducer work item id transition: a pending row seeded under the legacy sanitized id still claims and acks terminal under the new binary, the same intent enqueued while its legacy twin is pending admits a second row and both drain terminal with none stuck, eight concurrent claimers racing a legacy and new twin pair from one barrier never hold both twins at once (exactly one live lease per burst on the shared conflict key, both twins terminal after the second burst), a workload replay that misses a succeeded legacy row enqueues fresh under the new id and that row drains while the legacy row stays succeeded, and a refused colliding batch leaves its already-inserted sibling row in place (partial-insert-then-error characterized, not worsened); isolated proof schema with exact row counts; wall time logged not gated
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestReducerWorkItemIDLegacyTransitionLive is the #11215 deploy-transition
// proof. Rows an older binary wrote carry the legacy sanitized id; the new
// derivation appends a hash suffix, so every re-deriving lookup misses a
// legacy twin. This pins the cost as bounded and terminal: legacy rows
// drain by their stored id, twins run once each under lease fencing
// (Phase 3 races concurrent claimers at one twin pair and never lets
// both hold a live lease at once), a replay miss becomes a fresh
// enqueue, and nothing stays stuck.
func TestReducerWorkItemIDLegacyTransitionLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "workitem_11215",
		"set ESHU_POSTGRES_DSN to run the #11215 work item id transition proof")
	suffix := testSuffix(t)
	scopeID, generationID, _ := refinalizeResetScope(t, ctx, db, suffix)

	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, "workitem-11215-worker", time.Minute)
	queue.ClaimDomain = reducer.DomainWorkloadMaterialization

	intentFor := func(entity string) runtime.ReducerIntent {
		return runtime.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainWorkloadMaterialization,
			EntityKey:    entity,
			Reason:       "work item id transition proof",
			SourceSystem: "reducer",
		}
	}
	seedRow := func(id string, intent runtime.ReducerIntent, status string) {
		t.Helper()
		conflictDomain, conflictKey := reducerqueue.ReducerConflictDomainKey(intent)
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
  status, attempt_count, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', $4, $5, $6, $7, 0,
  jsonb_build_object('entity_key', $8::text, 'reason', 'transition proof', 'source_system', 'reducer'),
  clock_timestamp(), clock_timestamp())`,
			id, intent.ScopeID, intent.GenerationID, string(intent.Domain), conflictDomain, conflictKey, status, intent.EntityKey); err != nil {
			t.Fatalf("seed work item %s: %v", id, err)
		}
	}
	statusOf := func(id string) string {
		t.Helper()
		var status string
		if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status); err != nil {
			t.Fatalf("read status of %s: %v", id, err)
		}
		return status
	}
	countForEntity := func(entity, status string) int {
		t.Helper()
		var count int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_items
WHERE scope_id = $1 AND generation_id = $2 AND payload ->> 'entity_key' = $3 AND status = $4`,
			scopeID, generationID, entity, status).Scan(&count); err != nil {
			t.Fatalf("count rows for %s/%s: %v", entity, status, err)
		}
		return count
	}
	claimAck := func(wantID string) {
		t.Helper()
		claimed, ok, err := queue.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("claim %s: ok=%v err=%v", wantID, ok, err)
		}
		if claimed.IntentID != wantID {
			t.Fatalf("claimed %q, want %q", claimed.IntentID, wantID)
		}
		if err := queue.Ack(ctx, claimed, reducercontract.Result{}); err != nil {
			t.Fatalf("ack %s: %v", wantID, err)
		}
		if got := statusOf(wantID); got != "succeeded" {
			t.Fatalf("status of %s after ack = %q, want succeeded", wantID, got)
		}
	}

	// Phase 1: a legacy-id pending row claims and acks terminal under the
	// new code; claim and ack address the stored id, never a re-derived one.
	legacyOnly := intentFor("entity-11215-legacy-only")
	seedRow(legacyReducerWorkItemID(legacyOnly), legacyOnly, "pending")
	claimAck(legacyReducerWorkItemID(legacyOnly))

	// Phase 2: the same intent enqueued while its legacy twin is pending
	// does not coalesce: a second row lands under the new id, and both
	// drain terminal with none stuck.
	twin := intentFor("entity-11215-twin")
	seedRow(legacyReducerWorkItemID(twin), twin, "pending")
	if result, err := queue.Enqueue(ctx, []runtime.ReducerIntent{twin}); err != nil || result.Count != 1 {
		t.Fatalf("enqueue twin = %+v, %v, want one fresh row beside the legacy twin", result, err)
	}
	if got := countForEntity(twin.EntityKey, "pending"); got != 2 {
		t.Fatalf("pending twin rows = %d, want 2 (legacy + new id)", got)
	}
	claimAck(legacyReducerWorkItemID(twin))
	claimAck(reducerqueue.ReducerWorkItemID(twin))
	if got := countForEntity(twin.EntityKey, "succeeded"); got != 2 {
		t.Fatalf("succeeded twin rows = %d, want 2", got)
	}
	for _, stuck := range []string{"pending", "claimed", "running", "retrying"} {
		if got := countForEntity(twin.EntityKey, stuck); got != 0 {
			t.Fatalf("%s twin rows = %d, want 0 stuck", stuck, got)
		}
	}

	// Phase 3 (contention): the lease-fencing half of the twin claim,
	// raced concurrently. The twins are distinct rows, but seeding and
	// Enqueue both derive conflict_domain/conflict_key from the intent
	// alone — never from work_item_id — so they share one fence key and
	// fact_work_items_reducer_live_lease_uniq admits at most one live
	// (claimed/running) lease per key. Eight claimers race each burst
	// from one barrier, and nobody acks until every claim in the burst
	// has returned, so a second simultaneous lease would still be live
	// at the assertion. Synchronization is the barrier and WaitGroup
	// only; no sleeps.
	concurrentTwin := intentFor("entity-11215-concurrent-twin")
	concurrentTwinIDs := []string{
		legacyReducerWorkItemID(concurrentTwin),
		reducerqueue.ReducerWorkItemID(concurrentTwin),
	}
	if concurrentTwinIDs[0] == concurrentTwinIDs[1] {
		t.Fatalf("concurrent twin ids collide at %q, want legacy and new ids distinct", concurrentTwinIDs[0])
	}
	seedRow(concurrentTwinIDs[0], concurrentTwin, "pending")
	if result, err := queue.Enqueue(ctx, []runtime.ReducerIntent{concurrentTwin}); err != nil || result.Count != 1 {
		t.Fatalf("enqueue concurrent twin = %+v, %v, want one fresh row beside the legacy twin", result, err)
	}
	if got := countForEntity(concurrentTwin.EntityKey, "pending"); got != 2 {
		t.Fatalf("pending concurrent twin rows = %d, want 2 (legacy + new id)", got)
	}
	// Premise: both stored rows carry the one conflict key the intent
	// derives, so the live-lease fence — not the distinct ids — is what
	// can keep the twins from overlapping.
	wantConflictDomain, wantConflictKey := reducerqueue.ReducerConflictDomainKey(concurrentTwin)
	for _, id := range concurrentTwinIDs {
		var conflictDomain, conflictKey string
		if err := db.QueryRowContext(ctx, `
SELECT conflict_domain, COALESCE(conflict_key, scope_id) FROM fact_work_items WHERE work_item_id = $1`, id).
			Scan(&conflictDomain, &conflictKey); err != nil {
			t.Fatalf("read conflict key of %s: %v", id, err)
		}
		if conflictDomain != wantConflictDomain || conflictKey != wantConflictKey {
			t.Fatalf("twin %s conflict key = (%q, %q), want shared (%q, %q)",
				id, conflictDomain, conflictKey, wantConflictDomain, wantConflictKey)
		}
	}
	liveLeasesOnTwinKey := func() int {
		t.Helper()
		var count int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_items
WHERE conflict_domain = $1 AND COALESCE(conflict_key, scope_id) = $2
  AND status IN ('claimed', 'running')`,
			wantConflictDomain, wantConflictKey).Scan(&count); err != nil {
			t.Fatalf("count live leases on the twin conflict key: %v", err)
		}
		return count
	}
	const twinClaimers = 8
	postgresproof.RaisePoolForConcurrentClaimers(db, twinClaimers)
	twinQueues := make([]reducerqueue.ReducerQueue, twinClaimers)
	for i := range twinQueues {
		twinQueues[i] = reducerqueue.NewReducerQueue(SQLDB{DB: db},
			fmt.Sprintf("workitem-11215-twin-claimer-%d", i), time.Minute)
		twinQueues[i].ClaimDomain = reducer.DomainWorkloadMaterialization
	}
	burstClaim := func(burst int) (reducercontract.Intent, reducerqueue.ReducerQueue) {
		t.Helper()
		type claimResult struct {
			intent reducercontract.Intent
			ok     bool
			err    error
		}
		results := make([]claimResult, twinClaimers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range twinQueues {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				intent, ok, err := twinQueues[idx].Claim(ctx)
				results[idx] = claimResult{intent: intent, ok: ok, err: err}
			}(i)
		}
		close(start)
		wg.Wait()
		var winner reducercontract.Intent
		var winnerQueue reducerqueue.ReducerQueue
		winners := 0
		for i, result := range results {
			if result.err != nil {
				t.Fatalf("burst %d claimer %d Claim: %v", burst, i, result.err)
			}
			if !result.ok {
				continue
			}
			winners++
			winner, winnerQueue = result.intent, twinQueues[i]
		}
		if winners != 1 {
			t.Fatalf("burst %d concurrent winners = %d, want exactly 1 live lease across the twin conflict key", burst, winners)
		}
		// No ack has run yet in this burst, so the winner's lease is
		// still live here; a second live twin would show as 2.
		if got := liveLeasesOnTwinKey(); got != 1 {
			t.Fatalf("burst %d live leases on the twin conflict key before ack = %d, want exactly 1", burst, got)
		}
		return winner, winnerQueue
	}
	claimedTwins := make(map[string]struct{}, len(concurrentTwinIDs))
	for burst := 1; burst <= len(concurrentTwinIDs); burst++ {
		winner, winnerQueue := burstClaim(burst)
		if winner.IntentID != concurrentTwinIDs[0] && winner.IntentID != concurrentTwinIDs[1] {
			t.Fatalf("burst %d claimed %q, want one of the concurrent twins %v", burst, winner.IntentID, concurrentTwinIDs)
		}
		if _, dup := claimedTwins[winner.IntentID]; dup {
			t.Fatalf("burst %d re-claimed twin %q; each twin must claim exactly once", burst, winner.IntentID)
		}
		claimedTwins[winner.IntentID] = struct{}{}
		if err := winnerQueue.Ack(ctx, winner, reducercontract.Result{}); err != nil {
			t.Fatalf("burst %d ack %s: %v", burst, winner.IntentID, err)
		}
		if got := statusOf(winner.IntentID); got != "succeeded" {
			t.Fatalf("burst %d twin %s status after ack = %q, want succeeded", burst, winner.IntentID, got)
		}
		if got := liveLeasesOnTwinKey(); got != 0 {
			t.Fatalf("burst %d live leases on the twin conflict key after ack = %d, want 0", burst, got)
		}
	}
	if len(claimedTwins) != len(concurrentTwinIDs) {
		t.Fatalf("distinct concurrent twins claimed = %d, want both %v", len(claimedTwins), concurrentTwinIDs)
	}
	if got := countForEntity(concurrentTwin.EntityKey, "succeeded"); got != 2 {
		t.Fatalf("succeeded concurrent twin rows = %d, want 2 (both eventually terminal)", got)
	}
	for _, stuck := range []string{"pending", "claimed", "running", "retrying"} {
		if got := countForEntity(concurrentTwin.EntityKey, stuck); got != 0 {
			t.Fatalf("%s concurrent twin rows = %d, want 0 stuck", stuck, got)
		}
	}

	// Phase 4: a replay/schedule lookup derives the new id, misses the
	// succeeded legacy row, and falls through to a fresh enqueue that
	// drains. The legacy row stays succeeded and is not reopened: a
	// succeeded legacy row no longer coalesces, so the replay runs once
	// more under the new id (the bounded transition cost).
	replay := intentFor("entity-11215-replay")
	seedRow(legacyReducerWorkItemID(replay), replay, "succeeded")
	outcome, err := queue.ReplayWorkloadMaterializationOutcome(ctx, scopeID, generationID, replay.EntityKey)
	if err != nil || outcome != dependency.WorkloadMaterializationReplayScheduled {
		t.Fatalf("replay outcome = (%q, %v), want (scheduled, nil)", outcome, err)
	}
	if got := statusOf(legacyReducerWorkItemID(replay)); got != "succeeded" {
		t.Fatalf("legacy replay row status = %q, want succeeded untouched", got)
	}
	if got := statusOf(reducerqueue.ReducerWorkItemID(replay)); got != "pending" {
		t.Fatalf("fresh replay row status = %q, want pending", got)
	}
	claimAck(reducerqueue.ReducerWorkItemID(replay))
	if got := countForEntity(replay.EntityKey, "succeeded"); got != 2 {
		t.Fatalf("succeeded replay rows = %d, want 2 (legacy + fresh)", got)
	}

	// Phase 5 (characterization, unchanged by #11215): a batch whose second
	// intent is refused by the collision guard keeps its first inserted
	// row. The INSERT is one autocommit statement and the guard runs after
	// it, so the caller sees partial-insert-then-error and retries through
	// the idempotent enqueue.
	fresh := intentFor("entity-11215-partial-fresh")
	colliding := intentFor("entity-11215-partial-colliding")
	foreign := colliding
	foreign.EntityKey = "entity-11215-partial-foreign"
	seedRow(reducerqueue.ReducerWorkItemID(colliding), foreign, "pending")
	_, err = queue.Enqueue(ctx, []runtime.ReducerIntent{fresh, colliding})
	var collision *reducerqueue.ReducerWorkItemCollisionError
	if !errors.As(err, &collision) || collision.Count != 1 {
		t.Fatalf("partial batch error = %v, want one typed collision", err)
	}
	if got := statusOf(reducerqueue.ReducerWorkItemID(fresh)); got != "pending" {
		t.Fatalf("surviving fresh row status = %q, want pending", got)
	}
	if got := countForEntity(fresh.EntityKey, "pending"); got != 1 {
		t.Fatalf("fresh rows = %d, want exactly 1 surviving the refused batch", got)
	}
	if got := statusOf(reducerqueue.ReducerWorkItemID(colliding)); got != "pending" {
		t.Fatalf("seeded foreign row status = %q, want pending untouched", got)
	}
	var total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1`, scopeID).Scan(&total); err != nil {
		t.Fatalf("count all proof rows: %v", err)
	}
	// legacy-only 1 + twin 2 + concurrent twin 2 + replay 2 + partial
	// (foreign seed + fresh) 2.
	if total != 9 {
		t.Fatalf("total proof rows = %d, want exactly 9", total)
	}
}
