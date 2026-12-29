// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// stubPreparedListener is a preparedListener whose terminal error the test
// sends on ch, so startPreparedListener's failure-to-stop wiring runs
// exactly as it does for the real commit and webhook lanes.
type stubPreparedListener struct {
	ch chan error
}

func (s stubPreparedListener) start(context.Context) <-chan error { return s.ch }

// A service.Run error must not skip either intake drain: the deferred
// canonical, queue-observer, database, and telemetry closes in run happen
// only after awaitIntakeListeners returns, so an early return here would
// close those handles under still-serving HTTP handlers.
func TestAwaitIntakeListenersDrainsBothOnRunError(t *testing.T) {
	t.Parallel()

	runErr := errors.New("service run failed")
	commitDone := make(chan error, 1)
	webhookDone := make(chan error, 1)
	var commitDrained, webhookDrained atomic.Bool
	go func() {
		time.Sleep(20 * time.Millisecond)
		commitDrained.Store(true)
		commitDone <- nil
	}()
	go func() {
		time.Sleep(40 * time.Millisecond)
		webhookDrained.Store(true)
		webhookDone <- nil
	}()

	err := awaitIntakeListeners(runErr, commitDone, webhookDone)
	if !errors.Is(err, runErr) {
		t.Fatalf("awaitIntakeListeners() error = %v, want run error", err)
	}
	if !commitDrained.Load() || !webhookDrained.Load() {
		t.Fatalf(
			"drained = (commit %v, webhook %v), want both drained before return",
			commitDrained.Load(), webhookDrained.Load(),
		)
	}
}

// One lane's serve failure cancels the process context (via
// startPreparedListener's stop), and the sibling lane then drains on that
// cancellation. Awaiting must still wait for the sibling even though the
// first lane already failed.
func TestAwaitIntakeListenersDrainsSiblingAfterListenerFailure(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	commitErr := errors.New("commit listener failed")
	commitRaw := make(chan error, 1)
	webhookRaw := make(chan error, 1)
	var webhookDrained atomic.Bool
	go func() {
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond)
		webhookDrained.Store(true)
		webhookRaw <- nil
	}()

	commitDone := startPreparedListener(ctx, stubPreparedListener{ch: commitRaw}, stop)
	webhookDone := startPreparedListener(ctx, stubPreparedListener{ch: webhookRaw}, stop)
	commitRaw <- commitErr

	err := awaitIntakeListeners(nil, commitDone, webhookDone)
	if !errors.Is(err, commitErr) {
		t.Fatalf("awaitIntakeListeners() error = %v, want commit listener error", err)
	}
	if !webhookDrained.Load() {
		t.Fatal("webhook lane had not drained before awaitIntakeListeners returned")
	}
}

// Every failure survives the join, and the clean-shutdown sentinel stays
// filtered out, so run reports the run error plus each real serve failure
// and nothing for a graceful close.
func TestAwaitIntakeListenersJoinsFailuresAndFiltersServerClosed(t *testing.T) {
	t.Parallel()

	runErr := errors.New("service run failed")
	commitErr := errors.New("commit listener failed")
	webhookErr := errors.New("webhook listener failed")
	commitDone := make(chan error, 1)
	webhookDone := make(chan error, 1)
	commitDone <- commitErr
	webhookDone <- webhookErr

	err := awaitIntakeListeners(runErr, commitDone, webhookDone)
	for _, want := range []error{runErr, commitErr, webhookErr} {
		if !errors.Is(err, want) {
			t.Fatalf("awaitIntakeListeners() error = %v, want it to wrap %v", err, want)
		}
	}

	closedDone := make(chan error, 1)
	closedDone <- http.ErrServerClosed
	if err := awaitIntakeListeners(nil, closedDone, nil); err != nil {
		t.Fatalf("awaitIntakeListeners(ErrServerClosed) error = %v, want nil", err)
	}
}

// The collect role replaces the retired collector-git binary, which never
// opened Neo4j: opening the canonical writer for it must be a no-op that
// cannot fail on missing graph configuration. Projector roles still open
// the writer (the lightweight profile stands in for a live Neo4j here).
func TestOpenIngesterCanonicalWriterForRoleCollectSkipsNeo4j(t *testing.T) {
	t.Parallel()

	writer, closer, err := openIngesterCanonicalWriterForRole(
		context.Background(), ingesterRoleCollect, postgres.SQLDB{},
		func(string) string { return "" }, slog.Default(), nil, nil,
	)
	if err != nil {
		t.Fatalf("collect openIngesterCanonicalWriterForRole() error = %v, want nil without Neo4j config", err)
	}
	if writer != nil || closer != nil {
		t.Fatalf("collect writer/closer = (%v, %v), want both nil", writer, closer)
	}

	for _, role := range []ingesterRole{ingesterRoleProject, ingesterRoleAll} {
		writer, closer, err := openIngesterCanonicalWriterForRole(
			context.Background(), role, postgres.SQLDB{},
			envOf(map[string]string{"ESHU_DISABLE_NEO4J": "true"}), slog.Default(), nil, nil,
		)
		if err != nil {
			t.Fatalf("%s openIngesterCanonicalWriterForRole() error = %v, want nil", role, err)
		}
		if writer == nil || closer == nil {
			t.Fatalf("%s writer/closer = (%v, %v), want both wired", role, writer, closer)
		}
		if err := closer.Close(); err != nil {
			t.Fatalf("%s closer.Close() error = %v, want nil", role, err)
		}
	}
}

func testBackgroundLoopTelemetry(t *testing.T) *ingesterTelemetry {
	t.Helper()

	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	return &ingesterTelemetry{logger: slog.Default(), instruments: instruments}
}

func waitReturnsPromptly(t *testing.T, name string, wait func()) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return promptly; a loop that should not have started is running", name)
	}
}

// A collect-only process starts no projector catch-up loops: both joins
// return immediately even though the context is still live. If either
// loop had started, its join would block until cancellation.
func TestStartIngesterBackgroundLoopsCollectStartsNoProjectorCatchUps(t *testing.T) {
	t.Parallel()

	tel := testBackgroundLoopTelemetry(t)
	instrumentedDB := &postgres.InstrumentedDB{Inner: queryErrorDB{}, Instruments: tel.instruments}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	loops := startIngesterBackgroundLoops(ctx, ingesterRoleCollect, nil, instrumentedDB, tel)
	waitReturnsPromptly(t, "waitGoStaleEvidence (collect)", loops.waitGoStaleEvidence)
	waitReturnsPromptly(t, "waitCrossplaneRedrive (collect)", loops.waitCrossplaneRedrive)
	loops.waitPostgresGauges()
}

// The projector role owns the stale-evidence catch-up: its join blocks
// while the context is live and returns once shutdown cancels it.
func TestStartIngesterBackgroundLoopsProjectStartsStaleEvidenceCatchUp(t *testing.T) {
	t.Parallel()

	tel := testBackgroundLoopTelemetry(t)
	instrumentedDB := &postgres.InstrumentedDB{Inner: queryErrorDB{}, Instruments: tel.instruments}
	ctx, cancel := context.WithCancel(context.Background())

	loops := startIngesterBackgroundLoops(ctx, ingesterRoleProject, nil, instrumentedDB, tel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		loops.waitGoStaleEvidence()
	}()
	select {
	case <-done:
		t.Fatal("waitGoStaleEvidence (project) returned before cancel; the catch-up loop never started")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waitGoStaleEvidence (project) did not return after cancel")
	}
	waitReturnsPromptly(t, "waitCrossplaneRedrive (project, after cancel)", loops.waitCrossplaneRedrive)
	loops.waitPostgresGauges()
}
