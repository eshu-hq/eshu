// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// phaseAdvancer records AdvancePhase calls for the stage tests.
type phaseAdvancer struct {
	calls [][2]string
	err   error
}

func (a *phaseAdvancer) AdvancePhase(_ context.Context, _, _ string, _ int64, expected, next string) error {
	a.calls = append(a.calls, [2]string{expected, next})
	return a.err
}

func quiesceRec(phase string) *pgretirement.ClaimedRetirement {
	rec := claimed("")
	rec.Phase = phase
	rec.GraphScopeIDs = []string{"scope-1"}
	return rec
}

func newQuiesceStage(store *phaseAdvancer, counts runner.QuiesceCounts, reassertErr error) (*runner.QuiesceStage, *int) {
	calls := new(int)
	stage := &runner.QuiesceStage{
		Store: store,
		Reassert: func(_ context.Context, _ []string) (runner.QuiesceCounts, error) {
			*calls++
			return counts, reassertErr
		},
		Backoff: 90 * time.Second,
		Clock:   fixedClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	}
	return stage, calls
}

func TestQuiesceStageSkipsPastPhases(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"barrier", "graph_retract", "census", "purge", "finalize", "done"} {
		store := &phaseAdvancer{}
		stage, calls := newQuiesceStage(store, runner.QuiesceCounts{}, nil)
		if err := stage.Run(context.Background(), quiesceRec(phase)); err != nil {
			t.Fatalf("phase %s: %v", phase, err)
		}
		if *calls != 0 || len(store.calls) != 0 {
			t.Fatalf("phase %s ran the recheck (calls=%d advances=%v), want a no-op", phase, *calls, store.calls)
		}
	}
}

func TestQuiesceStageAdvancesQuietScopes(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"fenced", "quiesce"} {
		store := &phaseAdvancer{}
		stage, calls := newQuiesceStage(store, runner.QuiesceCounts{}, nil)
		rec := quiesceRec(phase)
		if err := stage.Run(context.Background(), rec); err != nil {
			t.Fatalf("phase %s: %v", phase, err)
		}
		if *calls != 1 || rec.Phase != "barrier" || len(store.calls) != 1 || store.calls[0] != [2]string{phase, "barrier"} {
			t.Fatalf("phase %s: rec.Phase=%q calls=%d advances=%v", phase, rec.Phase, *calls, store.calls)
		}
	}
}

func TestQuiesceStageParksOnLiveLeases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		counts runner.QuiesceCounts
		reason string
	}{
		{"projector", runner.QuiesceCounts{LiveProjectorLeases: 2}, "projector_lease_live"},
		{"reducer", runner.QuiesceCounts{LiveReducerLeases: 1}, "reducer_lease_live"},
		// A live lease parks even beside a live generation: the writer may
		// finish and quiesce, so the wait wins over failing closed.
		{"projector beats generation", runner.QuiesceCounts{LiveProjectorLeases: 1, LiveGenerations: 1}, "projector_lease_live"},
	}
	for _, tc := range cases {
		store := &phaseAdvancer{}
		stage, _ := newQuiesceStage(store, tc.counts, nil)
		err := stage.Run(context.Background(), quiesceRec("fenced"))
		var parkErr *runner.ParkError
		if !errors.As(err, &parkErr) {
			t.Fatalf("%s: err = %v, want *ParkError", tc.name, err)
		}
		if parkErr.Reason != tc.reason || !parkErr.NextAttemptAt.Equal(now.Add(90*time.Second)) {
			t.Fatalf("%s: park = %+v, want %s at %v", tc.name, parkErr, tc.reason, now.Add(90*time.Second))
		}
		if len(store.calls) != 0 {
			t.Fatalf("%s: advanced on a park: %v", tc.name, store.calls)
		}
	}
}

func TestQuiesceStageFailsClosed(t *testing.T) {
	t.Parallel()
	// Live generations or actionable reducer rows after the fence fail closed.
	for _, counts := range []runner.QuiesceCounts{
		{LiveGenerations: 1},
		{ActionableReducerRows: 3},
	} {
		stage, _ := newQuiesceStage(&phaseAdvancer{}, counts, nil)
		err := stage.Run(context.Background(), quiesceRec("fenced"))
		var failErr *runner.FailError
		if !errors.As(err, &failErr) || failErr.FailureClass != "quiesce_not_reached" {
			t.Fatalf("counts %+v: err = %v, want quiesce_not_reached FailError", counts, err)
		}
		if !strings.Contains(string(failErr.Details), `"live_generations"`) {
			t.Fatalf("details = %s, want the counts ledger", failErr.Details)
		}
	}
	// Missing graph capture fails closed without running the recheck.
	stage, calls := newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{}, nil)
	rec := quiesceRec("fenced")
	rec.GraphScopeIDs = nil
	err := stage.Run(context.Background(), rec)
	var failErr *runner.FailError
	if !errors.As(err, &failErr) || failErr.FailureClass != "missing_graph_capture" || *calls != 0 {
		t.Fatalf("missing capture err = %v calls=%d, want missing_graph_capture with no recheck", err, *calls)
	}
	// Statement errors wrap as ordinary errors (not Park/Fail).
	reassertErr := errors.New("recheck boom")
	stage, _ = newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{}, reassertErr)
	err = stage.Run(context.Background(), quiesceRec("fenced"))
	if !errors.Is(err, reassertErr) || errors.As(err, &failErr) {
		t.Fatalf("reassert wrap = %v", err)
	}
	advanceErr := errors.New("advance boom")
	stage, _ = newQuiesceStage(&phaseAdvancer{err: advanceErr}, runner.QuiesceCounts{}, nil)
	if err := stage.Run(context.Background(), quiesceRec("fenced")); !errors.Is(err, advanceErr) {
		t.Fatalf("advance wrap = %v", err)
	}
}
