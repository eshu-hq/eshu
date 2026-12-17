// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeChangedRefresher struct {
	mu     sync.Mutex
	calls  int
	since  time.Time
	stamp  any
	err    error
	ctxErr error
}

func (f *fakeChangedRefresher) RefreshChangedCollectorEvidence(ctx context.Context, materializedAt any, since time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.since = since
	f.stamp = materializedAt
	f.ctxErr = ctx.Err()
	return f.err
}

type fakeFullFreshness struct {
	last time.Time
	ok   bool
	err  error
}

func (f fakeFullFreshness) LastFullCollectorEvidenceMaterializedAt(context.Context) (time.Time, bool, error) {
	return f.last, f.ok, f.err
}

var modeNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func modeMaintainer(rb Rebuilder, rf ChangedRefresher, full FullFreshnessLookup, last time.Time) Maintainer {
	return Maintainer{
		Rebuilder:     rb,
		Refresher:     rf,
		FullFreshness: full,
		LeaseManager:  &fakeCollectorEvidenceLeaseManager{claim: true},
		Freshness:     &fakeCollectorEvidenceFreshness{last: last, ok: true},
		Now:           func() time.Time { return modeNow },
		Interval:      60 * time.Second,
	}
}

// TestResweepModeIncrementalWhenFullWatermarkFresh: with a full resweep newer
// than FullResweepInterval, the maintainer refreshes only changed scopes since
// the last materialization minus the overlap lookback, and never runs the
// full fact scan.
func TestResweepModeIncrementalWhenFullWatermarkFresh(t *testing.T) {
	t.Parallel()

	last := modeNow.Add(-90 * time.Second)
	rb := &fakeCollectorEvidenceRebuilder{}
	rf := &fakeChangedRefresher{}
	m := modeMaintainer(rb, rf, fakeFullFreshness{last: modeNow.Add(-10 * time.Minute), ok: true}, last)

	rebuilt, err := m.RunOnce(context.Background())
	if err != nil || !rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil)", rebuilt, err)
	}
	if rb.count() != 0 {
		t.Fatalf("full rebuild calls = %d, want 0 on an incremental cycle", rb.count())
	}
	if rf.calls != 1 {
		t.Fatalf("incremental refresh calls = %d, want 1", rf.calls)
	}
	if want := last.Add(-defaultCollectorEvidenceIncrementalLookback); !rf.since.Equal(want) {
		t.Fatalf("refresh since = %s, want last materialized_at minus lookback = %s", rf.since, want)
	}
	if rf.stamp != modeNow {
		t.Fatalf("refresh materialized_at = %v, want %v", rf.stamp, modeNow)
	}
}

// TestResweepModeFullWhenFullWatermarkStale: the periodic full resweep is the
// backstop for every change class the incremental dirty-scope signals cannot
// see, so it runs once FullResweepInterval has elapsed.
func TestResweepModeFullWhenFullWatermarkStale(t *testing.T) {
	t.Parallel()

	rb := &fakeCollectorEvidenceRebuilder{}
	rf := &fakeChangedRefresher{}
	full := fakeFullFreshness{last: modeNow.Add(-defaultCollectorEvidenceFullResweepInterval), ok: true}
	m := modeMaintainer(rb, rf, full, modeNow.Add(-90*time.Second))

	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rb.count() != 1 || rf.calls != 0 {
		t.Fatalf("full=%d incremental=%d, want 1/0 once the full watermark is FullResweepInterval old", rb.count(), rf.calls)
	}
}

// TestResweepModeFullWhenNeverFullyMaterialized: an upgraded install has a
// materialized_at watermark but no full watermark yet, so it runs one full
// resweep to populate it before any incremental cycle.
func TestResweepModeFullWhenNeverFullyMaterialized(t *testing.T) {
	t.Parallel()

	rb := &fakeCollectorEvidenceRebuilder{}
	rf := &fakeChangedRefresher{}
	m := modeMaintainer(rb, rf, fakeFullFreshness{ok: false}, modeNow.Add(-90*time.Second))

	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rb.count() != 1 || rf.calls != 0 {
		t.Fatalf("full=%d incremental=%d, want 1/0 with no full watermark", rb.count(), rf.calls)
	}
}

// TestResweepModeFullWithoutMaterializedWatermark: with no materialized_at
// watermark there is no safe since bound, so the cycle is a full resweep even
// when a full watermark row exists.
func TestResweepModeFullWithoutMaterializedWatermark(t *testing.T) {
	t.Parallel()

	rb := &fakeCollectorEvidenceRebuilder{}
	rf := &fakeChangedRefresher{}
	m := modeMaintainer(rb, rf, fakeFullFreshness{last: modeNow.Add(-time.Minute), ok: true}, time.Time{})
	m.Freshness = &fakeCollectorEvidenceFreshness{ok: false}

	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rb.count() != 1 || rf.calls != 0 {
		t.Fatalf("full=%d incremental=%d, want 1/0 without a materialized_at watermark", rb.count(), rf.calls)
	}
}

// TestResweepModeFullWhenIncrementalNotWired keeps the pre-#12925 contract: a
// maintainer without a refresher or full watermark lookup always resweeps in
// full.
func TestResweepModeFullWhenIncrementalNotWired(t *testing.T) {
	t.Parallel()

	for name, m := range map[string]Maintainer{
		"no refresher":      modeMaintainer(&fakeCollectorEvidenceRebuilder{}, nil, fakeFullFreshness{last: modeNow, ok: true}, modeNow.Add(-90*time.Second)),
		"no full freshness": modeMaintainer(&fakeCollectorEvidenceRebuilder{}, &fakeChangedRefresher{}, nil, modeNow.Add(-90*time.Second)),
	} {
		rb := m.Rebuilder.(*fakeCollectorEvidenceRebuilder)
		if _, err := m.RunOnce(context.Background()); err != nil {
			t.Fatalf("%s: RunOnce error = %v", name, err)
		}
		if rb.count() != 1 {
			t.Fatalf("%s: full rebuild calls = %d, want 1", name, rb.count())
		}
	}
}

func TestResweepModeFullWatermarkReadErrorRunsNothing(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	rb := &fakeCollectorEvidenceRebuilder{}
	rf := &fakeChangedRefresher{}
	lease := &fakeCollectorEvidenceLeaseManager{claim: true}
	m := modeMaintainer(rb, rf, fakeFullFreshness{err: boom}, modeNow.Add(-90*time.Second))
	m.LeaseManager = lease

	rebuilt, err := m.RunOnce(context.Background())
	if !errors.Is(err, boom) || rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (false, wrapped boom)", rebuilt, err)
	}
	if rb.count() != 0 || rf.calls != 0 {
		t.Fatalf("full=%d incremental=%d, want 0/0 after a watermark read error", rb.count(), rf.calls)
	}
	if lease.releases != 1 {
		t.Fatalf("lease releases = %d, want 1", lease.releases)
	}
}

func TestResweepModeFullErrorIsWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("full rebuild failed")
	rb := &fakeCollectorEvidenceRebuilder{err: boom}
	m := modeMaintainer(rb, nil, nil, modeNow.Add(-90*time.Second))

	rebuilt, err := m.RunOnce(context.Background())
	if !errors.Is(err, boom) || rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (false, wrapped boom)", rebuilt, err)
	}
}

func TestLogCommittedDistinguishesFullAndIncremental(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	m := Maintainer{
		Logger: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	since := modeNow.Add(-3 * time.Minute)

	m.logCommitted(resweepModeFull, time.Time{}, 250*time.Millisecond)
	fullLine := buf.String()
	if !strings.Contains(fullLine, "level=INFO") || !strings.Contains(fullLine, "mode=full") || strings.Contains(fullLine, "since=") {
		t.Fatalf("full committed log = %q, want INFO mode=full without since", fullLine)
	}

	buf.Reset()
	m.logCommitted(resweepModeIncremental, since, 12*time.Millisecond)
	incLine := buf.String()
	if !strings.Contains(incLine, "level=DEBUG") || !strings.Contains(incLine, "mode=incremental") || !strings.Contains(incLine, "since=") {
		t.Fatalf("incremental committed log = %q, want DEBUG mode=incremental with since", incLine)
	}
}

func TestResweepModeIncrementalErrorIsWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	rf := &fakeChangedRefresher{err: boom}
	m := modeMaintainer(&fakeCollectorEvidenceRebuilder{}, rf, fakeFullFreshness{last: modeNow.Add(-time.Minute), ok: true}, modeNow.Add(-90*time.Second))

	rebuilt, err := m.RunOnce(context.Background())
	if !errors.Is(err, boom) || rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (false, wrapped boom)", rebuilt, err)
	}
}

// TestResweepModeBackstopBoundsStaleWindow pins the freshness argument for the
// incremental path: a change the dirty-scope signals miss is reconciled by the
// next full resweep, so the worst-case summary lag is FullResweepInterval,
// which must stay far below the 24h collector promotion stale window.
func TestResweepModeBackstopBoundsStaleWindow(t *testing.T) {
	t.Parallel()

	const collectorPromotionStaleWindow = 24 * time.Hour // collector.DefaultPromotionStaleAfter
	backstop := Maintainer{}.fullResweepInterval()
	if backstop != 30*time.Minute {
		t.Fatalf("default full resweep interval = %s, want 30m", backstop)
	}
	if backstop*10 >= collectorPromotionStaleWindow {
		t.Fatalf("full resweep interval %s too close to stale window %s", backstop, collectorPromotionStaleWindow)
	}
	if got, cadence := (Maintainer{}).incrementalLookback(), (Maintainer{}).interval(); got < cadence {
		t.Fatalf("incremental lookback %s must cover at least one cadence", got)
	}
}
