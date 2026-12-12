// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const fakeHolderReport = "fake holder report"

var errFakeQuery = errors.New("fake query failure")

var (
	partlyVisible = visibilityStats{RelPages: 4, RelAllVisible: 1}
	fullyVisible  = visibilityStats{RelPages: 4, RelAllVisible: 4}
)

// fakeVisibilityProbe returns a probe that reads stats from the given
// sequence, repeating its last entry, and counts vacuums and reports.
func fakeVisibilityProbe(vacuums, reports *int, sequence ...visibilityStats) visibilityProbe {
	return visibilityProbe{
		check: func(context.Context) error { return nil },
		vacuum: func(context.Context) error {
			*vacuums++
			return nil
		},
		stats: func(context.Context) (visibilityStats, error) {
			return sequence[min(*vacuums, len(sequence))-1], nil
		},
		report: func(context.Context) string {
			*reports++
			return fakeHolderReport
		},
	}
}

func TestWaitAllVisibleLoopSucceeds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		sequence    []visibilityStats
		wantVacuums int
	}{
		{"covered on first poll", []visibilityStats{fullyVisible}, 1},
		{"covered after three polls", []visibilityStats{partlyVisible, partlyVisible, fullyVisible}, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var vacuums, reports int
			err := waitAllVisible(context.Background(), fakeVisibilityProbe(&vacuums, &reports, tc.sequence...),
				"winners", time.Minute, time.Millisecond)
			if err != nil {
				t.Fatalf("waitAllVisible() = %v, want nil", err)
			}
			if vacuums != tc.wantVacuums || reports != 0 {
				t.Fatalf("vacuums=%d reports=%d, want %d and 0", vacuums, reports, tc.wantVacuums)
			}
		})
	}
}

func TestWaitAllVisibleLoopTimeoutCarriesReport(t *testing.T) {
	t.Parallel()
	var vacuums, reports int
	err := waitAllVisible(context.Background(), fakeVisibilityProbe(&vacuums, &reports, partlyVisible),
		"winners", 200*time.Millisecond, time.Millisecond)
	requireWaitError(t, err, "visibility map of winners not fully covered after 200ms", fakeHolderReport)
	if vacuums == 0 || reports != 1 {
		t.Fatalf("vacuums=%d reports=%d, want at least 1 and exactly 1", vacuums, reports)
	}
}

// A VACUUM that blocks (a conflicting table lock) must not outlive the bound.
func TestWaitAllVisibleLoopBoundsABlockedVacuum(t *testing.T) {
	t.Parallel()
	var vacuums, reports int
	probe := fakeVisibilityProbe(&vacuums, &reports, partlyVisible)
	probe.vacuum = func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errors.New("vacuum context carried no deadline")
		}
	}
	err := waitAllVisible(context.Background(), probe, "winners", 200*time.Millisecond, time.Millisecond)
	requireWaitError(t, err, "not fully covered after 200ms", fakeHolderReport)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v must wrap context.DeadlineExceeded", err)
	}
}

func TestWaitAllVisibleLoopFailsOnQueryErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		broke func(*visibilityProbe)
	}{
		{"vacuum", func(p *visibilityProbe) {
			p.vacuum = func(context.Context) error { return errFakeQuery }
		}},
		{"stats read", func(p *visibilityProbe) {
			p.stats = func(context.Context) (visibilityStats, error) { return visibilityStats{}, errFakeQuery }
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var vacuums, reports int
			probe := fakeVisibilityProbe(&vacuums, &reports, fullyVisible)
			tc.broke(&probe)
			err := waitAllVisible(context.Background(), probe, "winners", time.Minute, time.Millisecond)
			requireWaitError(t, err, "visibility wait on winners", fakeHolderReport)
			if !errors.Is(err, errFakeQuery) {
				t.Fatalf("error %v must wrap the query failure", err)
			}
		})
	}
}

func TestWaitAllVisibleLoopFailsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var vacuums, reports int
	probe := fakeVisibilityProbe(&vacuums, &reports, partlyVisible)
	probe.stats = func(context.Context) (visibilityStats, error) {
		cancel()
		return partlyVisible, nil
	}
	err := waitAllVisible(ctx, probe, "winners", time.Minute, time.Minute)
	requireWaitError(t, err, "visibility wait on winners cancelled", fakeHolderReport)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v must wrap context.Canceled", err)
	}
}

// A relation the wait cannot cover (a partitioned parent, a view) must fail
// before the first VACUUM, so a partitioned parent never vacuums every child
// or hides its relkind error behind the timeout.
func TestWaitAllVisibleLoopRejectsRelationBeforeVacuum(t *testing.T) {
	t.Parallel()
	var vacuums, reports int
	probe := fakeVisibilityProbe(&vacuums, &reports, fullyVisible)
	probe.check = func(context.Context) error { return checkVisibilityRelkind("winners", "p") }
	err := waitAllVisible(context.Background(), probe, "winners", time.Minute, time.Millisecond)
	requireWaitError(t, err, "visibility wait on winners", `relkind "p"`, fakeHolderReport)
	if vacuums != 0 {
		t.Fatalf("vacuums=%d, want 0 for a rejected relation", vacuums)
	}
}

// A wait whose context has already ended must not start another VACUUM, so a
// deadline reached between polls cannot turn the timeout into a vacuum error.
func TestWaitAllVisibleLoopNoVacuumAfterContextEnds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var vacuums, reports int
	err := waitAllVisible(ctx, fakeVisibilityProbe(&vacuums, &reports, fullyVisible),
		"winners", time.Minute, time.Millisecond)
	requireWaitError(t, err, "visibility wait on winners cancelled", fakeHolderReport)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v must wrap context.Canceled", err)
	}
	if vacuums != 0 || reports != 1 {
		t.Fatalf("vacuums=%d reports=%d, want 0 and 1", vacuums, reports)
	}
}

func requireWaitError(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("waitAllVisible() = nil, want an error")
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q:\n%v", want, err)
		}
	}
}
