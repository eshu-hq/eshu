// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudowner

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
)

type stubOriginBackfiller struct {
	err   error
	calls int
	onRun func()
}

func (s *stubOriginBackfiller) MaterializeCloudResourceOrigins(context.Context) error {
	s.calls++
	if s.onRun != nil {
		s.onRun()
	}
	return s.err
}

// TestOriginBackfillRunnerLifecycle pins the #12444 origin runner contract:
// nil receiver/backfiller validation, structured start/finish logs with
// injectable clock duration, wrapped errors, and clean cancellation stops.
func TestOriginBackfillRunnerLifecycle(t *testing.T) {
	t.Parallel()

	var nilRunner *OriginBackfillRunner
	if err := nilRunner.Run(context.Background()); err == nil {
		t.Fatal("nil runner Run() error = nil, want required error")
	}
	if err := (&OriginBackfillRunner{}).Run(context.Background()); err == nil {
		t.Fatal("missing backfiller Run() error = nil, want required error")
	}

	// Nil logger and nil clock succeed cleanly without panicking.
	bare := &stubOriginBackfiller{}
	if err := (&OriginBackfillRunner{Backfiller: bare}).Run(context.Background()); err != nil {
		t.Fatalf("bare Run() error = %v, want nil", err)
	}
	if bare.calls != 1 {
		t.Fatalf("bare backfiller calls = %d, want 1", bare.calls)
	}

	// Custom clock + logger records start and finish with exact duration.
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	t0 := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	clk := clock.NewSimulated(t0)
	logged := &stubOriginBackfiller{onRun: func() { clk.Advance(3 * time.Second) }}
	if err := (&OriginBackfillRunner{Backfiller: logged, Logger: logger, Clock: clk}).Run(context.Background()); err != nil {
		t.Fatalf("logged Run() error = %v, want nil", err)
	}
	out := buf.String()
	for _, want := range []string{
		"cloud resource origin materialize runner started",
		"cloud resource origin materialize runner finished",
		"duration_seconds=3",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("runner log missing %q:\n%s", want, out)
		}
	}

	// Non-cancelled failure wraps the underlying error and skips finish log.
	buf.Reset()
	boom := errors.New("materialize failed")
	err := (&OriginBackfillRunner{
		Backfiller: &stubOriginBackfiller{err: boom},
		Logger:     logger,
		Clock:      clk,
	}).Run(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, boom)
	}
	if strings.Contains(buf.String(), "runner finished") {
		t.Fatalf("failed Run() logged finished:\n%s", buf.String())
	}

	// Cancelled context converts failure to nil clean stop.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&OriginBackfillRunner{Backfiller: &stubOriginBackfiller{err: boom}}).Run(ctx); err != nil {
		t.Fatalf("Run(cancelled) error = %v, want nil", err)
	}
}
