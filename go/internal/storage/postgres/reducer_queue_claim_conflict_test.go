// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type reducerClaimConflictOutcome struct {
	queryErr error
	rowsErr  error
}

type reducerClaimConflictQueryer struct {
	mu       sync.Mutex
	outcomes []reducerClaimConflictOutcome
	calls    int
}

func (f *reducerClaimConflictQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (f *reducerClaimConflictQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.outcomes) == 0 {
		return &queueFakeRows{rows: [][]any{reducerClaimConflictRow()}}, nil
	}
	outcome := f.outcomes[0]
	f.outcomes = f.outcomes[1:]
	if outcome.queryErr != nil {
		return nil, outcome.queryErr
	}
	return &erroringRows{err: outcome.rowsErr}, nil
}

func reducerClaimConflictRow() []any {
	now := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	return []any{
		"reducer-item-12143",
		"scope-12143",
		"gen-12143",
		"deployment_mapping",
		1,
		int64(0),
		now,
		now,
		now,
		now,
		"",
		"",
		"",
		sql.NullString{},
		[]byte(`{"entity_key":"ek-12143","reason":"test","fact_id":"fact-12143","source_system":"git"}`),
	}
}

func newReducerClaimConflictQueue(database db.ExecQueryer) ReducerQueue {
	q := NewReducerQueue(database, "reducer-12143", time.Minute)
	q.ClaimConflictBackoff = time.Microsecond
	q.JitterSource = func() float64 { return 0.5 }
	return q
}

func TestReducerQueueClaimBatchRetriesDeadlockAndSerializationFailures(t *testing.T) {
	t.Parallel()

	database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
		{queryErr: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
		{rowsErr: &pgconn.PgError{Code: "40001", Message: "could not serialize access"}},
	}}
	var logBuf bytes.Buffer
	q := newReducerClaimConflictQueue(database)
	q.Logger = slog.New(slog.NewTextHandler(&logBuf, nil))
	instruments, reader := newEnqueueInstruments(t)
	q.Instruments = instruments

	intents, err := q.ClaimBatch(context.Background(), 8)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v, want nil after conflict retries", err)
	}
	if len(intents) != 1 || intents[0].IntentID != "reducer-item-12143" {
		t.Fatalf("ClaimBatch() = %+v, want single claimed reducer-item-12143", intents)
	}
	if got, want := database.calls, 3; got != want {
		t.Fatalf("claim attempts = %d, want %d", got, want)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	assertCounterPresentWithLabels(t, rm, "eshu_dp_queue_claim_conflict_retries_total",
		map[string]string{"queue": "reducer", "failure_class": "deadlock"})
	assertCounterPresentWithLabels(t, rm, "eshu_dp_queue_claim_conflict_retries_total",
		map[string]string{"queue": "reducer", "failure_class": "serialization_failure"})
	if got, want := counterTotal(rm, "eshu_dp_queue_claim_conflict_retries_total"), int64(2); got != want {
		t.Fatalf("claim conflict retries = %d, want %d", got, want)
	}

	logs := logBuf.String()
	for _, want := range []string{"queue=reducer", "failure_class=deadlock", "failure_class=serialization_failure", "lease_owner=reducer-12143"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("warning logs missing %q:\n%s", want, logs)
		}
	}
}

func TestReducerQueueClaimRetriesDeadlockAndSerializationFailures(t *testing.T) {
	t.Parallel()

	database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
		{queryErr: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
		{rowsErr: &pgconn.PgError{Code: "40001", Message: "could not serialize access"}},
	}}
	q := newReducerClaimConflictQueue(database)
	instruments, reader := newEnqueueInstruments(t)
	q.Instruments = instruments

	intent, ok, err := q.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v, want nil after conflict retries", err)
	}
	if !ok || intent.IntentID != "reducer-item-12143" {
		t.Fatalf("Claim() = (%+v, %v), want claimed reducer-item-12143", intent, ok)
	}
	if got, want := database.calls, 3; got != want {
		t.Fatalf("claim attempts = %d, want %d", got, want)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	assertCounterPresentWithLabels(t, rm, "eshu_dp_queue_claim_conflict_retries_total",
		map[string]string{"queue": "reducer", "failure_class": "deadlock"})
	assertCounterPresentWithLabels(t, rm, "eshu_dp_queue_claim_conflict_retries_total",
		map[string]string{"queue": "reducer", "failure_class": "serialization_failure"})
	if got, want := counterTotal(rm, "eshu_dp_queue_claim_conflict_retries_total"), int64(2); got != want {
		t.Fatalf("claim conflict retries = %d, want %d", got, want)
	}
}

func TestReducerQueueClaimAndBatchReportConflictAfterBoundedRetries(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		code string
	}{
		{name: "deadlock", code: "40P01"},
		{name: "serialization", code: "40001"},
	} {
		t.Run("batch_"+tc.name, func(t *testing.T) {
			t.Parallel()
			pgFailure := &pgconn.PgError{Code: tc.code, Message: "transient conflict"}
			outcomes := make([]reducerClaimConflictOutcome, reducerClaimConflictAttempts+1)
			for i := range outcomes {
				outcomes[i] = reducerClaimConflictOutcome{queryErr: pgFailure}
			}
			database := &reducerClaimConflictQueryer{outcomes: outcomes}
			q := newReducerClaimConflictQueue(database)

			intents, err := q.ClaimBatch(context.Background(), 8)
			if len(intents) != 0 {
				t.Fatalf("ClaimBatch() intents = %v, want empty on exhausted retries", intents)
			}
			if !errors.Is(err, failure.ErrWorkClaimConflict) {
				t.Fatalf("ClaimBatch() error = %v, want ErrWorkClaimConflict", err)
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.code {
				t.Fatalf("ClaimBatch() error = %v, want wrapped SQLSTATE %s", err, tc.code)
			}
			if got, want := database.calls, reducerClaimConflictAttempts; got != want {
				t.Fatalf("claim attempts = %d, want bounded %d", got, want)
			}
		})

		t.Run("single_"+tc.name, func(t *testing.T) {
			t.Parallel()
			pgFailure := &pgconn.PgError{Code: tc.code, Message: "transient conflict"}
			outcomes := make([]reducerClaimConflictOutcome, reducerClaimConflictAttempts+1)
			for i := range outcomes {
				outcomes[i] = reducerClaimConflictOutcome{rowsErr: pgFailure}
			}
			database := &reducerClaimConflictQueryer{outcomes: outcomes}
			q := newReducerClaimConflictQueue(database)

			_, ok, err := q.Claim(context.Background())
			if ok {
				t.Fatal("Claim() ok = true, want false on exhausted retries")
			}
			if !errors.Is(err, failure.ErrWorkClaimConflict) {
				t.Fatalf("Claim() error = %v, want ErrWorkClaimConflict", err)
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.code {
				t.Fatalf("Claim() error = %v, want wrapped SQLSTATE %s", err, tc.code)
			}
			if got, want := database.calls, reducerClaimConflictAttempts; got != want {
				t.Fatalf("claim attempts = %d, want bounded %d", got, want)
			}
		})
	}
}

func TestReducerQueueClaimAndBatchDoNotRetryOtherErrors(t *testing.T) {
	t.Parallel()

	t.Run("batch", func(t *testing.T) {
		t.Parallel()
		database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
			{queryErr: &pgconn.PgError{Code: "42P01", Message: "undefined table"}},
		}}
		q := newReducerClaimConflictQueue(database)

		_, err := q.ClaimBatch(context.Background(), 8)
		if err == nil {
			t.Fatal("ClaimBatch() error = nil, want undefined-table error")
		}
		if errors.Is(err, failure.ErrWorkClaimConflict) {
			t.Fatalf("ClaimBatch() error = %v, must not wrap ErrWorkClaimConflict", err)
		}
		if got, want := database.calls, 1; got != want {
			t.Fatalf("claim attempts = %d, want %d", got, want)
		}
	})

	t.Run("single", func(t *testing.T) {
		t.Parallel()
		database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
			{queryErr: &pgconn.PgError{Code: "42P01", Message: "undefined table"}},
		}}
		q := newReducerClaimConflictQueue(database)

		_, _, err := q.Claim(context.Background())
		if err == nil {
			t.Fatal("Claim() error = nil, want undefined-table error")
		}
		if errors.Is(err, failure.ErrWorkClaimConflict) {
			t.Fatalf("Claim() error = %v, must not wrap ErrWorkClaimConflict", err)
		}
		if got, want := database.calls, 1; got != want {
			t.Fatalf("claim attempts = %d, want %d", got, want)
		}
	})
}

func TestReducerQueueClaimAndBatchStopConflictBackoffOnCancel(t *testing.T) {
	t.Parallel()

	t.Run("batch", func(t *testing.T) {
		t.Parallel()
		database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
			{queryErr: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
		}}
		q := NewReducerQueue(database, "reducer-12143", time.Minute)
		q.ClaimConflictBackoff = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()

		_, err := q.ClaimBatch(ctx, 8)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ClaimBatch() error = %v, want context.Canceled during backoff", err)
		}
		if got, want := database.calls, 1; got != want {
			t.Fatalf("claim attempts = %d, want %d", got, want)
		}
	})

	t.Run("single", func(t *testing.T) {
		t.Parallel()
		database := &reducerClaimConflictQueryer{outcomes: []reducerClaimConflictOutcome{
			{queryErr: &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}},
		}}
		q := NewReducerQueue(database, "reducer-12143", time.Minute)
		q.ClaimConflictBackoff = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()

		_, _, err := q.Claim(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Claim() error = %v, want context.Canceled during backoff", err)
		}
		if got, want := database.calls, 1; got != want {
			t.Fatalf("claim attempts = %d, want %d", got, want)
		}
	})
}

func TestReducerQueueClaimBatchLockedFencedQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"locked_fenced AS MATERIALIZED (",
		"pg_try_advisory_xact_lock(",
		"hashtextextended(",
		`work.conflict_domain COLLATE "C" ASC`,
		`COALESCE(work.conflict_key, work.scope_id) COLLATE "C" ASC`,
		`locked.work_item_id COLLATE "C" ASC`,
		"FROM locked_fenced",
		"WHERE work.work_item_id = locked_fenced.work_item_id",
	} {
		if !strings.Contains(claimReducerWorkBatchQuery, want) {
			t.Fatalf("claimReducerWorkBatchQuery missing #12143 deadlock-fence fragment %q", want)
		}
	}
	if !strings.Contains(reducerQueueLeaseMirrorCTE, `ORDER BY claimed.work_item_id COLLATE "C"`) {
		t.Fatalf("reducerQueueLeaseMirrorCTE missing deterministic work_item_id ordering")
	}
}
