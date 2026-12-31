// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func TestCleanStringFilterValues(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "nil yields empty non-nil", in: nil, want: []string{}},
		{name: "empty yields empty", in: []string{}, want: []string{}},
		{name: "blanks dropped", in: []string{"", "  ", "\t"}, want: []string{}},
		{name: "trimmed", in: []string{" a ", "\tb\n"}, want: []string{"a", "b"}},
		{name: "duplicates after trim collapse", in: []string{"a", " a ", "a"}, want: []string{"a"}},
		{name: "sorted", in: []string{"c", "a", "b"}, want: []string{"a", "b", "c"}},
		{name: "case is preserved and significant", in: []string{"B", "a", "A", "b"}, want: []string{"A", "B", "a", "b"}},
		{name: "inner spaces kept", in: []string{"a b"}, want: []string{"a b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := pgshared.CleanStringFilterValues(tc.in)
			if got == nil {
				t.Fatal("got nil slice, want non-nil")
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("CleanStringFilterValues(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestListFactsByKindPageSize(t *testing.T) {
	if pgshared.ListFactsByKindPageSize != 500 {
		t.Fatalf("ListFactsByKindPageSize = %d, want 500 (factBatchSize)", pgshared.ListFactsByKindPageSize)
	}
}

type stubResult struct {
	n   int64
	err error
}

func (s stubResult) RowsAffected() (int64, error) { return s.n, s.err }

func TestRowsAffected(t *testing.T) {
	boom := errors.New("count boom")
	tests := []struct {
		name string
		res  interface{ RowsAffected() (int64, error) }
		want int64
	}{
		{name: "nil result is zero", res: nil, want: 0},
		{name: "positive count passes through", res: stubResult{n: 7}, want: 7},
		{name: "zero passes through", res: stubResult{n: 0}, want: 0},
		{name: "negative clamps to zero", res: stubResult{n: -3}, want: 0},
		{name: "error clamps to zero despite count", res: stubResult{n: 9, err: boom}, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pgshared.RowsAffected(tc.res); got != tc.want {
				t.Fatalf("RowsAffected = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSleepContext(t *testing.T) {
	t.Run("elapses and returns nil", func(t *testing.T) {
		start := time.Now()
		if err := pgshared.SleepContext(context.Background(), 5*time.Millisecond); err != nil {
			t.Fatalf("SleepContext: %v", err)
		}
		if elapsed := time.Since(start); elapsed < 5*time.Millisecond {
			t.Fatalf("returned after %v, want at least the 5ms wait", elapsed)
		}
	})

	t.Run("zero duration returns nil at once", func(t *testing.T) {
		if err := pgshared.SleepContext(context.Background(), 0); err != nil {
			t.Fatalf("SleepContext(0): %v", err)
		}
	})

	t.Run("pre-cancelled context returns ctx.Err without waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		err := pgshared.SleepContext(ctx, time.Hour)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("waited %v despite cancellation", elapsed)
		}
	})

	t.Run("deadline returns DeadlineExceeded", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		err := pgshared.SleepContext(ctx, time.Hour)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestClassifyWinnersWakeError(t *testing.T) {
	t.Run("lock timeout and deadlock become retryable contention", func(t *testing.T) {
		for _, code := range []string{"55P03", "40P01"} {
			pgErr := &pgconn.PgError{Code: code, Message: "locked"}
			wrapped := fmt.Errorf("wake statement: %w", pgErr)
			got := pgshared.ClassifyWinnersWakeError(wrapped)
			var contention pgshared.WinnersWakeContentionError
			if !errors.As(got, &contention) {
				t.Fatalf("code %s classified as %T, want WinnersWakeContentionError", code, got)
			}
			if !contention.Retryable() {
				t.Fatalf("code %s: Retryable() = false, want true", code)
			}
			if !errors.Is(got, wrapped) || !errors.Is(got, pgErr) {
				t.Fatalf("code %s: unwrap chain lost the driver error: %v", code, got)
			}
			if !strings.HasPrefix(got.Error(), "wake winners waiting items: lock contention, retrying: ") {
				t.Fatalf("code %s: Error() = %q", code, got.Error())
			}
			if !strings.Contains(got.Error(), wrapped.Error()) {
				t.Fatalf("code %s: Error() = %q, want it to name the cause %q", code, got.Error(), wrapped)
			}
		}
	})

	t.Run("other SQLSTATEs pass through unchanged", func(t *testing.T) {
		pgErr := &pgconn.PgError{Code: "23505", Message: "unique"}
		if got := pgshared.ClassifyWinnersWakeError(pgErr); got != error(pgErr) {
			t.Fatalf("got = %v, want the bare pg error", got)
		}
	})

	t.Run("non-pg errors pass through unchanged", func(t *testing.T) {
		boom := errors.New("boom")
		if got := pgshared.ClassifyWinnersWakeError(boom); got != boom {
			t.Fatalf("got = %v, want the bare boom", got)
		}
	})

	t.Run("nil stays nil", func(t *testing.T) {
		if got := pgshared.ClassifyWinnersWakeError(nil); got != nil {
			t.Fatalf("got = %v, want nil", got)
		}
	})

	t.Run("contention error shape", func(t *testing.T) {
		cause := errors.New("driver says no")
		got := pgshared.ClassifyWinnersWakeError(fmt.Errorf("outer: %w", &pgconn.PgError{Code: "55P03"}))
		var contention pgshared.WinnersWakeContentionError
		if !errors.As(got, &contention) {
			t.Fatalf("classified as %T, want contention", got)
		}
		if contention.Unwrap() == nil || errors.Is(contention.Unwrap(), cause) {
			t.Fatalf("Unwrap() = %v, want the classified input error", contention.Unwrap())
		}
	})
}

func TestWinnersWakeConstants(t *testing.T) {
	if pgshared.DefaultWinnersWakeLockTimeout != 2*time.Second {
		t.Fatalf("DefaultWinnersWakeLockTimeout = %v, want 2s", pgshared.DefaultWinnersWakeLockTimeout)
	}
	if pgshared.WinnersWakeLockTimeoutSQL != `SELECT set_config('lock_timeout', $1, true)` {
		t.Fatalf("WinnersWakeLockTimeoutSQL = %q", pgshared.WinnersWakeLockTimeoutSQL)
	}
}

func TestCompletionWakeSleepAndLockedWriteBatchHelpers(t *testing.T) {
	if pgshared.DefaultCompletionWakeLockTimeout != 2*time.Second {
		t.Fatalf("DefaultCompletionWakeLockTimeout = %v, want 2s", pgshared.DefaultCompletionWakeLockTimeout)
	}
	if pgshared.CompletionWakeMaxContentionRetries != 2 {
		t.Fatalf("CompletionWakeMaxContentionRetries = %d, want 2", pgshared.CompletionWakeMaxContentionRetries)
	}
	if delay := pgshared.CompletionWakeContentionBackoff(); delay < 50*time.Millisecond || delay > 150*time.Millisecond {
		t.Fatalf("CompletionWakeContentionBackoff() = %v, want in [50ms, 150ms]", delay)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pgshared.WaitCompletionWakeRetry(canceled, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitCompletionWakeRetry(canceled) = %v, want context.Canceled", err)
	}
	if err := pgshared.WaitCompletionWakeRetry(context.Background(), 0); err != nil {
		t.Fatalf("WaitCompletionWakeRetry(0) = %v, want nil", err)
	}
	if !pgshared.LockedWriteBatchExecModeSupported(pgx.QueryExecModeCacheStatement) {
		t.Fatal("LockedWriteBatchExecModeSupported(CacheStatement) = false, want true")
	}
	if pgshared.LockedWriteBatchExecModeSupported(pgx.QueryExecModeSimpleProtocol) {
		t.Fatal("LockedWriteBatchExecModeSupported(SimpleProtocol) = true, want false")
	}
	batch := pgshared.NewLockedWriteBatch(db.LockedWriteBatch{
		LockSQL:  "SELECT 0.0",
		WriteSQL: "UPDATE work_items SET x = 1",
	})
	if batch.Len() != 4 {
		t.Fatalf("NewLockedWriteBatch().Len() = %d, want 4", batch.Len())
	}
	if _, err := (pgshared.SQLDB{}).ExecLockedWriteBatch(context.Background(), db.LockedWriteBatch{}); err == nil {
		t.Fatal("SQLDB{}.ExecLockedWriteBatch() error = nil, want nil-database error")
	}
}
