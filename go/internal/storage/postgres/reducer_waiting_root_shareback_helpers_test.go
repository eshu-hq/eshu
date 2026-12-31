// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// reducer_waiting_root_shareback_helpers_test.go holds copies of the
// reducer_waiting harness helpers that the root-retained waiting proofs
// (those depending on root-unexported seams) still share after the rest
// of the cluster moved to readiness/wait; the originals live there.

func openWaitingDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10876 waiting proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
}

func readWaitingRow(t *testing.T, ctx context.Context, db *sql.DB, id string) waitingRowState {
	t.Helper()
	var out waitingRowState
	if err := db.QueryRowContext(ctx, `
SELECT status, attempt_count, failure_class, visible_at FROM fact_work_items WHERE work_item_id = $1`, id).
		Scan(&out.status, &out.attempts, &out.failureClass, &out.visibleAt); err != nil {
		t.Fatalf("read waiting row %s: %v", id, err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*), min(waits_for_kind), min(first_deferred_at) FROM reducer_waiting_items WHERE work_item_id = $1`, id).
		Scan(&out.waitRows, &out.waitKind, &out.firstDeferred); err != nil {
		t.Fatalf("read waiting waits %s: %v", id, err)
	}
	return out
}

func pingedFairnessDB(t *testing.T, ctx context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres pool: %v", err)
	}
	return db
}

func ownGenerationPhaseRow(scopeID, genID string, keyspace gpphase.Keyspace, phase gpphase.Phase) gpphase.PhaseState {
	now := time.Unix(0, 0).UTC()
	return gpphase.PhaseState{
		Key: gpphase.PhaseKey{
			ScopeID: scopeID, AcceptanceUnitID: scopeID, SourceRunID: genID,
			GenerationID: genID, Keyspace: keyspace,
		},
		Phase: phase, CommittedAt: now, UpdatedAt: now,
	}
}

func claimWaitingRow(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) (reducerqueue.ReducerQueue, reducercontract.Intent) {
	t.Helper()
	queue := newOwnGateQueue(db, clock, domains...)
	intent, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("claim waiting row: ok=%v err=%v", ok, err)
	}
	return queue, intent
}

func seedNarrowWaitScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, rgStatus string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, at, genID); err != nil {
		t.Fatalf("seed narrow wait scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ($1, $2, $3, $4, $4)`, genID, scopeID, rgStatus, at); err != nil {
		t.Fatalf("seed narrow wait relationship generation %s: %v", genID, err)
	}
	// The queue row's generation FK needs the scope generation row the
	// fence predicate itself never reads.
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES ($2, $1, 'synthetic', FALSE, $3, $3, 'active')
ON CONFLICT DO NOTHING`, scopeID, genID, at); err != nil {
		t.Fatalf("seed narrow wait scope generation %s: %v", genID, err)
	}
}

func newCommitHold(t *testing.T) (hook func(), reached <-chan struct{}, release func()) {
	t.Helper()
	reachedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var reachedOnce, releaseOnce sync.Once
	hook = func() {
		reachedOnce.Do(func() { close(reachedCh) })
		<-releaseCh
	}
	release = func() {
		releaseOnce.Do(func() { close(releaseCh) })
	}
	t.Cleanup(release)
	return hook, reachedCh, release
}

func narrowQueueState(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) (string, int, time.Time) {
	t.Helper()
	var status string
	var attempts int
	var visibleAt time.Time
	if err := db.QueryRowContext(ctx,
		`SELECT status, attempt_count, visible_at FROM fact_work_items WHERE work_item_id = $1`, workItemID).
		Scan(&status, &attempts, &visibleAt); err != nil {
		t.Fatalf("read narrow queue row %s: %v", workItemID, err)
	}
	return status, attempts, visibleAt
}

type holdBeforeCommitDB struct {
	SQLDB
	onBeforeCommit func()
}

func (d holdBeforeCommitDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &holdBeforeCommitTx{Transaction: tx, onBeforeCommit: d.onBeforeCommit}, nil
}

type holdBeforeCommitTx struct {
	db.Transaction
	onBeforeCommit func()
	sawWake        bool
}

func (t *holdBeforeCommitTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if isWaitingWakeStatement(query) {
		t.sawWake = true
	}
	return t.Transaction.QueryContext(ctx, query, args...)
}

func (t *holdBeforeCommitTx) Commit() error {
	if t.sawWake && t.onBeforeCommit != nil {
		t.onBeforeCommit()
	}
	return t.Transaction.Commit()
}

func isWaitingWakeStatement(query string) bool {
	return query == reducerqueue.WakeWinnersWatermarkQuery ||
		query == reducerqueue.ReopenWaitingRowsQuery ||
		query == reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery
}

func countNarrowWaits(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, workItemID).Scan(&count); err != nil {
		t.Fatalf("count narrow waits for %s: %v", workItemID, err)
	}
	return count
}

func ackContentionLoop(wg *sync.WaitGroup, stop <-chan struct{}, errs *contentionErrors, source string, step func() error) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			errs.add(source, step())
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

func seedNarrowRetryRow(t *testing.T, ctx context.Context, db *sql.DB, workItemID, scopeID, genID, domain, failureClass string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    last_attempt_at, visible_at, failure_class, failure_message, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'retrying', 1, $5::timestamptz, $5::timestamptz + interval '10 minutes', $6, 'narrow wait proof', '{}'::jsonb, $5::timestamptz, $5::timestamptz)`,
		workItemID, scopeID, genID, domain, at, failureClass); err != nil {
		t.Fatalf("seed narrow retry row %s: %v", workItemID, err)
	}
}

func requireNoNewDeadlocks(t *testing.T, ctx context.Context, db *sql.DB, before int64) {
	t.Helper()
	if got := databaseDeadlocks(t, ctx, db); got != before {
		t.Fatalf("pg_stat_database.deadlocks moved %d -> %d during the round", before, got)
	}
}

func parkWaitingAtomicallyForTest(
	ctx context.Context,
	database *sql.DB,
	intent reducercontract.Intent,
	entry reducerqueue.WaitingDeferral,
	cause error,
	producerDomains []reducercontract.Domain,
	now time.Time,
) (bool, error) {
	plan := reducerqueue.PlanWaitingPark(intent, entry, cause, producerDomains)
	if len(plan.Keys) == 0 {
		return false, nil
	}
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "", 0)
	err := queue.RetryWithAtomicPark(ctx, intent, entry, plan, atomicParkTestRetryQuery,
		[]any{intent.IntentID, now.Add(reducerqueue.WaitingBackstopDelay)},
		telemetry.RequeueReasonReadinessWait, entry.FailureClass, now)
	return true, err
}

type narrowWaitTestCause struct {
	repos    []string
	blocking []string
}

func narrowWaitIntent(workItemID, scopeID, genID string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     workItemID,
		ScopeID:      scopeID,
		GenerationID: genID,
		Domain:       "workload_materialization",
	}
}

func narrowWaitEntry() reducerqueue.WaitingDeferral {
	return reducerqueue.WaitingDeferral{
		FailureClass:  "workload_materialization_resolution_not_ready",
		WaitsForKind:  reducerqueue.WaitingKindRelationshipGenerationActive,
		WakeSite:      reducerqueue.WaitingWakeSiteInTx,
		ProvidingSave: "test activation",
	}
}

func ackContentionSnapshot(c *contentionErrors) ([]string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.errs...), c.deadlocks
}

type waitingRowState struct {
	status        string
	attempts      int
	failureClass  sql.NullString
	visibleAt     sql.NullTime
	waitRows      int
	waitKind      sql.NullString
	firstDeferred sql.NullTime
}

const atomicParkTestRetryQuery = `
WITH done AS (
    UPDATE fact_work_items
    SET status = 'retrying', visible_at = $2, updated_at = $2
    WHERE work_item_id = $1
    RETURNING work_item_id
)
SELECT (SELECT count(*) FROM done) AS matched
`

func (e narrowWaitTestCause) Error() string { return "narrow wait test cause" }

func (e narrowWaitTestCause) CorpusWaitRepoIDs() []string { return e.repos }

func (e narrowWaitTestCause) CorpusWaitBlockingScopeIDs() []string { return e.blocking }
