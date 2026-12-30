// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReducerAckCoalescesPendingCompletionEventsPerDomainLive(t *testing.T) {
	db := openContainerImageIdentityAckDMLProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Date(2026, time.August, 2, 12, 0, 0, 0, time.UTC)
	const owner = "coalesced-ack-owner"
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }

	for index := range 2 {
		scopeID := fmt.Sprintf("repository:5740-coalesced-ack-%d", index)
		generationID := fmt.Sprintf("generation:5740-coalesced-ack-%d", index)
		workItemID := fmt.Sprintf("reducer_5740_coalesced_ack_%d", index)
		seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
		seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generationID)
		seedContainerImageIdentityAckWorkItem(
			t, ctx, db, workItemID, scopeID, generationID,
			owner, now.Add(time.Minute), now,
		)
		// #7691: stamp the synthetic claim the way a real claim would. The
		// seed predates the ack attempt fence, so without the stamp the ack
		// below is rejected on last_attempt_at and the expired lease.
		claimedAt, claimEpoch := stampContainerImageIdentityAckClaim(t, ctx, db, workItemID)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: workItemID, Domain: reducer.DomainContainerImageIdentity,
			ClaimEpoch: claimEpoch, ClaimedAt: &claimedAt,
		}, reducercontract.Result{}); err != nil {
			t.Fatalf("ACK coalesced producer %d: %v", index, err)
		}
	}

	var events int
	var items int64
	var visibleAt time.Time
	var createdAt time.Time
	if err := db.QueryRowContext(ctx, `
SELECT count(*), COALESCE(sum(producer_item_count), 0), max(visible_at), min(created_at)
FROM cross_scope_completion_events
WHERE producer_domain = 'container_image_identity'
  AND status = 'pending'
`).Scan(&events, &items, &visibleAt, &createdAt); err != nil {
		t.Fatalf("read coalesced completion event: %v", err)
	}
	if events != 1 || items != 2 {
		t.Fatalf("pending completion aggregate = events:%d items:%d, want 1/2", events, items)
	}
	if visibleAt.Before(createdAt.Add(250*time.Millisecond)) ||
		visibleAt.After(createdAt.Add(2*time.Second)) {
		t.Fatalf("pending completion window = created:%s visible:%s, want 250ms..2s", createdAt, visibleAt)
	}
}

func TestReducerAckEventInsertFailureRollsBackProducerSuccessLive(t *testing.T) {
	db := openContainerImageIdentityAckCapabilityProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Date(2026, time.August, 2, 12, 30, 0, 0, time.UTC)
	const (
		scopeID    = "repository:5740-ack-event-rollback"
		generation = "generation:5740-ack-event-rollback"
		workItemID = "reducer_5740_ack_event_rollback"
		owner      = "ack-event-rollback-owner"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generation)
	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, workItemID, scopeID, generation,
		owner, now.Add(time.Minute), now,
	)
	if _, err := db.ExecContext(ctx, `
CREATE FUNCTION reject_completion_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'synthetic completion event rejection';
END
$$;
CREATE TRIGGER reject_completion_event
BEFORE INSERT ON cross_scope_completion_events
FOR EACH ROW EXECUTE FUNCTION reject_completion_event()
`); err != nil {
		t.Fatalf("install completion-event rejection: %v", err)
	}
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }
	// #7691: stamp the synthetic claim so the ack reaches the event insert.
	// Without the stamp the fence rejects first and this proof passes without
	// ever exercising the rollback it names.
	claimedAt, claimEpoch := stampContainerImageIdentityAckClaim(t, ctx, db, workItemID)
	err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: workItemID, Domain: reducer.DomainContainerImageIdentity,
		ClaimEpoch: claimEpoch, ClaimedAt: &claimedAt,
	}, reducercontract.Result{})
	if err == nil || !strings.Contains(err.Error(), "synthetic completion event rejection") {
		t.Fatalf("ACK error = %v, want completion-event insert failure", err)
	}
	assertContainerImageIdentityAckWorkItemState(t, ctx, db, workItemID, "claimed", owner)
}
