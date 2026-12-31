// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11184 disposable PostgreSQL proof that a replayed reducer dead letter keeps its attempt count with the baseline rebased to it: a code_call_materialization row dead-lettered at attempt 3 replays to pending with attempt 3 and baseline 3, claims at attempt 4 on the production claim path, and its first counting failure retries instead of dead-lettering; isolated bootstrapped database per test; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"testing"
	"time"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/recovery"
)

const reducerReplayBaselineProofScope = "replay-baseline-11184"

// TestReducerReplayBaselineLiveCycle is the #11184 live half of the
// failing-first regression: the production recovery replay moves a reducer
// dead letter at attempt 3 back to pending keeping attempt_count 3 with
// replay_attempt_baseline 3, the production ClaimBatch claims it at attempt 4
// with the baseline on the intent, and the production Fail of one counting
// retryable error retries the row instead of dead-lettering it. On main the
// Fail dead-lettered at once (4 < 3 false).
func TestReducerReplayBaselineLiveCycle(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "reducer-replay-baseline",
		"set ESHU_POSTGRES_DSN to run the reducer replay baseline proof")

	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('`+reducerReplayBaselineProofScope+`', 'repository', 'git', 'proof/replay-baseline', 'git',
          'proof/replay-baseline', now(), now(), 'active', 'gen-live');
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at,
    status, activated_at
) VALUES ('gen-live', '`+reducerReplayBaselineProofScope+`', 'push', now() - interval '1 hour',
    now() - interval '1 hour', 'active', now() - interval '1 hour');
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_class, failure_message, payload, created_at, updated_at
) VALUES ('work-replayed', '`+reducerReplayBaselineProofScope+`', 'gen-live', 'reducer',
    'code_call_materialization', 'dead_letter',
    3, 'retry_exhausted', 'proof: three counting failures',
    '{"entity_key":"repo-1","reason":"replay baseline proof","fact_id":"fact-1","source_system":"git"}'::jsonb,
    now(), now());
`); err != nil {
		t.Fatalf("seed replay baseline proof: %v", err)
	}

	now := time.Now().UTC()
	store := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: db})
	result, err := store.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
		Stage:    recovery.StageReducer,
		ScopeIDs: []string{reducerReplayBaselineProofScope},
	}, now)
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v, want nil", err)
	}
	if result.Replayed != 1 {
		t.Fatalf("ReplayFailedWorkItems() replayed = %d, want 1", result.Replayed)
	}

	var status string
	var attempts, baseline int
	if err := db.QueryRowContext(ctx, `SELECT status, attempt_count, replay_attempt_baseline FROM fact_work_items WHERE work_item_id = 'work-replayed'`).Scan(&status, &attempts, &baseline); err != nil {
		t.Fatalf("read replayed work item: %v", err)
	}
	if status != "pending" || attempts != 3 || baseline != 3 {
		t.Fatalf("replayed work item = %s attempt %d baseline %d, want pending/3/3: the replay must keep the count and rebase the baseline",
			status, attempts, baseline)
	}

	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "replay-baseline-proof", time.Minute)
	queue.RetryDelay = time.Second
	queue.MaxAttempts = 3
	queue.Now = func() time.Time { return time.Now().UTC() }
	intents, err := queue.ClaimBatch(ctx, 1)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v, want nil", err)
	}
	if len(intents) != 1 {
		t.Fatalf("ClaimBatch() claimed %d items, want 1", len(intents))
	}
	intent := intents[0]
	if intent.AttemptCount != 4 {
		t.Fatalf("claimed AttemptCount = %d, want 4", intent.AttemptCount)
	}
	if intent.ReplayAttemptBaseline != 3 {
		t.Fatalf("claimed ReplayAttemptBaseline = %d, want 3", intent.ReplayAttemptBaseline)
	}

	if err := queue.Fail(ctx, intent, replayBaselineCountingError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'work-replayed'`).Scan(&status); err != nil {
		t.Fatalf("read failed work item: %v", err)
	}
	if status != "retrying" {
		t.Fatalf("status after first counting failure = %q, want retrying: a replayed reducer dead letter must get a fresh retry allowance", status)
	}
}
