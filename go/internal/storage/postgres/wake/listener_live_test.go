// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11941 Stage 1 live PostgreSQL 18 push-wake proof: unpooled LISTEN/NOTIFY wake on commit, silence on rollback, burst coalescing, forced pg_terminate_backend reconnect and immediate reconnect wake, OTel counters, and clean context teardown
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func liveWorkWakeDSN() string {
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func TestWorkWakeListenerLiveCommitRollbackReconnectAndTeardown(t *testing.T) {
	dsn := liveWorkWakeDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run live PG18 push-wake proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("work-wake-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	channel := ReducerLaneChannel("work_wake_live_proof")
	listener, err := NewWorkWakeListener(ListenerConfig{
		DSN:                     dsn,
		Stage:                   StageReducer,
		Channels:                []string{channel},
		ReconnectInitialBackoff: 50 * time.Millisecond,
		ReconnectMaxBackoff:     200 * time.Millisecond,
		Instruments:             instruments,
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener: %v", err)
	}

	listenerCtx, stopListener := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() {
		runDone <- listener.Run(listenerCtx)
	}()
	waited := false
	defer func() {
		stopListener()
		if !waited {
			<-runDone
		}
	}()

	initialPID := waitForBackendPID(t, ctx, listener, 0)

	// 0. Zero baseline: the initial LISTEN already exported 0 for both
	// counters, so a healthy connected pod reports while absent still means
	// disabled or never-connected (#11941 Defect B).
	var rm0 metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm0); err != nil {
		t.Fatalf("Collect metrics after initial connect: %v", err)
	}
	for _, name := range []string{
		"eshu_dp_work_wake_reconnects_total",
		"eshu_dp_work_wake_notifications_total",
	} {
		value, present := sumInt64CounterPresentForStage(rm0, name, StageReducer)
		if !present {
			t.Fatalf("%s absent right after initial connect, want exported 0 baseline for stage=%q", name, StageReducer)
		}
		if value != 0 {
			t.Fatalf("%s = %d right after initial connect, want 0 baseline", name, value)
		}
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	// 1. Silent on rollback: pg_notify inside a rolled-back transaction MUST NOT wake.
	txRB, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx rollback: %v", err)
	}
	if err := Notify(WithTxCoalescer(ctx), txRB, channel, channel); err != nil {
		t.Fatalf("Notify in rollback tx: %v", err)
	}
	if err := txRB.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	select {
	case <-listener.Wake():
		t.Fatal("received wake notification from rolled-back transaction")
	case <-time.After(150 * time.Millisecond):
	}

	// 2. Wakes idle worker on commit (burst coalesced in one tx).
	txCommit, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx commit: %v", err)
	}
	txCtx := WithTxCoalescer(ctx)
	for i := 0; i < 5; i++ {
		if err := Notify(txCtx, txCommit, channel); err != nil {
			t.Fatalf("Notify in commit tx: %v", err)
		}
	}
	if err := txCommit.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	select {
	case <-listener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for push-wake on committed transaction")
	}

	// 3. Reconnects after forced pg_terminate_backend and wakes immediately on reconnect.
	var terminated bool
	if err := db.QueryRowContext(ctx, "SELECT pg_terminate_backend($1)", int32(initialPID)).Scan(&terminated); err != nil {
		t.Fatalf("pg_terminate_backend(%d): %v", initialPID, err)
	}
	if !terminated {
		t.Fatalf("pg_terminate_backend(%d) returned false", initialPID)
	}

	reconnectedPID := waitForBackendPID(t, ctx, listener, initialPID)
	if reconnectedPID == initialPID {
		t.Fatalf("expected new backend PID after terminate, still %d", reconnectedPID)
	}
	select {
	case <-listener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for immediate wake after reconnect")
	}

	// Post-reconnect notification still delivers.
	if err := Notify(ctx, db, channel); err != nil {
		t.Fatalf("post-reconnect Notify: %v", err)
	}
	select {
	case <-listener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notification after reconnect")
	}

	// Verify OTel counters recorded notifications >= 2 and reconnects >= 1.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	notifCount := sumInt64Counter(rm, "eshu_dp_work_wake_notifications_total")
	reconnCount := sumInt64Counter(rm, "eshu_dp_work_wake_reconnects_total")
	if notifCount < 2 {
		t.Fatalf("eshu_dp_work_wake_notifications_total = %d, want >= 2", notifCount)
	}
	if reconnCount < 1 {
		t.Fatalf("eshu_dp_work_wake_reconnects_total = %d, want >= 1", reconnCount)
	}

	// 4. Clean ctx.Done() shutdown returns nil error and clears backend PID.
	stopListener()
	waited = true
	if err := <-runDone; err != nil {
		t.Fatalf("listener.Run returned error on ctx cancel: %v", err)
	}
	if pid := listener.BackendPID(); pid != 0 {
		t.Fatalf("BackendPID after stop = %d, want 0", pid)
	}
}

func TestWorkWakeListenerLiveMultiChannelReducerDomainsCommitAndRollback(t *testing.T) {
	dsn := liveWorkWakeDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run live PG18 multi-channel push-wake proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	laneChannel := ReducerLaneChannel("work_wake_live_proof")
	laneListener, err := NewWorkWakeListener(ListenerConfig{
		DSN:      dsn,
		Stage:    StageReducer,
		Channels: []string{laneChannel},
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener(lane): %v", err)
	}
	allListener, err := NewWorkWakeListener(ListenerConfig{
		DSN:      dsn,
		Stage:    StageReducer,
		Channels: []string{ChannelReducerAll},
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener(all): %v", err)
	}

	lCtx, stopListeners := context.WithCancel(ctx)
	laneDone := make(chan error, 1)
	allDone := make(chan error, 1)
	go func() { laneDone <- laneListener.Run(lCtx) }()
	go func() { allDone <- allListener.Run(lCtx) }()
	defer func() {
		stopListeners()
		<-laneDone
		<-allDone
	}()

	waitForBackendPID(t, ctx, laneListener, 0)
	waitForBackendPID(t, ctx, allListener, 0)

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Rollback must stay silent on BOTH lane and all listeners.
	txRB, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx rollback: %v", err)
	}
	if err := NotifyReducerDomains(WithTxCoalescer(ctx), txRB, "work_wake_live_proof"); err != nil {
		_ = txRB.Rollback()
		t.Fatalf("NotifyReducerDomains in rollback tx: %v", err)
	}
	if err := txRB.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	select {
	case <-laneListener.Wake():
		t.Fatal("lane listener received wake from rolled-back NotifyReducerDomains")
	case <-allListener.Wake():
		t.Fatal("all listener received wake from rolled-back NotifyReducerDomains")
	case <-time.After(150 * time.Millisecond):
	}

	// Commit must wake BOTH the domain lane listener and ChannelReducerAll.
	txCommit, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx commit: %v", err)
	}
	if err := NotifyReducerDomains(WithTxCoalescer(ctx), txCommit, "work_wake_live_proof"); err != nil {
		_ = txCommit.Rollback()
		t.Fatalf("NotifyReducerDomains in commit tx: %v", err)
	}
	if err := txCommit.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	select {
	case <-laneListener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for lane listener wake from NotifyReducerDomains commit")
	}
	select {
	case <-allListener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ChannelReducerAll wake from NotifyReducerDomains commit")
	}
}

func waitForBackendPID(t *testing.T, ctx context.Context, l *WorkWakeListener, exclude uint32) uint32 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pid := l.BackendPID(); pid != 0 && pid != exclude {
			return pid
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context canceled waiting for listener backend PID (exclude=%d)", exclude)
		case <-time.After(15 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for listener backend PID (exclude=%d, current=%d)", exclude, l.BackendPID())
	return 0
}

// sumInt64CounterPresentForStage totals one int64 counter for datapoints
// carrying stage and reports whether a matching series was exported at all.
func sumInt64CounterPresentForStage(rm metricdata.ResourceMetrics, name, stage string) (int64, bool) {
	var total int64
	present := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				v, ok := dp.Attributes.Value("stage")
				if !ok || v.AsString() != stage {
					continue
				}
				present = true
				total += dp.Value
			}
		}
	}
	return total, present
}

func sumInt64Counter(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}
