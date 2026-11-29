// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestSnapshotStatusReaderBeginFactoryAndReadinessFailures(t *testing.T) {
	beginErr := errors.New("begin unavailable")
	store := snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return nil, beginErr }}
	reader := NewSnapshotStatusReader(store, func(db.Queryer) status.Reader { t.Fatal("factory called after begin failure"); return nil }, nil)
	if _, err := reader.ReadStatusSnapshot(t.Context(), time.Now()); !errors.Is(err, beginErr) {
		t.Fatalf("begin error = %v", err)
	}
	tx := &snapshotTxStub{}
	store.begin = func(context.Context) (db.ReadTransaction, error) { return tx, nil }
	reader = NewSnapshotStatusReader(store, func(db.Queryer) status.Reader { return nil }, nil)
	if _, err := reader.ReadStatusSnapshot(t.Context(), time.Now()); err == nil || tx.rollbacks != 1 {
		t.Fatalf("nil factory result error=%v rollback=%d", err, tx.rollbacks)
	}
	reader = NewSnapshotStatusReader(nil, nil, nil)
	if _, err := reader.ReadStatusSnapshot(t.Context(), time.Now()); err == nil {
		t.Fatal("missing store/factory accepted")
	}
	base := &store
	checker := NewSnapshotStatusReader(base, func(q db.Queryer) status.Reader {
		if q != base {
			t.Fatal("readiness factory did not receive base guarded store")
		}
		return snapshotReaderStub{ready: func(context.Context) error { return beginErr }}
	}, nil).(status.ReadinessChecker)
	if err := checker.CheckStatusReadiness(t.Context()); !errors.Is(err, beginErr) || tx.commits != 0 || tx.rollbacks != 1 {
		t.Fatalf("readiness error=%v commit=%d rollback=%d", err, tx.commits, tx.rollbacks)
	}
	unsupported := NewSnapshotStatusReader(store, func(db.Queryer) status.Reader {
		return snapshotReadOnlyStub{}
	}, nil).(status.ReadinessChecker)
	if err := unsupported.CheckStatusReadiness(t.Context()); err == nil {
		t.Fatal("unsupported readiness silently succeeded")
	}
}

type snapshotReadOnlyStub struct{}

func (snapshotReadOnlyStub) ReadStatusSnapshot(context.Context, time.Time) (status.RawSnapshot, error) {
	return status.RawSnapshot{}, nil
}

func (snapshotReadOnlyStub) ReadStatusSnapshotFiltered(context.Context, time.Time, status.SnapshotSelection) (status.RawSnapshot, error) {
	return status.RawSnapshot{}, nil
}

func TestSnapshotStatusReaderReadScanDecodeAndRollbackErrors(t *testing.T) {
	for _, name := range []string{"query", "scan", "decode"} {
		t.Run(name, func(t *testing.T) {
			primary := errors.New(name)
			closeErr := errors.New("connection close")
			tx := &snapshotTxStub{rollbackErr: errors.Join(sql.ErrTxDone, closeErr)}
			reader := NewSnapshotStatusReader(snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
				func(db.Queryer) status.Reader {
					return snapshotReaderStub{read: func(context.Context, status.SnapshotSelection) (status.RawSnapshot, error) {
						return status.RawSnapshot{AsOf: time.Now()}, primary
					}}
				}, nil)
			raw, err := reader.ReadStatusSnapshot(t.Context(), time.Now())
			if !raw.AsOf.IsZero() || !errors.Is(err, primary) || !errors.Is(err, closeErr) || errors.Is(err, sql.ErrTxDone) || tx.commits != 0 || tx.rollbacks != 1 {
				t.Fatalf("raw=%v error=%v commit=%d rollback=%d", raw.AsOf, err, tx.commits, tx.rollbacks)
			}
		})
	}
}

func TestSnapshotStatusReaderEarlierDeadlineAndPanicRollback(t *testing.T) {
	parent, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	tx := &snapshotTxStub{}
	store := snapshotBeginStub{begin: func(ctx context.Context) (db.ReadTransaction, error) {
		got, _ := ctx.Deadline()
		if got.After(deadline) {
			t.Fatalf("status deadline %v extended parent %v", got, deadline)
		}
		return tx, nil
	}}
	reader := NewSnapshotStatusReader(store, func(db.Queryer) status.Reader {
		return snapshotReaderStub{read: func(ctx context.Context, _ status.SnapshotSelection) (status.RawSnapshot, error) {
			<-ctx.Done()
			return status.RawSnapshot{}, ctx.Err()
		}}
	}, nil)
	if _, err := reader.ReadStatusSnapshot(parent, time.Now()); !errors.Is(err, context.DeadlineExceeded) || tx.rollbacks != 1 {
		t.Fatalf("deadline error=%v rollback=%d", err, tx.rollbacks)
	}
	panicked := &snapshotTxStub{}
	reader = NewSnapshotStatusReader(snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return panicked, nil }},
		func(db.Queryer) status.Reader { panic("decode panic") }, nil)
	func() {
		defer func() {
			if recovered := recover(); recovered != "decode panic" {
				t.Fatalf("panic = %v", recovered)
			}
		}()
		_, _ = reader.ReadStatusSnapshot(t.Context(), time.Now())
	}()
	if panicked.rollbacks != 1 || panicked.commits != 0 {
		t.Fatalf("panic cleanup commit=%d rollback=%d", panicked.commits, panicked.rollbacks)
	}
}

func TestSnapshotStatusReaderConcurrentIndependentTransactions(t *testing.T) {
	const n = 8
	var mu sync.Mutex
	transactions := make([]*snapshotTxStub, 0, n)
	store := snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) {
		tx := &snapshotTxStub{}
		mu.Lock()
		transactions = append(transactions, tx)
		mu.Unlock()
		return tx, nil
	}}
	reader := NewSnapshotStatusReader(store, func(q db.Queryer) status.Reader {
		tx := q.(*snapshotTxStub)
		return snapshotReaderStub{read: func(context.Context, status.SnapshotSelection) (status.RawSnapshot, error) {
			if tx.commits != 0 {
				return status.RawSnapshot{}, errors.New("premature commit")
			}
			return status.RawSnapshot{AsOf: time.Now()}, nil
		}}
	}, nil)
	var wg sync.WaitGroup
	failures := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := reader.ReadStatusSnapshot(t.Context(), time.Now()); failures <- err }()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(transactions) != n {
		t.Fatalf("transactions=%d, want %d", len(transactions), n)
	}
	for i, tx := range transactions {
		if tx.commits != 1 || tx.rollbacks != 0 {
			t.Fatalf("tx %d commit=%d rollback=%d", i, tx.commits, tx.rollbacks)
		}
	}
}

func TestSnapshotStatusReaderSpanReportsTerminalPhase(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		readErr, commitErr, rollbackErr error
		phase, outcome                  string
	}{
		{"ok", nil, nil, nil, "commit", "ok"},
		{"read", errors.New("read failed"), nil, nil, "read", "error"},
		{"deadline", context.DeadlineExceeded, nil, nil, "read", "deadline"},
		{"rollback", errors.New("read failed"), nil, errors.New("rollback failed"), "rollback", "error"},
		{"commit", nil, errors.New("commit failed"), nil, "commit", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			tx := &snapshotTxStub{commitErr: tc.commitErr, rollbackErr: tc.rollbackErr}
			reader := NewSnapshotStatusReader(snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
				func(db.Queryer) status.Reader {
					return snapshotReaderStub{read: func(context.Context, status.SnapshotSelection) (status.RawSnapshot, error) {
						return status.RawSnapshot{}, tc.readErr
					}}
				},
				provider.Tracer("test"))
			_, _ = reader.ReadStatusSnapshot(t.Context(), time.Now())
			ended := recorder.Ended()
			if len(ended) != 1 || ended[0].Name() != StatusSnapshotSpanName {
				t.Fatalf("spans=%v", ended)
			}
			attrs := map[attribute.Key]string{}
			for _, a := range ended[0].Attributes() {
				attrs[a.Key] = a.Value.AsString()
			}
			if attrs[attribute.Key(statusSnapshotPhaseKey)] != tc.phase || attrs[attribute.Key(statusSnapshotOutcomeKey)] != tc.outcome {
				t.Fatalf("span attributes=%v, want %s/%s", attrs, tc.phase, tc.outcome)
			}
		})
	}
}

func decodeSnapshotTimeoutLogs(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

func TestSnapshotStatusReaderInternalTimeoutWrapsUnavailableAndLogs(t *testing.T) {
	t.Parallel()

	const shortLimit = 20 * time.Millisecond
	selection := status.SnapshotSelection{IncludeCollectorFactEvidence: true}

	t.Run("read phase deadline wraps ErrReaderUnavailable and warns", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		recorder := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
		tx := &snapshotTxStub{}
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
			factory: func(db.Queryer) status.Reader {
				return snapshotReaderStub{read: func(ctx context.Context, _ status.SnapshotSelection) (status.RawSnapshot, error) {
					<-ctx.Done()
					return status.RawSnapshot{}, ctx.Err()
				}}
			},
			tracer: provider.Tracer("test"),
			limit:  shortLimit,
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		raw, err := reader.ReadStatusSnapshotFiltered(t.Context(), time.Now(), selection)
		if !raw.AsOf.IsZero() {
			t.Fatalf("raw = %+v, want zero snapshot", raw)
		}
		if !errors.Is(err, db.ErrReaderUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want joined db.ErrReaderUnavailable and context.DeadlineExceeded", err)
		}
		if tx.rollbacks != 1 || tx.commits != 0 {
			t.Fatalf("commit=%d rollback=%d, want 0/1", tx.commits, tx.rollbacks)
		}
		records := decodeSnapshotTimeoutLogs(t, &logs)
		if len(records) != 1 {
			t.Fatalf("timeout log count = %d, want 1; logs=%s", len(records), logs.String())
		}
		rec := records[0]
		if rec["level"] != "WARN" || rec["msg"] != "status snapshot read timed out" {
			t.Fatalf("log record = %#v, want WARN status snapshot read timed out", rec)
		}
		if rec["phase"] != "read" || rec["limit"] != shortLimit.String() {
			t.Fatalf("log phase/limit = %v/%v, want read/%s", rec["phase"], rec["limit"], shortLimit.String())
		}
		if dur, ok := rec["duration_seconds"].(float64); !ok || dur <= 0 {
			t.Fatalf("log duration_seconds = %#v, want > 0", rec["duration_seconds"])
		}
		if sel, ok := rec["selection"].(string); !ok || !strings.Contains(sel, "fact=true") || !strings.Contains(sel, "registry=false") {
			t.Fatalf("log selection = %#v, want selection summary naming fact/registry flags", rec["selection"])
		}
		ended := recorder.Ended()
		if len(ended) != 1 {
			t.Fatalf("spans = %d, want 1", len(ended))
		}
		attrs := map[attribute.Key]string{}
		for _, a := range ended[0].Attributes() {
			attrs[a.Key] = a.Value.AsString()
		}
		if attrs[attribute.Key(statusSnapshotPhaseKey)] != "read" || attrs[attribute.Key(statusSnapshotOutcomeKey)] != "deadline" {
			t.Fatalf("span attributes = %v, want read/deadline", attrs)
		}
	})

	t.Run("driver error returned after internal deadline still wraps unavailable and deadline", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		driverErr := errors.New("ERROR: canceling statement due to user request (SQLSTATE 57014)")
		tx := &snapshotTxStub{}
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
			factory: func(db.Queryer) status.Reader {
				return snapshotReaderStub{read: func(ctx context.Context, _ status.SnapshotSelection) (status.RawSnapshot, error) {
					<-ctx.Done()
					return status.RawSnapshot{}, driverErr
				}}
			},
			tracer: noop.NewTracerProvider().Tracer("test"),
			limit:  shortLimit,
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(t.Context(), time.Now(), selection)
		if !errors.Is(err, db.ErrReaderUnavailable) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, driverErr) {
			t.Fatalf("err = %v, want ErrReaderUnavailable + DeadlineExceeded + driverErr", err)
		}
		if records := decodeSnapshotTimeoutLogs(t, &logs); len(records) != 1 {
			t.Fatalf("timeout log count = %d, want 1", len(records))
		}
	})

	t.Run("begin phase deadline wraps unavailable and logs phase begin", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(ctx context.Context) (db.ReadTransaction, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
			factory: func(db.Queryer) status.Reader { t.Fatal("factory must not run"); return nil },
			tracer:  noop.NewTracerProvider().Tracer("test"),
			limit:   shortLimit,
			logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(t.Context(), time.Now(), selection)
		if !errors.Is(err, db.ErrReaderUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want ErrReaderUnavailable + DeadlineExceeded", err)
		}
		records := decodeSnapshotTimeoutLogs(t, &logs)
		if len(records) != 1 || records[0]["phase"] != "begin" {
			t.Fatalf("records = %#v, want 1 record with phase=begin", records)
		}
	})
}

func TestSnapshotStatusReaderNonInternalFailuresDoNotWrapUnavailableOrWarn(t *testing.T) {
	t.Parallel()

	t.Run("caller cancellation", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		parent, cancel := context.WithCancel(t.Context())
		tx := &snapshotTxStub{}
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
			factory: func(db.Queryer) status.Reader {
				return snapshotReaderStub{read: func(ctx context.Context, _ status.SnapshotSelection) (status.RawSnapshot, error) {
					cancel()
					<-ctx.Done()
					return status.RawSnapshot{}, ctx.Err()
				}}
			},
			tracer: noop.NewTracerProvider().Tracer("test"),
			limit:  time.Second,
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(parent, time.Now(), status.SnapshotSelection{})
		if !errors.Is(err, context.Canceled) || errors.Is(err, db.ErrReaderUnavailable) {
			t.Fatalf("err = %v, want context.Canceled without db.ErrReaderUnavailable", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected timeout log on caller cancel: %s", logs.String())
		}
	})

	t.Run("caller earlier deadline", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		parent, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		tx := &snapshotTxStub{}
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
			factory: func(db.Queryer) status.Reader {
				return snapshotReaderStub{read: func(ctx context.Context, _ status.SnapshotSelection) (status.RawSnapshot, error) {
					<-ctx.Done()
					return status.RawSnapshot{}, ctx.Err()
				}}
			},
			tracer: noop.NewTracerProvider().Tracer("test"),
			limit:  time.Second,
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(parent, time.Now(), status.SnapshotSelection{})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, db.ErrReaderUnavailable) {
			t.Fatalf("err = %v, want context.DeadlineExceeded without db.ErrReaderUnavailable", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected timeout log on caller deadline: %s", logs.String())
		}
	})

	t.Run("non-deadline read error", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		readErr := errors.New("syntax error in status query")
		tx := &snapshotTxStub{}
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(context.Context) (db.ReadTransaction, error) { return tx, nil }},
			factory: func(db.Queryer) status.Reader {
				return snapshotReaderStub{read: func(context.Context, status.SnapshotSelection) (status.RawSnapshot, error) {
					return status.RawSnapshot{}, readErr
				}}
			},
			tracer: noop.NewTracerProvider().Tracer("test"),
			limit:  time.Second,
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(t.Context(), time.Now(), status.SnapshotSelection{})
		if !errors.Is(err, readErr) || errors.Is(err, db.ErrReaderUnavailable) {
			t.Fatalf("err = %v, want readErr without db.ErrReaderUnavailable", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected timeout log on non-deadline error: %s", logs.String())
		}
	})

	t.Run("unqualified snapshot export stays permanent even after deadline", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		reader := snapshotStatusReader{
			store: snapshotBeginStub{begin: func(ctx context.Context) (db.ReadTransaction, error) {
				<-ctx.Done()
				return nil, db.ErrSnapshotExportUnqualified
			}},
			factory: func(db.Queryer) status.Reader { t.Fatal("factory must not run"); return nil },
			tracer:  noop.NewTracerProvider().Tracer("test"),
			limit:   15 * time.Millisecond,
			logger:  slog.New(slog.NewJSONHandler(&logs, nil)),
		}

		_, err := reader.ReadStatusSnapshotFiltered(t.Context(), time.Now(), status.SnapshotSelection{})
		if !errors.Is(err, db.ErrSnapshotExportUnqualified) || errors.Is(err, db.ErrReaderUnavailable) {
			t.Fatalf("err = %v, want ErrSnapshotExportUnqualified without db.ErrReaderUnavailable", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected timeout log on unqualified snapshot export: %s", logs.String())
		}
	})
}
