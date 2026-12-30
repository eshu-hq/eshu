// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestClaimConflictClass pins the single claim-conflict mapping both queue
// packages classify through (Wave 1A-L3, #13538): only a deadlock
// (40P01) or serialization failure (40001) anywhere in the error chain is
// a retryable claim conflict.
func TestClaimConflictClass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil", err: nil, want: ""},
		{name: "non postgres", err: errors.New("boom"), want: ""},
		{name: "deadlock", err: &pgconn.PgError{Code: "40P01"}, want: "deadlock"},
		{name: "serialization", err: &pgconn.PgError{Code: "40001"}, want: "serialization_failure"},
		{name: "wrapped deadlock", err: fmt.Errorf("claim: %w", &pgconn.PgError{Code: "40P01"}), want: "deadlock"},
		{name: "unique violation", err: &pgconn.PgError{Code: "23505"}, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pgshared.ClaimConflictClass(tc.err); got != tc.want {
				t.Fatalf("ClaimConflictClass(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

// TestDeferredWakeRequeuesFlushOnlyAfterCommit pins the deferred requeue
// accounting contract: wakes recorded inside a caller-owned transaction
// move the counter only when the owner flushes after commit, a flush
// emits the accumulated sum exactly once, and a wake with no deferral in
// scope emits at once.
func TestDeferredWakeRequeuesFlushOnlyAfterCommit(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("pgshared-wake-requeue-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	requeued := func() int64 {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		var total int64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != "eshu_dp_reducer_requeue_total" {
					continue
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("requeue metric data = %T, want Sum[int64]", m.Data)
				}
				for _, dp := range sum.DataPoints {
					total += dp.Value
				}
			}
		}
		return total
	}

	ctx, deferred := pgshared.DeferWakeRequeues(context.Background())
	pgshared.RecordWaitingWakeRequeue(ctx, instruments, 3)
	pgshared.RecordWaitingWakeRequeue(ctx, instruments, 2)
	pgshared.RecordWaitingWakeRequeue(ctx, instruments, 0)
	if got := requeued(); got != 0 {
		t.Fatalf("requeued before flush = %d, want 0 (uncommitted wakes must not count)", got)
	}

	deferred.Flush(context.Background(), instruments)
	if got := requeued(); got != 5 {
		t.Fatalf("requeued after flush = %d, want 5", got)
	}
	deferred.Flush(context.Background(), instruments)
	if got := requeued(); got != 5 {
		t.Fatalf("requeued after second flush = %d, want 5 (flush emits once)", got)
	}

	pgshared.RecordWaitingWakeRequeue(context.Background(), instruments, 4)
	if got := requeued(); got != 9 {
		t.Fatalf("requeued after autocommit wake = %d, want 9", got)
	}

	typedNilCtx := pgshared.WithDeferredWakeRequeues(context.Background(), nil)
	pgshared.RecordWaitingWakeRequeue(typedNilCtx, instruments, 2)
	if got := requeued(); got != 11 {
		t.Fatalf("requeued with typed-nil deferral = %d, want 11", got)
	}

	var nilDeferred *pgshared.DeferredWakeRequeues
	nilDeferred.Flush(context.Background(), instruments) // must not panic
}

// TestOwnGateCountingClassesAndSQLList pins the own-gate wake class set
// (both producer-terminal families) and the SQL literal rendering the
// wake statement embeds.
func TestOwnGateCountingClassesAndSQLList(t *testing.T) {
	t.Parallel()

	classes := pgshared.OwnGateCountingClasses()
	for _, want := range crossrepo.ProducerDeadLetteredFailureClasses() {
		if !slices.Contains(classes, want) {
			t.Fatalf("OwnGateCountingClasses() missing dead-lettered class %q", want)
		}
	}
	for _, want := range crossrepo.ProducerMissingFailureClasses() {
		if !slices.Contains(classes, want) {
			t.Fatalf("OwnGateCountingClasses() missing producer-missing class %q", want)
		}
	}
	if len(classes) == 0 {
		t.Fatal("OwnGateCountingClasses() is empty")
	}

	if got, want := pgshared.SQLStringList([]string{"a'b", "c"}), "'a''b', 'c'"; got != want {
		t.Fatalf("SQLStringList = %q, want %q", got, want)
	}
	if got := pgshared.SQLStringList(nil); got != "" {
		t.Fatalf("SQLStringList(nil) = %q, want empty", got)
	}
	if got, want := pgshared.WakeOutcome(2), telemetry.OwnGateWakeOutcomeReopened; got != want {
		t.Fatalf("WakeOutcome(2) = %q, want %q", got, want)
	}
	if got, want := pgshared.WakeOutcome(0), telemetry.OwnGateWakeOutcomeNoop; got != want {
		t.Fatalf("WakeOutcome(0) = %q, want %q", got, want)
	}
}

// TestProjectorWorkItemID pins the work item id shape activation's SQL
// catch-up query builds by hand.
func TestProjectorWorkItemID(t *testing.T) {
	t.Parallel()

	if got, want := pgshared.ProjectorWorkItemID("scope-1", "gen-2"), "projector_scope-1_gen-2"; got != want {
		t.Fatalf("ProjectorWorkItemID = %q, want %q", got, want)
	}
}

// TestRecordOwnGateWake pins nil-safety and metric recording on
// RecordOwnGateWake.
func TestRecordOwnGateWake(t *testing.T) {
	t.Parallel()

	pgshared.RecordOwnGateWake(context.Background(), nil, "site", telemetry.OwnGateWakeOutcomeNoop)
	pgshared.RecordOwnGateWake(context.Background(), &telemetry.Instruments{}, "site", telemetry.OwnGateWakeOutcomeNoop)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("pgshared-own-gate-wake-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	pgshared.RecordOwnGateWake(context.Background(), instruments, "activation", telemetry.OwnGateWakeOutcomeReopened)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_own_gate_wake_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("own gate metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	if total != 1 {
		t.Fatalf("eshu_dp_reducer_own_gate_wake_total = %d, want 1", total)
	}
}

// TestSupersedeInactiveReducerGenerationsCTEsAfter pins the optional keyset
// cursor predicate on SupersedeInactiveReducerGenerationsCTEsAfter.
func TestSupersedeInactiveReducerGenerationsCTEsAfter(t *testing.T) {
	t.Parallel()

	withoutAfter := pgshared.SupersedeInactiveReducerGenerationsCTEsAfter(" LIMIT $2", "")
	if strings.Contains(withoutAfter, `COLLATE "C"`) {
		t.Fatalf("empty afterParam emitted keyset predicate:\n%s", withoutAfter)
	}
	withAfter := pgshared.SupersedeInactiveReducerGenerationsCTEsAfter(" LIMIT $2", "$5")
	if !strings.Contains(withAfter, `$5::text = '' OR stale.work_item_id COLLATE "C" > $5::text`) {
		t.Fatalf("non-empty afterParam missing keyset predicate:\n%s", withAfter)
	}
}

type stubSQLDriver struct {
	beginErr  error
	lastTxOpt driver.TxOptions
}

type stubSQLConnector struct{ drv *stubSQLDriver }

func (c stubSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubSQLConn{drv: c.drv}, nil
}
func (c stubSQLConnector) Driver() driver.Driver { return c.drv }

func (d *stubSQLDriver) Open(string) (driver.Conn, error) { return &stubSQLConn{drv: d}, nil }

type stubSQLConn struct{ drv *stubSQLDriver }

func (c *stubSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubSQLConn) Close() error                        { return nil }
func (c *stubSQLConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *stubSQLConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.drv.lastTxOpt = opts
	if c.drv.beginErr != nil {
		return nil, c.drv.beginErr
	}
	return stubSQLTx{}, nil
}

type stubSQLTx struct{}

func (stubSQLTx) Commit() error   { return nil }
func (stubSQLTx) Rollback() error { return nil }

// TestSQLDBAdapter pins nil-handle refusal, error propagation, and read-only
// repeatable-read transaction options on pgshared.SQLDB.
func TestSQLDBAdapter(t *testing.T) {
	t.Parallel()

	if _, err := (pgshared.SQLDB{}).Conn(context.Background()); err == nil {
		t.Fatal("Conn on nil DB = nil, want error")
	}

	drv := &stubSQLDriver{}
	sqlDB := sql.OpenDB(stubSQLConnector{drv: drv})
	t.Cleanup(func() { _ = sqlDB.Close() })
	adapter := pgshared.SQLDB{DB: sqlDB}

	conn, err := adapter.Conn(context.Background())
	if err != nil {
		t.Fatalf("Conn() error = %v", err)
	}
	_ = conn.Close()

	tx, err := adapter.Begin(context.Background())
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}

	roTx, err := adapter.BeginReadOnlyRepeatableRead(context.Background())
	if err != nil {
		t.Fatalf("BeginReadOnlyRepeatableRead() error = %v", err)
	}
	if !drv.lastTxOpt.ReadOnly || driver.IsolationLevel(sql.LevelRepeatableRead) != drv.lastTxOpt.Isolation {
		t.Fatalf("BeginReadOnlyRepeatableRead opts = %+v, want ReadOnly=true Isolation=RepeatableRead", drv.lastTxOpt)
	}
	if err := roTx.Rollback(); err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}

	sentinel := errors.New("begin failed")
	drv.beginErr = sentinel
	if _, err := adapter.Begin(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("Begin() error = %v, want %v", err, sentinel)
	}
	if _, err := adapter.BeginReadOnlyRepeatableRead(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("BeginReadOnlyRepeatableRead() error = %v, want %v", err, sentinel)
	}
}
