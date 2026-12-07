// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11215 disposable PostgreSQL proof of the injective reducer work item id transition: a pending row seeded under the legacy sanitized id still claims and acks terminal under the new binary, the same intent enqueued while its legacy twin is pending admits a second row and both drain terminal with none stuck, a workload replay that misses a succeeded legacy row enqueues fresh under the new id and that row drains while the legacy row stays succeeded, and a refused colliding batch leaves its already-inserted sibling row in place (partial-insert-then-error characterized, not worsened); isolated proof schema with exact row counts; wall time logged not gated
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestReducerWorkItemIDLegacyTransitionLive is the #11215 deploy-transition
// proof. Rows an older binary wrote carry the legacy sanitized id; the new
// derivation appends a hash suffix, so every re-deriving lookup misses a
// legacy twin. This pins the cost as bounded and terminal: legacy rows
// drain by their stored id, twins run once each under lease fencing, a
// replay miss becomes a fresh enqueue, and nothing stays stuck.
func TestReducerWorkItemIDLegacyTransitionLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "workitem_11215",
		"set ESHU_POSTGRES_DSN to run the #11215 work item id transition proof")
	suffix := testSuffix(t)
	scopeID, generationID, _ := refinalizeResetScope(t, ctx, db, suffix)

	queue := NewReducerQueue(SQLDB{DB: db}, "workitem-11215-worker", time.Minute)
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
		conflictDomain, conflictKey := reducerConflictDomainKey(intent)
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
	claimAck(reducerWorkItemID(twin))
	if got := countForEntity(twin.EntityKey, "succeeded"); got != 2 {
		t.Fatalf("succeeded twin rows = %d, want 2", got)
	}
	for _, stuck := range []string{"pending", "claimed", "running", "retrying"} {
		if got := countForEntity(twin.EntityKey, stuck); got != 0 {
			t.Fatalf("%s twin rows = %d, want 0 stuck", stuck, got)
		}
	}

	// Phase 3: a replay/schedule lookup derives the new id, misses the
	// succeeded legacy row, and falls through to a fresh enqueue that
	// drains. The legacy row stays succeeded and is not reopened: a
	// succeeded legacy row no longer coalesces, so the replay runs once
	// more under the new id (the bounded transition cost).
	replay := intentFor("entity-11215-replay")
	seedRow(legacyReducerWorkItemID(replay), replay, "succeeded")
	outcome, err := queue.ReplayWorkloadMaterializationOutcome(ctx, scopeID, generationID, replay.EntityKey)
	if err != nil || outcome != reducer.WorkloadMaterializationReplayScheduled {
		t.Fatalf("replay outcome = (%q, %v), want (scheduled, nil)", outcome, err)
	}
	if got := statusOf(legacyReducerWorkItemID(replay)); got != "succeeded" {
		t.Fatalf("legacy replay row status = %q, want succeeded untouched", got)
	}
	if got := statusOf(reducerWorkItemID(replay)); got != "pending" {
		t.Fatalf("fresh replay row status = %q, want pending", got)
	}
	claimAck(reducerWorkItemID(replay))
	if got := countForEntity(replay.EntityKey, "succeeded"); got != 2 {
		t.Fatalf("succeeded replay rows = %d, want 2 (legacy + fresh)", got)
	}

	// Phase 4 (characterization, unchanged by #11215): a batch whose second
	// intent is refused by the collision guard keeps its first inserted
	// row. The INSERT is one autocommit statement and the guard runs after
	// it, so the caller sees partial-insert-then-error and retries through
	// the idempotent enqueue.
	fresh := intentFor("entity-11215-partial-fresh")
	colliding := intentFor("entity-11215-partial-colliding")
	foreign := colliding
	foreign.EntityKey = "entity-11215-partial-foreign"
	seedRow(reducerWorkItemID(colliding), foreign, "pending")
	_, err = queue.Enqueue(ctx, []runtime.ReducerIntent{fresh, colliding})
	var collision *ReducerWorkItemCollisionError
	if !errors.As(err, &collision) || collision.Count != 1 {
		t.Fatalf("partial batch error = %v, want one typed collision", err)
	}
	if got := statusOf(reducerWorkItemID(fresh)); got != "pending" {
		t.Fatalf("surviving fresh row status = %q, want pending", got)
	}
	if got := countForEntity(fresh.EntityKey, "pending"); got != 1 {
		t.Fatalf("fresh rows = %d, want exactly 1 surviving the refused batch", got)
	}
	if got := statusOf(reducerWorkItemID(colliding)); got != "pending" {
		t.Fatalf("seeded foreign row status = %q, want pending untouched", got)
	}
	var total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1`, scopeID).Scan(&total); err != nil {
		t.Fatalf("count all proof rows: %v", err)
	}
	// legacy-only 1 + twin 2 + replay 2 + partial (foreign seed + fresh) 2.
	if total != 7 {
		t.Fatalf("total proof rows = %d, want exactly 7", total)
	}
}
