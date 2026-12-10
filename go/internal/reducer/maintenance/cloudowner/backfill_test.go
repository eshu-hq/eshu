// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudowner

import (
	"context"
	"errors"
	"testing"
)

type stubStampBackfiller struct {
	err   error
	calls int
}

func (s *stubStampBackfiller) BackfillCloudResourceStamps(context.Context) error {
	s.calls++
	return s.err
}

// TestStampBackfillRunnerCompletesAndTreatsCancelAsClean pins the runner
// lifetime contract: a completed backfill returns nil, a failure surfaces,
// and a failure caused by context cancellation is a clean stop.
func TestStampBackfillRunnerCompletesAndTreatsCancelAsClean(t *testing.T) {
	t.Parallel()

	ok := &stubStampBackfiller{}
	if err := (&StampBackfillRunner{Backfiller: ok}).Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if ok.calls != 1 {
		t.Fatalf("backfiller calls = %d, want 1", ok.calls)
	}

	boom := errors.New("boom")
	if err := (&StampBackfillRunner{Backfiller: &stubStampBackfiller{err: boom}}).Run(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want wrapped boom", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&StampBackfillRunner{Backfiller: &stubStampBackfiller{err: boom}}).Run(ctx); err != nil {
		t.Fatalf("Run(cancelled) error = %v, want nil clean stop", err)
	}

	if err := (&StampBackfillRunner{}).Run(context.Background()); err == nil {
		t.Fatal("Run() with no backfiller error = nil, want required error")
	}
}
