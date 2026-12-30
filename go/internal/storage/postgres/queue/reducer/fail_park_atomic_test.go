// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossscope "github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// atomicParkStep records one operation on atomicParkRecordingDB with whether
// it ran inside a transaction ("tx") or directly on the pool ("pool").
type atomicParkStep struct {
	scope string // "pool" or "tx"
	op    string // "begin", "exec", "query", "commit", "rollback"
	query string
	args  []any
}

type atomicParkRecordingDB struct {
	mu             sync.Mutex
	steps          []atomicParkStep
	beginErr       error
	commitErr      error
	commitErrors   []error // consumed in order before commitErr
	execErrors     []error
	queryErrors    []error
	retryMatchRows []int64 // defaults to 1 when empty
	satisfied      bool
}

func (d *atomicParkRecordingDB) Begin(context.Context) (db.Transaction, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.steps = append(d.steps, atomicParkStep{scope: "pool", op: "begin"})
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return &atomicParkRecordingTx{owner: d}, nil
}

func (d *atomicParkRecordingDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return d.recordExec("pool", query, args)
}

func (d *atomicParkRecordingDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return d.recordQuery("pool", query, args)
}

func (d *atomicParkRecordingDB) recordExec(scope, query string, args []any) (sql.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.steps = append(d.steps, atomicParkStep{scope: scope, op: "exec", query: query, args: append([]any(nil), args...)})
	if len(d.execErrors) > 0 {
		err := d.execErrors[0]
		d.execErrors = d.execErrors[1:]
		if err != nil {
			return nil, err
		}
	}
	return fakeResult{}, nil
}

func (d *atomicParkRecordingDB) recordQuery(scope, query string, args []any) (db.Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.steps = append(d.steps, atomicParkStep{scope: scope, op: "query", query: query, args: append([]any(nil), args...)})
	if len(d.queryErrors) > 0 {
		err := d.queryErrors[0]
		d.queryErrors = d.queryErrors[1:]
		if err != nil {
			return nil, err
		}
	}
	if strings.Contains(query, "SELECT (SELECT count(*) FROM done) AS matched") {
		matched := int64(1)
		if len(d.retryMatchRows) > 0 {
			matched = d.retryMatchRows[0]
			d.retryMatchRows = d.retryMatchRows[1:]
		}
		return &queueFakeRows{rows: [][]any{{matched}}}, nil
	}
	if query == tryBlockingActivationsQuery {
		return &queueFakeRows{}, nil
	}
	if query == WaitingSatisfiedQuery || query == narrowedCorpusWaitSatisfiedQuery {
		return &queueFakeRows{rows: [][]any{{d.satisfied}}}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(1), int64(1)}}}, nil
	}
	return &queueFakeRows{}, nil
}

type atomicParkRecordingTx struct{ owner *atomicParkRecordingDB }

func (t *atomicParkRecordingTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	return t.owner.recordExec("tx", query, args)
}

func (t *atomicParkRecordingTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	return t.owner.recordQuery("tx", query, args)
}

func (t *atomicParkRecordingTx) Commit() error {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	t.owner.steps = append(t.owner.steps, atomicParkStep{scope: "tx", op: "commit"})
	if len(t.owner.commitErrors) > 0 {
		err := t.owner.commitErrors[0]
		t.owner.commitErrors = t.owner.commitErrors[1:]
		return err
	}
	return t.owner.commitErr
}

func (t *atomicParkRecordingTx) Rollback() error {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	t.owner.steps = append(t.owner.steps, atomicParkStep{scope: "tx", op: "rollback"})
	return nil
}

func newAtomicParkTestQueue(database db.ExecQueryer, instruments *telemetry.Instruments, now time.Time) ReducerQueue {
	return ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    30 * time.Second,
		MaxAttempts:   3,
		Instruments:   instruments,
		Now:           func() time.Time { return now },
	}
}

// TestReducerQueueFailParkAtomicOrder pins the #12617 statement sequence:
// BEGIN; lease-fenced retry UPDATE; wait-row INSERT; COMMIT; then the
// separate post-commit satisfaction re-check on the pool. The retry UPDATE
// runs first so the failer takes the fact_work_items row lock before any
// reducer_waiting_items row, the same order RelationshipStore.lockAndWake
// uses (lockInflightOwnGateConsumersSQL, then WakeWaitingByKey).
func TestReducerQueueFailParkAtomicOrder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	rec := &atomicParkRecordingDB{}
	q := newAtomicParkTestQueue(rec, nil, now)
	intent := reducercontract.Intent{
		IntentID: "wi-order", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}

	if err := q.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if len(rec.steps) != 5 {
		t.Fatalf("steps = %d (%+v), want 5 (begin, tx retry update, tx insert, commit, pool recheck)", len(rec.steps), rec.steps)
	}
	if rec.steps[0].op != "begin" {
		t.Fatalf("step 0 = %+v, want begin", rec.steps[0])
	}
	if rec.steps[1].scope != "tx" || rec.steps[1].op != "query" || rec.steps[1].query != RetryReducerWorkQuery {
		t.Fatalf("step 1 = %+v, want tx RetryReducerWorkQuery", rec.steps[1])
	}
	if rec.steps[2].scope != "tx" || rec.steps[2].op != "exec" || !strings.Contains(rec.steps[2].query, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("step 2 = %+v, want tx wait-row INSERT", rec.steps[2])
	}
	if rec.steps[3].scope != "tx" || rec.steps[3].op != "commit" {
		t.Fatalf("step 3 = %+v, want tx commit", rec.steps[3])
	}
	if rec.steps[4].scope != "pool" || rec.steps[4].op != "query" || rec.steps[4].query != WaitingSatisfiedQuery {
		t.Fatalf("step 4 = %+v, want post-commit pool WaitingSatisfiedQuery", rec.steps[4])
	}
}

// TestReducerQueueFailParkRequiresBeginner proves a plain ExecQueryer without
// db.Beginner is rejected rather than falling back to non-atomic autocommits.
func TestReducerQueueFailParkRequiresBeginner(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	plain := &fakeExecQueryer{}
	q := newAtomicParkTestQueue(plain, nil, now)
	intent := reducercontract.Intent{
		IntentID: "wi-no-beginner", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}

	err := q.Fail(context.Background(), intent, cause)
	if err == nil || !strings.Contains(err.Error(), "Begin") {
		t.Fatalf("Fail() on non-Beginner error = %v, want missing Begin error", err)
	}
	if len(plain.execs) != 0 || len(plain.queries) != 0 {
		t.Fatalf("non-Beginner touched storage: execs=%d queries=%d, want 0/0", len(plain.execs), len(plain.queries))
	}
}

// TestReducerQueueFailParkClaimLostRollsBackInsert proves a zero-row retry
// UPDATE returns ErrReducerClaimRejected before any wait-row INSERT runs
// (the deferred rollback has nothing to undo), and runs no post-commit
// satisfaction re-check or requeue metrics.
func TestReducerQueueFailParkClaimLostRollsBackInsert(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("claim-lost"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	rec := &atomicParkRecordingDB{retryMatchRows: []int64{0}}
	q := newAtomicParkTestQueue(rec, instruments, now)
	intent := reducercontract.Intent{
		IntentID: "wi-lost", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}

	err = q.Fail(context.Background(), intent, cause)
	if !errors.Is(err, ErrReducerClaimRejected) {
		t.Fatalf("Fail() error = %v, want %v", err, ErrReducerClaimRejected)
	}
	if len(rec.steps) != 3 {
		t.Fatalf("steps = %d (%+v), want 3 (begin, tx retry 0-match, rollback) with no INSERT", len(rec.steps), rec.steps)
	}
	if rec.steps[1].scope != "tx" || rec.steps[1].query != RetryReducerWorkQuery {
		t.Fatalf("step 1 = %+v, want tx RetryReducerWorkQuery", rec.steps[1])
	}
	if rec.steps[2].op != "rollback" {
		t.Fatalf("step 2 = %+v, want rollback", rec.steps[2])
	}
	if got := counterByAttr(t, reader, "eshu_dp_reducer_requeue_total", telemetry.MetricDimensionReason, string(telemetry.RequeueReasonReadinessWait)); got != 0 {
		t.Fatalf("readiness_wait requeue count on claim lost = %d, want 0", got)
	}
}

// TestReducerQueueFailParkIndexRowRejected54000CommitsRetry verifies SQLSTATE
// 54000 rolls back the aborted park transaction and commits the retry UPDATE
// without a wait row, while any other SQLSTATE rolls back without retrying.
func TestReducerQueueFailParkIndexRowRejected54000CommitsRetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

	t.Run("54000 rolls back park tx and commits retry without wait row", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("54000"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		rec := &atomicParkRecordingDB{execErrors: []error{&pgconn.PgError{Code: "54000", Message: "btree limit"}}}
		q := newAtomicParkTestQueue(rec, instruments, now)
		intent := reducercontract.Intent{
			IntentID: "wi-54000", ScopeID: "scope-1", GenerationID: "gen-2",
			Domain: reducer.DomainWorkloadMaterialization, AttemptCount: 1,
		}
		if err := q.Fail(context.Background(), intent, narrowCapCause{blocking: []string{"scope-a"}}); err != nil {
			t.Fatalf("Fail() error = %v, want nil", err)
		}
		// begin -> tx retry UPDATE -> tx insert (54000) -> rollback -> pool
		// retry UPDATE (no wait row, no recheck).
		if len(rec.steps) != 5 {
			t.Fatalf("steps = %d (%+v), want 5", len(rec.steps), rec.steps)
		}
		if rec.steps[0].op != "begin" || rec.steps[1].scope != "tx" || rec.steps[1].query != RetryReducerWorkQuery ||
			rec.steps[2].scope != "tx" || rec.steps[3].op != "rollback" {
			t.Fatalf("unexpected tx rollback sequence: %+v", rec.steps[:4])
		}
		if rec.steps[4].scope != "pool" || rec.steps[4].op != "query" || rec.steps[4].query != RetryReducerWorkQuery {
			t.Fatalf("step 4 = %+v, want pool RetryReducerWorkQuery", rec.steps[4])
		}
		if got := keyBoundedCounts(t, reader); got[waitingKeyBoundedReasonIndexRowRejected] != 1 {
			t.Fatalf("key bounded counts = %v, want index_row_rejected=1", got)
		}
	})

	t.Run("non-54000 insert error rolls back and does not issue retry update", func(t *testing.T) {
		t.Parallel()
		pgErr := &pgconn.PgError{Code: "40001", Message: "serialization failure"}
		rec := &atomicParkRecordingDB{execErrors: []error{pgErr}}
		q := newAtomicParkTestQueue(rec, nil, now)
		intent := reducercontract.Intent{
			IntentID: "wi-40001", ScopeID: "scope-1", GenerationID: "gen-2",
			Domain: reducer.DomainWorkloadMaterialization, AttemptCount: 1,
		}
		err := q.Fail(context.Background(), intent, narrowCapCause{blocking: []string{"scope-a"}})
		if !errors.Is(err, pgErr) {
			t.Fatalf("Fail() error = %v, want wrapped %v", err, pgErr)
		}
		if len(rec.steps) != 4 || rec.steps[3].op != "rollback" {
			t.Fatalf("steps = %+v, want [begin, tx retry update, tx insert, rollback] with no pool retry", rec.steps)
		}
		if rec.steps[1].scope != "tx" || rec.steps[1].query != RetryReducerWorkQuery {
			t.Fatalf("step 1 = %+v, want the single tx retry update", rec.steps[1])
		}
	})

	t.Run("54000 on a cut key still counts the cut", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("54000-cut"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		rec := &atomicParkRecordingDB{execErrors: []error{&pgconn.PgError{Code: "54000", Message: "btree limit"}}}
		q := newAtomicParkTestQueue(rec, instruments, now)
		intent := reducercontract.Intent{
			IntentID: "wi-54000-cut", ScopeID: "scope-1", GenerationID: "gen-2",
			Domain: reducer.DomainWorkloadMaterialization, AttemptCount: 1,
		}
		// 600 blocking scopes render a cut key (plan.Cut), so the 54000
		// branch must count the cut it rejected as well as the rejection.
		if err := q.Fail(context.Background(), intent, narrowCapCause{blocking: manyScopeIDs(600)}); err != nil {
			t.Fatalf("Fail() error = %v, want nil", err)
		}
		got := keyBoundedCounts(t, reader)
		if got[waitingKeyBoundedReasonIndexRowRejected] != 1 || got[waitingKeyBoundedReasonCut] != 1 {
			t.Fatalf("key bounded counts = %v, want index_row_rejected=1 and cut=1", got)
		}
	})
}

// TestReducerQueueFailParkMultiRowProducerTerminalAtomic verifies multi-row
// producer-terminal waits insert all domain rows (in sorted key order) + retry
// UPDATE in ONE transaction, then re-check each key after commit.
func TestReducerQueueFailParkMultiRowProducerTerminalAtomic(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	rec := &atomicParkRecordingDB{}
	q := newAtomicParkTestQueue(rec, nil, now)
	intent := reducercontract.Intent{
		IntentID: "wi-multi-prod", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSupplyChainImpact, AttemptCount: 1,
	}
	// Pass domains in reverse order to verify deterministic sorted insertion.
	cause := crossscope.NewProducerNotReadyError(
		reducer.DomainSupplyChainImpact, "scope-1", "gen-2",
		[]reducercontract.Domain{reducer.DomainWorkloadMaterialization, reducer.DomainContainerImageIdentity},
	)

	if err := q.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	// begin, tx retry UPDATE, tx insert(container_image_identity),
	// tx insert(workload_materialization), commit, pool recheck #1, #2.
	if len(rec.steps) != 7 {
		t.Fatalf("steps = %d (%+v), want 7", len(rec.steps), rec.steps)
	}
	if rec.steps[0].op != "begin" {
		t.Fatalf("step 0 = %+v, want begin", rec.steps[0])
	}
	if rec.steps[1].scope != "tx" || rec.steps[1].query != RetryReducerWorkQuery {
		t.Fatalf("step 1 = %+v, want tx RetryReducerWorkQuery", rec.steps[1])
	}
	key0, _ := rec.steps[2].args[2].(string)
	key1, _ := rec.steps[3].args[2].(string)
	if rec.steps[2].scope != "tx" || rec.steps[3].scope != "tx" || key0 >= key1 {
		t.Fatalf("multi-row inserts not sorted in one tx: key0=%q key1=%q", key0, key1)
	}
	if rec.steps[4].scope != "tx" || rec.steps[4].op != "commit" {
		t.Fatalf("step 4 = %+v, want commit", rec.steps[4])
	}
	for i := 5; i <= 6; i++ {
		if rec.steps[i].scope != "pool" || rec.steps[i].query != WaitingSatisfiedQuery {
			t.Fatalf("step %d = %+v, want post-commit pool WaitingSatisfiedQuery", i, rec.steps[i])
		}
	}
}

// TestReducerQueueFailParkNarrowedCorpusKeyAtomic verifies narrowed corpus
// waits commit wait INSERT + retry UPDATE in one transaction, then run the
// post-commit rendezvous and narrowed satisfaction re-check on the pool.
func TestReducerQueueFailParkNarrowedCorpusKeyAtomic(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	rec := &atomicParkRecordingDB{}
	q := newAtomicParkTestQueue(rec, nil, now)
	intent := reducercontract.Intent{
		IntentID: "wi-narrow", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainWorkloadMaterialization, AttemptCount: 1,
	}
	cause := narrowCapCause{repos: []string{"repo-a"}, blocking: []string{"scope-blocker"}}

	if err := q.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	// begin, tx retry UPDATE, tx insert(narrowed), commit, pool tryBlockingActivations, pool narrowedCorpusWaitSatisfiedQuery
	if len(rec.steps) != 6 {
		t.Fatalf("steps = %d (%+v), want 6", len(rec.steps), rec.steps)
	}
	if rec.steps[0].op != "begin" || rec.steps[1].scope != "tx" || rec.steps[1].query != RetryReducerWorkQuery {
		t.Fatalf("unexpected begin/retry steps: %+v", rec.steps[:2])
	}
	if rec.steps[2].scope != "tx" || !strings.Contains(rec.steps[2].query, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("step 2 = %+v, want tx wait-row INSERT", rec.steps[2])
	}
	if keyArg, _ := rec.steps[2].args[2].(string); !strings.Contains(keyArg, "scope-blocker") {
		t.Fatalf("inserted wait key = %q, want narrowed blocking scope", keyArg)
	}
	if rec.steps[3].op != "commit" {
		t.Fatalf("unexpected commit step: %+v", rec.steps[3])
	}
	if rec.steps[4].scope != "pool" || rec.steps[4].query != tryBlockingActivationsQuery {
		t.Fatalf("step 4 = %+v, want post-commit rendezvous tryBlockingActivationsQuery", rec.steps[4])
	}
	if rec.steps[5].scope != "pool" || rec.steps[5].query != narrowedCorpusWaitSatisfiedQuery {
		t.Fatalf("step 5 = %+v, want post-commit narrowedCorpusWaitSatisfiedQuery", rec.steps[5])
	}
}

// TestReducerQueueFailParkContainerImageIdentityAtomic verifies the
// container_image_identity retry variant (with ClaimEpoch) gets the same atomic
// UPDATE-then-INSERT park transaction.
func TestReducerQueueFailParkContainerImageIdentityAtomic(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	rec := &atomicParkRecordingDB{}
	q := newAtomicParkTestQueue(rec, nil, now)
	intent := reducercontract.Intent{
		IntentID: "wi-cii", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainContainerImageIdentity, AttemptCount: 1, ClaimEpoch: 17,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}

	if err := q.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if len(rec.steps) != 5 {
		t.Fatalf("steps = %d (%+v), want 5", len(rec.steps), rec.steps)
	}
	if rec.steps[1].scope != "tx" || rec.steps[1].query != RetryContainerImageIdentityReducerWorkQuery {
		t.Fatalf("step 1 = %+v, want tx RetryContainerImageIdentityReducerWorkQuery", rec.steps[1])
	}
	if rec.steps[2].scope != "tx" || !strings.Contains(rec.steps[2].query, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("step 2 = %+v, want tx wait-row INSERT", rec.steps[2])
	}
	if got := rec.steps[1].args[7]; got != int64(17) {
		t.Fatalf("container identity ClaimEpoch arg = %v, want 17", got)
	}
	if rec.steps[3].op != "commit" || rec.steps[4].scope != "pool" || rec.steps[4].query != WaitingSatisfiedQuery {
		t.Fatalf("commit/recheck steps = %+v, want commit then pool recheck", rec.steps[3:])
	}
}

// TestReducerQueueFailParkPreservesWrappedErrors ensures %w wrapping survives
// across begin, retry, commit, and post-commit recheck errors.
func TestReducerQueueFailParkPreservesWrappedErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	sentinel := errors.New("boom-sentinel")
	intent := reducercontract.Intent{
		IntentID: "wi-wrap", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}

	for _, tc := range []struct {
		name string
		rec  *atomicParkRecordingDB
	}{
		{name: "begin error", rec: &atomicParkRecordingDB{beginErr: sentinel}},
		{name: "retry update error", rec: &atomicParkRecordingDB{queryErrors: []error{sentinel}}},
		{name: "commit error", rec: &atomicParkRecordingDB{commitErr: sentinel}},
		{name: "post-commit recheck error", rec: &atomicParkRecordingDB{queryErrors: []error{nil, sentinel}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := newAtomicParkTestQueue(tc.rec, nil, now).Fail(context.Background(), intent, cause)
			if !errors.Is(err, sentinel) {
				t.Fatalf("Fail() error = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}
