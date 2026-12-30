// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 disposable PostgreSQL 18 proof that a maintenance reopen which clears an owed deployment_mapping partition hands its in-flight (running) item one replay: the targeted and the whole reopen each clear the owed row and set cross_scope_replay_required, and the worker's production reducerqueue.ReducerQueue.Ack of succeeded is converted to pending (cross_scope_replay) by the migration 093/365 trigger; an ACK that commits while the reopen waits on the item's row lock ends pending too, because the flag runs before the succeeded listing; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// inFlightReplayItem is the deployment_mapping item of partition f2-00, the
// item a worker holds while the reopen runs.
const inFlightReplayItem = "gen-f2-00/deployment_mapping"

var inFlightReplayPartition = backfill.ScopeGenerationPartition{ScopeID: "git:f2-00", GenerationID: "gen-f2-00"}

// inFlightReplayWorld seeds the F2 corpus, owes partition f2-00 in
// deployment_mapping, and claims its item as a running worker would.
func inFlightReplayWorld(t *testing.T, ctx context.Context, database *sql.DB, at time.Time) time.Time {
	t.Helper()
	seedF2LiveCorpus(t, ctx, database, at)
	if _, err := database.ExecContext(ctx, insertMaintenanceReopenOwedQuery, "deployment_mapping",
		[]string{inFlightReplayPartition.ScopeID}, []string{inFlightReplayPartition.GenerationID}, at); err != nil {
		t.Fatalf("seed owed f2-00: %v", err)
	}
	claimedAt := at.Add(time.Minute)
	claimFingerprintGateItem(t, ctx, database, inFlightReplayItem, inFlightReplayPartition.ScopeID,
		inFlightReplayPartition.GenerationID, reducer.DomainDeploymentMapping, claimedAt)
	return claimedAt
}

func inFlightReplayIntent(claimedAt time.Time) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     inFlightReplayItem,
		ScopeID:      inFlightReplayPartition.ScopeID,
		GenerationID: inFlightReplayPartition.GenerationID,
		Domain:       reducer.DomainDeploymentMapping,
		ClaimedAt:    &claimedAt,
	}
}

// ackInFlightReplay ACKs the item succeeded through the production reducer
// queue on queryer (the database, or a held transaction).
func ackInFlightReplay(ctx context.Context, queryer db.ExecQueryer, claimedAt time.Time) error {
	queue := reducerqueue.NewReducerQueue(queryer, fingerprintGateLeaseOwner, time.Hour)
	return queue.Ack(ctx, inFlightReplayIntent(claimedAt), reducercontract.Result{
		IntentID: inFlightReplayItem,
		Domain:   reducer.DomainDeploymentMapping,
		Status:   reducercontract.ResultStatusSucceeded,
	})
}

func inFlightReplayOwed(t *testing.T, ctx context.Context, database *sql.DB) int {
	t.Helper()
	return f2LiveCount(t, ctx, database, `
SELECT count(*) FROM deferred_maintenance_reopen_owed
WHERE domain = 'deployment_mapping' AND scope_id = 'git:f2-00'`)
}

func inFlightReplayRequeueReason(t *testing.T, ctx context.Context, database *sql.DB) string {
	t.Helper()
	var reason sql.NullString
	if err := database.QueryRowContext(ctx,
		`SELECT last_requeue_reason FROM fact_work_items WHERE work_item_id = $1`, inFlightReplayItem).Scan(&reason); err != nil {
		t.Fatalf("read requeue reason: %v", err)
	}
	return reason.String
}

func TestMaintenanceReopenInFlightReplayLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12724 in-flight replay proof")
	}
	ctx := context.Background()
	at := time.Date(2026, time.December, 13, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name   string
		reopen func(t *testing.T, store IngestionStore) error
	}{
		{"targeted", func(t *testing.T, store IngestionStore) error {
			_, err := store.TargetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil,
				[]backfill.ScopeGenerationPartition{inFlightReplayPartition}, map[backfill.ScopeGenerationPartition]struct{}{})
			return err
		}},
		{"whole", func(t *testing.T, store IngestionStore) error {
			// A memo-hit pass: every partition skipped, so only owed rows replay.
			skip := map[backfill.ScopeGenerationPartition]struct{}{}
			for _, p := range f2LivePartitionList() {
				skip[p] = struct{}{}
			}
			return store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, skip)
		}},
	} {
		t.Run(tc.name+"_reopen_flags_the_running_item_and_its_ack_replays", func(t *testing.T) {
			database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
			claimedAt := inFlightReplayWorld(t, ctx, database, at)
			store := NewIngestionStore(SQLDB{DB: database})
			store.Now = func() time.Time { return at.Add(2 * time.Minute) }

			if err := tc.reopen(t, store); err != nil {
				t.Fatalf("%s reopen: %v", tc.name, err)
			}
			if got := inFlightReplayOwed(t, ctx, database); got != 0 {
				t.Fatalf("owed f2-00 rows after the %s reopen = %d, want 0 (cleared)", tc.name, got)
			}
			if got := workItemStatus(t, ctx, database, inFlightReplayItem); got != "running" {
				t.Fatalf("in-flight item after the reopen = %q, want running (the reopen must not touch its status)", got)
			}
			if !workItemReplayBit(t, ctx, database, inFlightReplayItem) {
				t.Fatalf("in-flight item cross_scope_replay_required = false after the %s reopen, want true", tc.name)
			}

			if err := ackInFlightReplay(ctx, SQLDB{DB: database}, claimedAt); err != nil {
				t.Fatalf("production Ack: %v", err)
			}
			if got := workItemStatus(t, ctx, database, inFlightReplayItem); got != "pending" {
				t.Fatalf("item after its succeeded ACK = %q, want pending (trigger replay)", got)
			}
			if got := inFlightReplayRequeueReason(t, ctx, database); got != "cross_scope_replay" {
				t.Fatalf("item requeue reason = %q, want cross_scope_replay", got)
			}
			if workItemReplayBit(t, ctx, database, inFlightReplayItem) {
				t.Fatal("replay bit still set after the converted ACK, want cleared (one replay)")
			}
		})
	}

	// The worker's ACK holds the item's row lock, uncommitted, when the
	// targeted reopen starts. The flag waits on it; the ACK commits; the flag
	// rechecks and drops the now-succeeded row, and the succeeded listing that
	// runs after it reopens the item. Either way the item ends pending.
	t.Run("ack_committing_while_the_reopen_waits_still_replays", func(t *testing.T) {
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
		claimedAt := inFlightReplayWorld(t, ctx, database, at)

		ackDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		ackTx, err := ackDB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin ack: %v", err)
		}
		defer func() { _ = ackTx.Rollback() }()
		var ackPID int
		if err := ackTx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&ackPID); err != nil {
			t.Fatalf("ack pid: %v", err)
		}
		if err := ackInFlightReplay(ctx, SQLTx{Tx: ackTx}, claimedAt); err != nil {
			t.Fatalf("held production Ack: %v", err)
		}

		reopenStore := NewIngestionStore(SQLDB{DB: openReducerFairnessClaimerDB(t, ctx, targetDSN)})
		reopenStore.Now = func() time.Time { return at.Add(2 * time.Minute) }
		done := make(chan error, 1)
		go func() {
			_, err := reopenStore.TargetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil,
				[]backfill.ScopeGenerationPartition{inFlightReplayPartition}, map[backfill.ScopeGenerationPartition]struct{}{})
			done <- err
		}()
		waitForBlockedBackend(t, ctx, database, ackPID)
		if err := ackTx.Commit(); err != nil {
			t.Fatalf("commit ack: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("targeted reopen: %v", err)
		}
		if got := inFlightReplayOwed(t, ctx, database); got != 0 {
			t.Fatalf("owed f2-00 rows = %d, want 0", got)
		}
		if got := workItemStatus(t, ctx, database, inFlightReplayItem); got != "pending" {
			t.Fatalf("item after ACK-then-reopen = %q, want pending (no lost replay)", got)
		}
		if got := inFlightReplayRequeueReason(t, ctx, database); got != "maintenance_reopen" {
			t.Fatalf("item requeue reason = %q, want maintenance_reopen (the listing reopened it)", got)
		}
	})
}

// f2LivePartitionList is every partition of the F2 corpus.
func f2LivePartitionList() []backfill.ScopeGenerationPartition {
	out := make([]backfill.ScopeGenerationPartition, f2LivePartitions)
	for i := range out {
		out[i] = backfill.ScopeGenerationPartition{
			ScopeID:      "git:f2-" + twoDigit(i),
			GenerationID: "gen-f2-" + twoDigit(i),
		}
	}
	return out
}

func twoDigit(i int) string {
	return fmt.Sprintf("%02d", i)
}
