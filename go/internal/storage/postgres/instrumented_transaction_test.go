// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// instrumentedTestBeginner is a fake ExecQueryer that also implements
// Beginner, returning a fake Transaction whose ExecContext calls are counted
// but never actually instrumented on their own -- proving that any histogram
// observation recorded for a call made through the transaction came from the
// WRAPPER InstrumentedDB.Begin applies, not from the fake itself.
type instrumentedTestBeginner struct {
	instrumentedTestExecQueryer
	txExecCalls        int
	readSnapshotBegins int
}

func (f *instrumentedTestBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	return &instrumentedTestTx{parent: f}, nil
}

func (f *instrumentedTestBeginner) BeginReadOnlyRepeatableRead(
	ctx context.Context,
) (db.Transaction, error) {
	f.readSnapshotBegins++
	return &instrumentedTestTx{parent: f}, nil
}

type instrumentedTestTx struct {
	parent     *instrumentedTestBeginner
	committed  bool
	rolledBack bool
}

func (tx *instrumentedTestTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx.parent.txExecCalls++
	return &instrumentedTestResult{}, nil
}

func (tx *instrumentedTestTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return &instrumentedTestRows{}, nil
}

func (tx *instrumentedTestTx) Commit() error   { tx.committed = true; return nil }
func (tx *instrumentedTestTx) Rollback() error { tx.rolledBack = true; return nil }

// TestInstrumentedDBBeginWrapsTransactionWithMetrics is the regression for the
// silent observability drop an unwrapped Begin left open (#5848 adjacent fix,
// caught by go/internal/replay/costcounting's aws_cloud_runtime_drift cost
// budget once that writer started routing real per-write statements through a
// transaction). Before the fix, InstrumentedDB.Begin returned the inner
// Beginner's transaction directly, so ExecContext calls made through it never
// reached PostgresQueryDuration -- this asserts they do now.
func TestInstrumentedDBBeginWrapsTransactionWithMetrics(t *testing.T) {
	fake := &instrumentedTestBeginner{}
	metricReader := metric.NewManualReader()
	meterProvider := metric.NewMeterProvider(metric.WithReader(metricReader))
	meter := meterProvider.Meter("test")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments failed: %v", err)
	}

	instrumented := &InstrumentedDB{Inner: fake, Instruments: instruments, StoreName: "aws_drift_admission"}

	ctx := context.Background()
	tx, err := instrumented.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO t VALUES ($1)", 1); err != nil {
		t.Fatalf("tx.ExecContext() error = %v", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM t WHERE id = $1", 1); err != nil {
		t.Fatalf("tx.ExecContext() error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("tx.Commit() error = %v", err)
	}

	if fake.txExecCalls != 2 {
		t.Fatalf("inner transaction ExecContext calls = %d, want 2", fake.txExecCalls)
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var observations uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_postgres_query_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("expected Histogram data type, got %T", m.Data)
			}
			for _, dp := range hist.DataPoints {
				observations += dp.Count
			}
		}
	}
	if observations != 2 {
		t.Fatalf(
			"eshu_dp_postgres_query_duration_seconds observations = %d, want 2: "+
				"ExecContext calls made through a transaction Begin() returned must be instrumented "+
				"the same as non-transactional calls, or a writer that moves to a transaction "+
				"silently loses Postgres query duration observability",
			observations,
		)
	}
}

// TestInstrumentedDBBeginReturnsErrorWhenInnerCannotBegin preserves the
// pre-existing behavior for an Inner that does not implement Beginner.
func TestInstrumentedDBBeginReturnsErrorWhenInnerCannotBegin(t *testing.T) {
	fake := &instrumentedTestExecQueryer{}
	instrumented := &InstrumentedDB{Inner: fake, StoreName: "test"}

	if _, err := instrumented.Begin(context.Background()); err == nil {
		t.Fatal("Begin() error = nil, want error for a non-Beginner Inner")
	}
}

func TestInstrumentedDBBeginReadOnlyRepeatableReadWrapsTransaction(t *testing.T) {
	fake := &instrumentedTestBeginner{}
	metricReader := metric.NewManualReader()
	meterProvider := metric.NewMeterProvider(metric.WithReader(metricReader))
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments failed: %v", err)
	}
	instrumented := &InstrumentedDB{
		Inner: fake, Instruments: instruments, StoreName: "facts",
	}

	ctx := context.Background()
	tx, err := instrumented.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		t.Fatalf("BeginReadOnlyRepeatableRead() error = %v", err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT 1")
	if err != nil {
		t.Fatalf("tx.QueryContext() error = %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("rows.Close() error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("tx.Commit() error = %v", err)
	}
	if fake.readSnapshotBegins != 1 {
		t.Fatalf("inner read-snapshot begins = %d, want 1", fake.readSnapshotBegins)
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var observations uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_postgres_query_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("expected Histogram data type, got %T", m.Data)
			}
			for _, point := range hist.DataPoints {
				observations += point.Count
			}
		}
	}
	if observations != 1 {
		t.Fatalf("transaction query duration observations = %d, want 1", observations)
	}
}

func TestInstrumentedDBBeginReadOnlyRepeatableReadRequiresCapability(t *testing.T) {
	instrumented := &InstrumentedDB{Inner: &instrumentedTestExecQueryer{}, StoreName: "facts"}

	_, err := instrumented.BeginReadOnlyRepeatableRead(context.Background())
	if err == nil {
		t.Fatal("BeginReadOnlyRepeatableRead() error = nil, want capability error")
	}
}

// TestInstrumentedTransactionExecEmitsNoSpan keeps per-statement spans off
// transactional writers (#12508 review). Writers such as clouddns and
// cloudposture label a whole transaction with db.WithQuerySummary and exec once
// per batch; that label must not give each batch a postgres.exec span. The
// partition lease claim and release, which need their own span, send a locked
// write batch instead (#12568).
func TestInstrumentedTransactionExecEmitsNoSpan(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	instrumented := &InstrumentedDB{
		Inner:     &instrumentedTestBeginner{},
		Tracer:    provider.Tracer("test"),
		StoreName: "reducer",
	}
	tx, err := instrumented.Begin(context.Background())
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	labeled := db.WithQuerySummary(context.Background(), "clouddns.replace_generation_records")
	for range 3 {
		if _, err := tx.ExecContext(labeled, "INSERT INTO t VALUES (1)"); err != nil {
			t.Fatalf("ExecContext() error = %v", err)
		}
	}
	if got := len(recorder.Ended()); got != 0 {
		t.Fatalf("summary-labeled batch execs emitted %d spans, want 0", got)
	}
}

func TestInstrumentedDBWrapTxQueryerPreservesTelemetry(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	metricReader := metric.NewManualReader()
	meterProvider := metric.NewMeterProvider(metric.WithReader(metricReader))
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments failed: %v", err)
	}
	inner := &instrumentedTestExecQueryer{}
	instrumented := &InstrumentedDB{
		Inner:       &instrumentedTestBeginner{},
		Tracer:      provider.Tracer("test"),
		Instruments: instruments,
		StoreName:   "search_vector",
	}
	wrapped := instrumented.WrapTxQueryer(inner)
	wrappedDB, ok := wrapped.(*InstrumentedDB)
	if !ok {
		t.Fatalf("WrapTxQueryer returned %T, want *InstrumentedDB", wrapped)
	}
	if wrappedDB.Inner != inner || wrappedDB.StoreName != "search_vector" || wrappedDB.Instruments != instruments || wrappedDB.Tracer != instrumented.Tracer {
		t.Fatalf("WrapTxQueryer did not preserve handle configuration: %+v", wrappedDB)
	}
	rows, err := wrapped.QueryContext(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatalf("wrapped QueryContext() error = %v", err)
	}
	_ = rows.Close()
	if got := len(recorder.Ended()); got != 1 {
		t.Fatalf("wrapped QueryContext emitted %d spans, want 1", got)
	}
}

func TestInstrumentedDBOffersSnapshotCapabilityThroughTheInterface(t *testing.T) {
	t.Parallel()

	var handle any = &InstrumentedDB{}
	if _, ok := handle.(db.ReadOnlyRepeatableReadBeginner); !ok {
		t.Fatal("*InstrumentedDB no longer satisfies db.ReadOnlyRepeatableReadBeginner")
	}
}
