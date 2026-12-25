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

type fakeGoStaleEvidenceSweeper struct {
	buckets []int64
	result  gomodules.StaleEvidenceLifecycleResult
	err     error
}

func (f *fakeGoStaleEvidenceSweeper) SweepRotationPage(
	_ context.Context,
	rotationBucket int64,
	_ time.Time,
) (gomodules.StaleEvidenceLifecycleResult, error) {
	f.buckets = append(f.buckets, rotationBucket)
	return f.result, f.err
}

func TestRunGoStaleEvidenceCatchUpTick(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fake := &fakeGoStaleEvidenceSweeper{
		result: gomodules.StaleEvidenceLifecycleResult{Evaluated: 2, Fenced: 1, HoldersReopened: 1},
	}
	runGoStaleEvidenceCatchUpTick(t.Context(), fake, 7, now, logger)
	if len(fake.buckets) != 1 || fake.buckets[0] != 7 {
		t.Fatalf("buckets = %v, want [7]", fake.buckets)
	}
	if !strings.Contains(logBuf.String(), "go_evidence.stale_catchup_fenced") {
		t.Fatalf("expected fenced info log, got %q", logBuf.String())
	}

	logBuf.Reset()
	runGoStaleEvidenceCatchUpTick(t.Context(), &fakeGoStaleEvidenceSweeper{}, 10, now, logger)
	if logBuf.Len() != 0 {
		t.Fatalf("expected no log on zero fenced, got %q", logBuf.String())
	}

	fakeErr := &fakeGoStaleEvidenceSweeper{err: errors.New("db timeout")}
	runGoStaleEvidenceCatchUpTick(t.Context(), fakeErr, 8, now, logger)
	if !strings.Contains(logBuf.String(), "go_evidence.stale_catchup_failed") {
		t.Fatalf("expected error log, got %q", logBuf.String())
	}
	runGoStaleEvidenceCatchUpTick(t.Context(), fakeErr, 9, now, nil)
	if len(fakeErr.buckets) != 2 {
		t.Fatalf("error sweep calls = %d, want 2", len(fakeErr.buckets))
	}
}

func TestRunGoStaleEvidenceCatchUpLoopCancelsPromptly(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runGoStaleEvidenceCatchUpLoop(ctx, &fakeGoStaleEvidenceSweeper{}, slog.Default())
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runGoStaleEvidenceCatchUpLoop did not exit promptly on canceled context")
	}
}

func TestNewProjectorGoStaleEvidenceFencerObserver(t *testing.T) {
	t.Parallel()

	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	fencer := newProjectorGoStaleEvidenceFencer(gomodules.Store{}, instruments)
	if fencer.Observer == nil {
		t.Fatal("expected non-nil Observer")
	}
	fencer.Observer(t.Context(), 1)
	fencer.Observer(t.Context(), 0)
}

func TestProjectorGoStaleEvidenceCatchUpBucketProgression(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	b0 := gomodules.StaleEvidenceCatchUpBucket(t0, goStaleEvidenceCatchUpInterval, projectorGoStaleEvidencePhaseOffset)
	b1 := gomodules.StaleEvidenceCatchUpBucket(t0.Add(goStaleEvidenceCatchUpInterval), goStaleEvidenceCatchUpInterval, projectorGoStaleEvidencePhaseOffset)
	if b1 != b0+1 || projectorGoStaleEvidencePhaseOffset == 0 {
		t.Fatalf("projector catch-up buckets = (%d, %d) offset=%d, want non-zero phase offset and consecutive progression", b0, b1, projectorGoStaleEvidencePhaseOffset)
	}
}
