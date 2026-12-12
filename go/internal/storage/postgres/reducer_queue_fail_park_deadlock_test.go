// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func parkDeadlockErr() error {
	return &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
}

func newParkDeadlockInstruments(t *testing.T, meterName string) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter(meterName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

func newParkDeadlockQueue(rec *atomicParkRecordingDB, instruments *telemetry.Instruments, now time.Time) ReducerQueue {
	q := newAtomicParkTestQueue(rec, instruments, now)
	q.ClaimConflictBackoff = time.Microsecond
	return q
}

func parkDeadlockIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "wi-deadlock", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
}

func parkDeadlockCause() error {
	return reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}
}

func countParkSteps(rec *atomicParkRecordingDB, scope, op, query string) int {
	n := 0
	for _, step := range rec.steps {
		if step.scope == scope && step.op == op && (query == "" || step.query == query) {
			n++
		}
	}
	return n
}

func parkDeadlockRetries(t *testing.T, reader *sdkmetric.ManualReader, phase string) int64 {
	t.Helper()
	return counterByAttr(t, reader, "eshu_dp_reducer_waiting_park_deadlock_retries_total",
		telemetry.MetricDimensionPhase, phase)
}

func parkRequeues(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	return counterByAttr(t, reader, "eshu_dp_reducer_requeue_total",
		telemetry.MetricDimensionReason, string(telemetry.RequeueReasonReadinessWait))
}

// TestReducerQueueFailParkDeadlockRetryTxThenSuccess proves one 40P01 abort
// of the park transaction (on the wait INSERT or on COMMIT) rolls back and
// re-runs the whole transaction, and recordRetryOutcome fires exactly once,
// after the commit that sticks (#12617 R1).
func TestReducerQueueFailParkDeadlockRetryTxThenSuccess(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name string
		rec  *atomicParkRecordingDB
	}{
		{name: "deadlock on wait insert", rec: &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}}},
		{name: "deadlock on commit", rec: &atomicParkRecordingDB{commitErrors: []error{parkDeadlockErr()}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-tx")
			q := newParkDeadlockQueue(tc.rec, instruments, now)

			if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
				t.Fatalf("Fail() error = %v, want nil after one retried 40P01", err)
			}
			if got := countParkSteps(tc.rec, "pool", "begin", ""); got != 2 {
				t.Fatalf("begins = %d (%+v), want 2 (whole transaction re-run)", got, tc.rec.steps)
			}
			if got := countParkSteps(tc.rec, "tx", "query", retryReducerWorkQuery); got != 2 {
				t.Fatalf("tx retry UPDATEs = %d, want 2", got)
			}
			if got := parkRequeues(t, reader); got != 1 {
				t.Fatalf("recordRetryOutcome requeues = %d, want exactly 1", got)
			}
			if got := parkDeadlockRetries(t, reader, "park_transaction"); got != 1 {
				t.Fatalf("park_transaction deadlock retries = %d, want 1", got)
			}
		})
	}
}

// TestReducerQueueFailParkDeadlockExhaustion proves the shared claim bound
// (reducerClaimConflictAttempts) caps the park retries and the returned
// error still wraps the last PgError so errors.As finds code 40P01.
func TestReducerQueueFailParkDeadlockExhaustion(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-exhaustion")
	rec := &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr(), parkDeadlockErr(), parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)

	err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "40P01" {
		t.Fatalf("Fail() error = %v, want wrapped PgError 40P01 reachable via errors.As", err)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != reducerClaimConflictAttempts {
		t.Fatalf("begins = %d, want the shared bound %d", got, reducerClaimConflictAttempts)
	}
	if got := countParkSteps(rec, "tx", "rollback", ""); got != reducerClaimConflictAttempts {
		t.Fatalf("rollbacks = %d, want %d (one per aborted attempt)", got, reducerClaimConflictAttempts)
	}
	if got := parkRequeues(t, reader); got != 0 {
		t.Fatalf("recordRetryOutcome requeues = %d, want 0 (no commit stuck)", got)
	}
	if got, want := parkDeadlockRetries(t, reader, "park_transaction"), int64(reducerClaimConflictAttempts-1); got != want {
		t.Fatalf("park_transaction deadlock retries = %d, want %d", got, want)
	}
}

// TestReducerQueueFailParkDeadlockClaimLostOnRetry proves a zero-row retry
// UPDATE on a retried attempt returns ErrReducerClaimRejected before any
// second wait INSERT, not a generic error.
func TestReducerQueueFailParkDeadlockClaimLostOnRetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-claim-lost")
	rec := &atomicParkRecordingDB{
		execErrors:     []error{parkDeadlockErr()},
		retryMatchRows: []int64{1, 0},
	}
	q := newParkDeadlockQueue(rec, instruments, now)

	err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause())
	if !errors.Is(err, ErrReducerClaimRejected) {
		t.Fatalf("Fail() error = %v, want %v", err, ErrReducerClaimRejected)
	}
	if got := countParkSteps(rec, "tx", "exec", ""); got != 1 {
		t.Fatalf("tx wait INSERTs = %d (%+v), want 1 (none on the claim-lost retry)", got, rec.steps)
	}
	if got := parkRequeues(t, reader); got != 0 {
		t.Fatalf("recordRetryOutcome requeues = %d, want 0", got)
	}
}

// TestReducerQueueFailParkDeadlockRecheckOnlyReruns proves a 40P01 in the
// post-commit satisfaction re-check re-runs only that re-check: the park
// transaction commits once and recordRetryOutcome fires exactly once.
func TestReducerQueueFailParkDeadlockRecheckOnlyReruns(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-recheck")
	// Query order: tx retry UPDATE (ok), pool recheck (40P01), pool recheck (ok).
	rec := &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)

	if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
		t.Fatalf("Fail() error = %v, want nil after one retried recheck 40P01", err)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != 1 {
		t.Fatalf("begins = %d, want 1 (park transaction must not re-run)", got)
	}
	if got := countParkSteps(rec, "tx", "commit", ""); got != 1 {
		t.Fatalf("commits = %d, want 1", got)
	}
	if got := countParkSteps(rec, "pool", "query", waitingSatisfiedQuery); got != 2 {
		t.Fatalf("pool rechecks = %d (%+v), want 2", got, rec.steps)
	}
	if got := parkRequeues(t, reader); got != 1 {
		t.Fatalf("recordRetryOutcome requeues = %d, want exactly 1", got)
	}
	if got := parkDeadlockRetries(t, reader, "recheck"); got != 1 {
		t.Fatalf("recheck deadlock retries = %d, want 1", got)
	}
	if got := parkDeadlockRetries(t, reader, "park_transaction"); got != 0 {
		t.Fatalf("park_transaction deadlock retries = %d, want 0", got)
	}
}
