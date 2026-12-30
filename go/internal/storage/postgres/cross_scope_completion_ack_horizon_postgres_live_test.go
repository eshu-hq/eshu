// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
)

// Exercise single-lease delete (#11920) against a concurrently queued pending
// event and concurrent producer ACK: Fanout must delete only its leased event
// without absorbing or blocking on the pending sibling event, while the
// producer ACK coalesces cleanly onto the surviving pending event.
func TestReducerContentionGateProducerAckCaptureHorizonLive(t *testing.T) {
	for _, domain := range []reducercontract.Domain{reducer.DomainContainerImageIdentity, reducer.DomainCICDRunCorrelation} {
		for _, holdConsumer := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/hold_consumer=%t", domain, holdConsumer), func(t *testing.T) {
				openDB := openReducerAckFanoutProofDB
				if holdConsumer {
					openDB = openReducerAckFanoutFreshProofDB
				}
				db := openDB(t)
				db.SetMaxOpenConns(8)
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				now := time.Now().UTC().Truncate(time.Microsecond)
				const scope, generation = "repository:6488-horizon", "generation:6488-horizon"
				seedContainerImageIdentityAckScope(t, ctx, db, scope)
				seedContainerImageIdentityAckGeneration(t, ctx, db, scope, generation)
				if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id=$2 WHERE scope_id=$1`, scope, generation); err != nil {
					t.Fatal(err)
				}
				insertCrossScopeCompletionBaseConsumer(t, ctx, db, "horizon-consumer", scope, generation, reducer.DomainSupplyChainImpact, now)
				insertCrossScopeCompletionBaseConsumer(t, ctx, db, "horizon-producer", scope, generation, domain, now)
				if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET status='running',lease_owner='horizon-ack',claim_until=$1,last_attempt_at=$2,container_image_identity_claim_epoch=1 WHERE work_item_id='horizon-producer'`, now.Add(time.Hour), now); err != nil {
					t.Fatal(err)
				}
				claimed := insertCrossScopeCompletionEvent(t, ctx, db, domain, "claimed", "horizon-fanout", now.Add(time.Hour), 1, now)
				queued := insertCrossScopeCompletionEvent(t, ctx, db, domain, "pending", "", time.Time{}, 0, now.Add(-time.Hour))
				if _, err := db.ExecContext(ctx, `UPDATE cross_scope_completion_events SET visible_at=$1 WHERE event_id=$2`, now.Add(-time.Minute), queued); err != nil {
					t.Fatal(err)
				}
				worker := ackFanoutProbeConnection(t, ctx, db, "horizon-fanout")
				store := completionstore.NewCrossScopeCompletionStore(worker)
				store.Now = func() time.Time { return now }
				lease := engine.CrossScopeCompletionLease{EventID: claimed, ProducerDomain: domain, LeaseOwner: "horizon-fanout", ClaimEpoch: 1}
				intents := []reducercontract.Intent{{IntentID: "horizon-producer", Domain: domain, ClaimEpoch: 1, ClaimedAt: &now}}
				type outcome struct {
					result engine.CrossScopeCompletionResult
					err    error
				}
				fanoutDone := make(chan outcome, 1)
				startFanout := func() { go func() { r, e := store.Fanout(ctx, lease, 2); fanoutDone <- outcome{r, e} }() }

				if !holdConsumer {
					// Producer ACK locks the pending sibling row in an uncommitted
					// transaction: single-lease Fanout must complete immediately
					// without waiting on the pending sibling event.
					tx, err := db.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					queue := reducerqueue.NewReducerQueue(SQLTx{Tx: tx}, "horizon-ack", time.Minute)
					queue.Now = func() time.Time { return now }
					if err := queue.AckBatch(ctx, intents, nil); err != nil {
						t.Fatal(err)
					}
					startFanout()
					got := <-fanoutDone
					if got.err != nil {
						t.Fatal(got.err)
					}
					if got.result.EventsProcessed != 1 || got.result.ProducerItemsProcessed != 1 || got.result.IntentsEnqueued != 1 {
						t.Fatalf("fanout=%+v, want events=1 items=1 intents=1", got.result)
					}
					if err := tx.Commit(); err != nil {
						t.Fatal(err)
					}
				} else {
					const lockKey = 64885740
					if _, err := db.ExecContext(ctx, fmt.Sprintf(`
CREATE FUNCTION block_horizon_schedule() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_advisory_xact_lock(%d); RETURN NEW; END $$;
CREATE TRIGGER a_block_horizon_schedule BEFORE UPDATE ON fact_work_items
FOR EACH ROW WHEN (OLD.work_item_id='horizon-consumer')
EXECUTE FUNCTION block_horizon_schedule()`, lockKey)); err != nil {
						t.Fatal(err)
					}
					blocker, err := db.Conn(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer blocker.Close()
					if _, err := blocker.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
						t.Fatal(err)
					}
					defer func() { _, _ = blocker.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, lockKey) }()
					startFanout()
					waitForCrossScopeAdvisoryWaiter(t, ctx, db, lockKey)
					ack := ackFanoutProbeConnection(t, ctx, db, "horizon-ack")
					queue := reducerqueue.NewReducerQueue(ack, "horizon-ack", time.Minute)
					queue.Now = func() time.Time { return now }
					// Single-lease Fanout does not lock the pending sibling row,
					// so producer ACK completes while Fanout is still blocked.
					if err := queue.AckBatch(ctx, intents, nil); err != nil {
						t.Fatal(err)
					}
					if _, err := blocker.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, lockKey); err != nil {
						t.Fatal(err)
					}
					got := <-fanoutDone
					if got.err != nil {
						t.Fatal(got.err)
					}
					if got.result.EventsProcessed != 1 || got.result.ProducerItemsProcessed != 1 || got.result.IntentsEnqueued != 1 {
						t.Fatalf("fanout=%+v, want events=1 items=1 intents=1", got.result)
					}
				}

				assertCrossScopeCompletionEventState(t, ctx, db, claimed, "")
				assertCrossScopeCompletionEventState(t, ctx, db, queued, "pending")
				assertCrossScopeConsumerState(t, ctx, db, "horizon-consumer", "pending", false)
				var events, items int
				if err := db.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(producer_item_count),0) FROM cross_scope_completion_events`).Scan(&events, &items); err != nil {
					t.Fatal(err)
				}
				if events != 1 || items != 2 {
					t.Fatalf("remaining events=%d items=%d, want events=1 items=2 (queued + concurrent ACK preserved)", events, items)
				}
			})
		}
	}
}
