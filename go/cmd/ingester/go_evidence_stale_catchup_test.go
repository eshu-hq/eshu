// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeIngesterGoStaleEvidenceSweeper struct {
	buckets []int64
	result  gomodules.StaleEvidenceLifecycleResult
	err     error
}

func (f *fakeIngesterGoStaleEvidenceSweeper) SweepRotationPage(
	_ context.Context,
	rotationBucket int64,
	_ time.Time,
) (gomodules.StaleEvidenceLifecycleResult, error) {
	f.buckets = append(f.buckets, rotationBucket)
	return f.result, f.err
}

func TestRunIngesterGoStaleEvidenceCatchUpTick(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fake := &fakeIngesterGoStaleEvidenceSweeper{
		result: gomodules.StaleEvidenceLifecycleResult{Evaluated: 3, Fenced: 2, HoldersReopened: 4},
	}
	runIngesterGoStaleEvidenceCatchUpTick(t.Context(), fake, 4, now, logger)
	if len(fake.buckets) != 1 || fake.buckets[0] != 4 {
		t.Fatalf("buckets = %v, want [4]", fake.buckets)
	}
	if !strings.Contains(logBuf.String(), "go_evidence.stale_catchup_fenced") {
		t.Fatalf("expected fenced info log, got %q", logBuf.String())
	}

	logBuf.Reset()
	runIngesterGoStaleEvidenceCatchUpTick(t.Context(), &fakeIngesterGoStaleEvidenceSweeper{}, 10, now, logger)
	if logBuf.Len() != 0 {
		t.Fatalf("expected no log on zero fenced, got %q", logBuf.String())
	}

	fakeErr := &fakeIngesterGoStaleEvidenceSweeper{err: errors.New("db timeout")}
	runIngesterGoStaleEvidenceCatchUpTick(t.Context(), fakeErr, 5, now, logger)
	if !strings.Contains(logBuf.String(), "go_evidence.stale_catchup_failed") {
		t.Fatalf("expected error log, got %q", logBuf.String())
	}
	runIngesterGoStaleEvidenceCatchUpTick(t.Context(), fakeErr, 6, now, nil)
	if len(fakeErr.buckets) != 2 {
		t.Fatalf("error sweep calls = %d, want 2", len(fakeErr.buckets))
	}
}

func TestStartIngesterGoStaleEvidenceCatchUpCancelsPromptly(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	wait := startIngesterGoStaleEvidenceCatchUp(ctx, &fakeIngesterGoStaleEvidenceSweeper{}, slog.Default())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("startIngesterGoStaleEvidenceCatchUp did not exit promptly on canceled context")
	}
}

func TestNewIngesterGoStaleEvidenceFencerObserver(t *testing.T) {
	t.Parallel()

	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	fencer := newIngesterGoStaleEvidenceFencer(gomodules.Store{}, instruments)
	if fencer.Observer == nil {
		t.Fatal("expected non-nil Observer")
	}
	fencer.Observer(t.Context(), 1)
	fencer.Observer(t.Context(), 0)
}

func TestIngesterGoStaleEvidenceCatchUpBucketProgression(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	b0 := gomodules.StaleEvidenceCatchUpBucket(t0, ingesterGoStaleEvidenceCatchUpInterval, ingesterGoStaleEvidencePhaseOffset)
	b1 := gomodules.StaleEvidenceCatchUpBucket(t0.Add(ingesterGoStaleEvidenceCatchUpInterval), ingesterGoStaleEvidenceCatchUpInterval, ingesterGoStaleEvidencePhaseOffset)
	if b1 != b0+1 {
		t.Fatalf("ingester catch-up buckets = (%d, %d), want consecutive progression", b0, b1)
	}
}
