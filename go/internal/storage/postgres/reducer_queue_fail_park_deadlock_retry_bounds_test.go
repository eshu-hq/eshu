// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReducerQueueFailParkDeadlockRecheckExhaustion proves the shared claim
// bound (reducerClaimConflictAttempts) also caps the post-commit re-check
// phase: three 40P01 aborts of the satisfaction query exhaust it, the
// returned error still wraps the last PgError so errors.As finds code
// 40P01, and the retry outcome stays recorded exactly once because the park
// transaction committed before the re-check ran (#12617 R1).
func TestReducerQueueFailParkDeadlockRecheckExhaustion(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-recheck-exhaustion")
	// Query order: tx retry UPDATE (ok), then one satisfaction query per
	// re-check attempt, each aborted with 40P01.
	rec := &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr(), parkDeadlockErr(), parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)

	err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "40P01" {
		t.Fatalf("Fail() error = %v, want wrapped PgError 40P01 reachable via errors.As", err)
	}
	if got := countParkSteps(rec, "pool", "query", waitingSatisfiedQuery); got != reducerClaimConflictAttempts {
		t.Fatalf("pool satisfaction queries = %d (%+v), want the shared bound %d", got, rec.steps, reducerClaimConflictAttempts)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != 1 {
		t.Fatalf("begins = %d, want 1 (park transaction must not re-run)", got)
	}
	if got := countParkSteps(rec, "tx", "commit", ""); got != 1 {
		t.Fatalf("commits = %d, want 1", got)
	}
	if got := parkRequeues(t, reader); got != 1 {
		t.Fatalf("recordRetryOutcome requeues = %d, want exactly 1 (recorded at the committed park)", got)
	}
	if got, want := parkDeadlockRetries(t, reader, "recheck"), int64(reducerClaimConflictAttempts-1); got != want {
		t.Fatalf("recheck deadlock retries = %d, want %d", got, want)
	}
	if got := parkDeadlockRetries(t, reader, "park_transaction"); got != 0 {
		t.Fatalf("park_transaction deadlock retries = %d, want 0", got)
	}
}

// TestReducerQueueFailParkDeadlockRecheckWakeReruns proves a 40P01 raised by
// the re-check's wake statement (reopenWaitingRowsQuery, the statement that
// can actually deadlock against a concurrent park) re-runs only the
// re-check: the park transaction commits once, the satisfaction query and
// the wake each run twice, and Fail succeeds (#12617 R1).
func TestReducerQueueFailParkDeadlockRecheckWakeReruns(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-recheck-wake")
	// Query order: tx retry UPDATE (ok), pool satisfaction (ok, satisfied),
	// pool wake (40P01); the retried re-check then runs satisfaction and
	// wake clean.
	rec := &atomicParkRecordingDB{satisfied: true, queryErrors: []error{nil, nil, parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)

	if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
		t.Fatalf("Fail() error = %v, want nil after one retried wake 40P01", err)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != 1 {
		t.Fatalf("begins = %d, want 1 (park transaction must not re-run)", got)
	}
	if got := countParkSteps(rec, "tx", "commit", ""); got != 1 {
		t.Fatalf("commits = %d, want 1", got)
	}
	if got := countParkSteps(rec, "pool", "query", waitingSatisfiedQuery); got != 2 {
		t.Fatalf("pool satisfaction queries = %d (%+v), want 2", got, rec.steps)
	}
	if got := countParkSteps(rec, "pool", "query", reopenWaitingRowsQuery); got != 2 {
		t.Fatalf("pool wake queries = %d (%+v), want 2", got, rec.steps)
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
	if got := counterByAttr(t, reader, "eshu_dp_reducer_waiting_wake_total", telemetry.MetricDimensionOutcome, "error"); got != 1 {
		t.Fatalf("waiting wake outcome=error = %d, want 1 (the aborted wake)", got)
	}
	if got := counterByAttr(t, reader, "eshu_dp_reducer_waiting_wake_total", telemetry.MetricDimensionOutcome, "reopened"); got != 1 {
		t.Fatalf("waiting wake outcome=reopened = %d, want 1 (the retried wake)", got)
	}
}

// TestReducerQueueFailParkDeadlockBackoffCancelTxPhase proves cancellation
// during the transaction-phase backoff ends Fail with the context error and
// no second park attempt: the claim-conflict backoff is an hour, the
// context deadline is ~50ms, and the wait INSERT deadlocks persistently in
// intent (only the first attempt may run).
func TestReducerQueueFailParkDeadlockBackoffCancelTxPhase(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-cancel-tx")
	rec := &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)
	q.ClaimConflictBackoff = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := q.Fail(ctx, parkDeadlockIntent(), parkDeadlockCause())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Fail() error = %v, want wrapped %v from the interrupted backoff", err, context.DeadlineExceeded)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != 1 {
		t.Fatalf("begins = %d (%+v), want exactly 1 (no attempt after the cancelled backoff)", got, rec.steps)
	}
	if got := parkDeadlockRetries(t, reader, "park_transaction"); got != 1 {
		t.Fatalf("park_transaction deadlock retries = %d, want 1 (counted before the backoff)", got)
	}
	if got := parkRequeues(t, reader); got != 0 {
		t.Fatalf("recordRetryOutcome requeues = %d, want 0 (no commit stuck)", got)
	}
}

// TestReducerQueueFailParkDeadlockBackoffCancelRecheckPhase is the
// re-check-phase analogue: cancellation during the re-check backoff ends
// Fail with the context error after exactly one satisfaction query, with
// the park already committed and its outcome recorded once.
func TestReducerQueueFailParkDeadlockBackoffCancelRecheckPhase(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-cancel-recheck")
	// Query order: tx retry UPDATE (ok), pool satisfaction (40P01).
	rec := &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}}
	q := newParkDeadlockQueue(rec, instruments, now)
	q.ClaimConflictBackoff = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := q.Fail(ctx, parkDeadlockIntent(), parkDeadlockCause())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Fail() error = %v, want wrapped %v from the interrupted backoff", err, context.DeadlineExceeded)
	}
	if got := countParkSteps(rec, "pool", "begin", ""); got != 1 {
		t.Fatalf("begins = %d, want 1", got)
	}
	if got := countParkSteps(rec, "tx", "commit", ""); got != 1 {
		t.Fatalf("commits = %d, want 1 (the park committed before the re-check)", got)
	}
	if got := countParkSteps(rec, "pool", "query", waitingSatisfiedQuery); got != 1 {
		t.Fatalf("pool satisfaction queries = %d (%+v), want exactly 1 (no re-check after the cancelled backoff)", got, rec.steps)
	}
	if got := parkDeadlockRetries(t, reader, "recheck"); got != 1 {
		t.Fatalf("recheck deadlock retries = %d, want 1 (counted before the backoff)", got)
	}
	if got := parkRequeues(t, reader); got != 1 {
		t.Fatalf("recordRetryOutcome requeues = %d, want exactly 1", got)
	}
}

// parkDeadlockLogRecord is one captured slog record: level, message, and
// attributes flattened by key.
type parkDeadlockLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

// parkDeadlockLogCapture is a slog.Handler that records every record at
// every level, so a downgraded level still lands and fails the level
// assertion instead of vanishing.
type parkDeadlockLogCapture struct {
	mu      sync.Mutex
	records []parkDeadlockLogRecord
}

func (h *parkDeadlockLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *parkDeadlockLogCapture) Handle(_ context.Context, r slog.Record) error {
	rec := parkDeadlockLogRecord{level: r.Level, msg: r.Message, attrs: map[string]any{}}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, rec)
	return nil
}

func (h *parkDeadlockLogCapture) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *parkDeadlockLogCapture) WithGroup(string) slog.Handler { return h }

// TestReducerQueueFailParkDeadlockRetryWarnLog pins the operator signal for
// one retried park deadlock in each phase: exactly one WARN record
// "reducer waiting park deadlock; retrying park" carrying the phase,
// attempt, bound, intent, and failure_class attributes.
func TestReducerQueueFailParkDeadlockRetryWarnLog(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name  string
		rec   *atomicParkRecordingDB
		phase string
	}{
		{
			name:  "park transaction phase",
			rec:   &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}},
			phase: "park_transaction",
		},
		{
			name:  "recheck phase",
			rec:   &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}},
			phase: "recheck",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruments, _ := newParkDeadlockInstruments(t, "park-deadlock-warn-log")
			capture := &parkDeadlockLogCapture{}
			q := newParkDeadlockQueue(tc.rec, instruments, now)
			q.Logger = slog.New(capture)

			if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
				t.Fatalf("Fail() error = %v, want nil after one retried 40P01", err)
			}
			if len(capture.records) != 1 {
				t.Fatalf("captured log records = %+v, want exactly 1", capture.records)
			}
			got := capture.records[0]
			if got.level != slog.LevelWarn {
				t.Fatalf("log level = %v, want %v", got.level, slog.LevelWarn)
			}
			if got.msg != "reducer waiting park deadlock; retrying park" {
				t.Fatalf("log message = %q, want %q", got.msg, "reducer waiting park deadlock; retrying park")
			}
			if got.attrs[telemetry.MetricDimensionPhase] != tc.phase {
				t.Fatalf("log phase attr = %v, want %q (attrs %+v)", got.attrs[telemetry.MetricDimensionPhase], tc.phase, got.attrs)
			}
			if got.attrs["attempt"] != int64(1) {
				t.Fatalf("log attempt attr = %v (%T), want 1", got.attrs["attempt"], got.attrs["attempt"])
			}
			if got.attrs["max_attempts"] != int64(reducerClaimConflictAttempts) {
				t.Fatalf("log max_attempts attr = %v (%T), want %d", got.attrs["max_attempts"], got.attrs["max_attempts"], reducerClaimConflictAttempts)
			}
			if got.attrs["intent_id"] != "wi-deadlock" {
				t.Fatalf("log intent_id attr = %v, want %q", got.attrs["intent_id"], "wi-deadlock")
			}
			if got.attrs[telemetry.LogKeyFailureClass] != "deadlock" {
				t.Fatalf("log failure_class attr = %v, want %q", got.attrs[telemetry.LogKeyFailureClass], "deadlock")
			}
		})
	}
}
