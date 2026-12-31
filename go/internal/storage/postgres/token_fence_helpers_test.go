// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type claimTokenWorkState struct {
	status        string
	leaseOwner    string
	claimUntil    sql.NullTime
	lastAttemptAt time.Time
	attemptCount  int
	visibleAt     sql.NullTime
	failureClass  sql.NullString
	failureText   sql.NullString
	updatedAt     time.Time
}

func seedClaimTokenDeploymentWork(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, generationID, entityKey string,
	now time.Time,
) string {
	t.Helper()
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "claim-token-seed", time.Minute)
	queue.Now = func() time.Time { return now }
	intent := runtime.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainDeploymentMapping,
		EntityKey:    entityKey,
		Reason:       "exact claim token fence proof",
		FactID:       "fact-" + entityKey,
		SourceSystem: "git",
	}
	if _, err := queue.Enqueue(ctx, []runtime.ReducerIntent{intent}); err != nil {
		t.Fatalf("seed deployment work: %v", err)
	}
	return reducerqueue.ReducerWorkItemID(intent)
}

func claimTokenClaimOne(t *testing.T, ctx context.Context, queue reducerqueue.ReducerQueue) reducercontract.Intent {
	t.Helper()
	intents := claimTokenClaimMany(t, ctx, queue, 1)
	if len(intents) != 1 {
		t.Fatalf("ClaimBatch() returned %d intents, want 1", len(intents))
	}
	return intents[0]
}

func claimTokenClaimMany(t *testing.T, ctx context.Context, queue reducerqueue.ReducerQueue, limit int) []reducercontract.Intent {
	t.Helper()
	intents, err := queue.ClaimBatch(ctx, limit)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	return intents
}

func readClaimTokenWorkState(t *testing.T, ctx context.Context, database *sql.DB, workItemID string) claimTokenWorkState {
	t.Helper()
	var state claimTokenWorkState
	err := database.QueryRowContext(ctx, `
SELECT status, COALESCE(lease_owner, ''), claim_until, last_attempt_at,
       attempt_count, visible_at, failure_class, failure_message, updated_at
FROM fact_work_items
WHERE work_item_id = $1`, workItemID).Scan(
		&state.status,
		&state.leaseOwner,
		&state.claimUntil,
		&state.lastAttemptAt,
		&state.attemptCount,
		&state.visibleAt,
		&state.failureClass,
		&state.failureText,
		&state.updatedAt,
	)
	if err != nil {
		t.Fatalf("read work item %q: %v", workItemID, err)
	}
	return state
}

func expireClaimTokenLease(t *testing.T, ctx context.Context, database *sql.DB, workItemID string) {
	t.Helper()
	setClaimTokenLeaseTTL(t, ctx, database, workItemID, -time.Second)
}

func setClaimTokenLeaseTTL(t *testing.T, ctx context.Context, database *sql.DB, workItemID string, ttl time.Duration) {
	t.Helper()
	if _, err := database.ExecContext(ctx,
		`UPDATE fact_work_items SET claim_until = clock_timestamp() + $2::interval WHERE work_item_id = $1`,
		workItemID, ttl.String(),
	); err != nil {
		t.Fatalf("set claim lease TTL: %v", err)
	}
}
