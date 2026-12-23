// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestTickReadyOrMissingStateNeverAcquiresGateOrReadsQueue(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		found  bool
		reason string
	}{
		{"ready", true, ReasonReady},
		{"missing row", false, ReasonNoStateRow},
	} {
		database := &fakeDatabase{}
		database.set(tc.found, stateReady)
		database.setDrain(drainedWithContent)
		build := &fakeBuild{outcome: postgres.ContentSearchIndexTryBuilt}
		gate := &fakeGate{}
		f := newTestFinalizer(database, build, gate, Options{})
		for _, result := range tickN(t, f, 3) {
			if result.Counted || result.Reason != tc.reason {
				t.Fatalf("%s: result = %+v, want uncounted %q", tc.name, result, tc.reason)
			}
		}
		if gate.acquires() != 0 || build.callCount() != 0 || database.drainReads != 0 {
			t.Fatalf("%s: gate acquires=%d builds=%d drain reads=%d, want 0/0/0",
				tc.name, gate.acquires(), build.callCount(), database.drainReads)
		}
	}
}

func TestTickBuildsOnlyAfterTwoConsecutiveDrainedPolls(t *testing.T) {
	t.Parallel()

	for _, state := range []string{stateNotBuilt, stateFailed} {
		database := &fakeDatabase{}
		database.set(true, state)
		database.setDrain(drainedWithContent)
		build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt}
		gate := &fakeGate{}
		f := newTestFinalizer(database, build, gate, Options{})

		first, err := f.Tick(context.Background())
		if err != nil || first.Reason != ReasonDrainDebounce || first.Counted || build.callCount() != 0 || gate.acquires() != 0 {
			t.Fatalf("%s poll 1 = %+v, %v (builds=%d gate=%d), want debounce without build or gate", state, first, err, build.callCount(), gate.acquires())
		}
		second, err := f.Tick(context.Background())
		if err != nil || second.Outcome != OutcomeSuccess || !second.Counted || build.callCount() != 1 {
			t.Fatalf("%s poll 2 = %+v, %v (builds=%d), want one successful build", state, second, err, build.callCount())
		}
		if gate.acquires() != 1 || gate.released != 1 || gate.loops[0] != LoopName {
			t.Fatalf("%s gate loops=%v released=%d, want one %q acquire released after the pass", state, gate.loops, gate.released, LoopName)
		}
		third, _ := f.Tick(context.Background())
		if third.Reason != ReasonReady || build.callCount() != 1 {
			t.Fatalf("%s poll 3 = %+v (builds=%d), want ready no-op", state, third, build.callCount())
		}
	}
}

func TestTickDebounceResetsWhenDrainIsInterrupted(t *testing.T) {
	t.Parallel()

	database := &fakeDatabase{}
	database.set(true, stateNotBuilt)
	build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt}
	f := newTestFinalizer(database, build, nil, Options{})

	open := drainedWithContent
	open.HasOpenWork = true
	empty := drainedWithContent
	empty.HasContent = false
	for i, step := range []struct {
		drain      drainState
		wantReason string
	}{
		{drainedWithContent, ReasonDrainDebounce},
		{open, ReasonQueueOpen},
		{drainedWithContent, ReasonDrainDebounce},
		{empty, ReasonContentEmpty},
		{drainedWithContent, ReasonDrainDebounce},
	} {
		database.setDrain(step.drain)
		result, _ := f.Tick(context.Background())
		if result.Reason != step.wantReason || build.callCount() != 0 {
			t.Fatalf("poll %d = %+v (builds=%d), want %q and no build", i+1, result, build.callCount(), step.wantReason)
		}
	}
	database.setDrain(drainedWithContent)
	if result, _ := f.Tick(context.Background()); result.Outcome != OutcomeSuccess || build.callCount() != 1 {
		t.Fatalf("final poll = %+v (builds=%d), want build after two consecutive drained polls", result, build.callCount())
	}
}

func TestTickFreshBuildingIsLeftToItsFinalizerAndStaleBuildingIsReclaimed(t *testing.T) {
	t.Parallel()

	database := &fakeDatabase{buildAgeSec: sql.NullFloat64{Float64: 60, Valid: true}}
	database.set(true, stateBuilding)
	database.setDrain(drainedWithContent)
	build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt}
	gate := &fakeGate{}
	f := newTestFinalizer(database, build, gate, Options{})
	for _, result := range tickN(t, f, 3) {
		if result.Reason != ReasonBuildingLive || result.Counted {
			t.Fatalf("fresh building result = %+v, want uncounted %q", result, ReasonBuildingLive)
		}
	}
	if database.drainReads != 0 || gate.acquires() != 0 || build.callCount() != 0 {
		t.Fatalf("fresh building: drain reads=%d gate=%d builds=%d, want 0/0/0", database.drainReads, gate.acquires(), build.callCount())
	}

	database.mu.Lock()
	database.buildAgeSec = sql.NullFloat64{Float64: (16 * time.Minute).Seconds(), Valid: true}
	database.mu.Unlock()
	results := tickN(t, f, 2)
	if results[0].Reason != ReasonDrainDebounce || results[1].Outcome != OutcomeSuccess || build.callCount() != 1 {
		t.Fatalf("stale building results = %+v (builds=%d), want debounce then one build", results, build.callCount())
	}
}

func TestTickGatePauseSkipsWithoutBuilding(t *testing.T) {
	t.Parallel()

	for _, gate := range []*fakeGate{{reason: "concurrency_limit"}, {err: errors.New("probe down")}} {
		database := &fakeDatabase{}
		database.set(true, stateNotBuilt)
		database.setDrain(drainedWithContent)
		build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt}
		f := newTestFinalizer(database, build, gate, Options{})
		results := tickN(t, f, 2)
		if results[1].Outcome != OutcomeSkipped || results[1].Reason != ReasonGatePaused || !results[1].Counted {
			t.Fatalf("paused result = %+v, want counted skipped %q", results[1], ReasonGatePaused)
		}
		if build.callCount() != 0 || gate.acquires() != 1 {
			t.Fatalf("paused gate: builds=%d acquires=%d, want 0/1", build.callCount(), gate.acquires())
		}
		gate.mu.Lock()
		gate.reason, gate.err = "", nil
		gate.mu.Unlock()
		if result, _ := f.Tick(context.Background()); result.Outcome != OutcomeSuccess || build.callCount() != 1 {
			t.Fatalf("after pause cleared = %+v (builds=%d), want the next poll to build", result, build.callCount())
		}
	}
}

func TestTickMapsLifecycleOutcomes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		outcome    postgres.ContentSearchIndexTryOutcome
		want       Outcome
		wantReason string
	}{
		{postgres.ContentSearchIndexTryBuilt, OutcomeSuccess, ReasonBuilt},
		{postgres.ContentSearchIndexTryLockBusy, OutcomeSkipped, ReasonLockBusy},
		{postgres.ContentSearchIndexTryAlreadyReady, OutcomeSkipped, ReasonAlreadyReady},
	} {
		database := &fakeDatabase{}
		database.set(true, stateNotBuilt)
		database.setDrain(drainedWithContent)
		f := newTestFinalizer(database, &fakeBuild{outcome: tc.outcome}, nil, Options{})
		results := tickN(t, f, 2)
		if results[1].Outcome != tc.want || results[1].Reason != tc.wantReason {
			t.Fatalf("%s: result = %+v, want %s/%s", tc.outcome, results[1], tc.want, tc.wantReason)
		}
	}
}

func TestTickBuildErrorBacksOffAndResetsOnSuccess(t *testing.T) {
	t.Parallel()

	database := &fakeDatabase{}
	database.set(true, stateNotBuilt)
	database.setDrain(drainedWithContent)
	buildErr := errors.New("create index failed")
	build := &fakeBuild{database: database, err: buildErr}
	f := newTestFinalizer(database, build, nil, Options{PollInterval: time.Second, MaxBackoff: 5 * time.Second})

	_, _ = f.Tick(context.Background())
	wantDelays := []time.Duration{2 * time.Second, 4 * time.Second, 5 * time.Second}
	for i, want := range wantDelays {
		result, err := f.Tick(context.Background())
		if !errors.Is(err, buildErr) || result.Outcome != OutcomeError {
			t.Fatalf("failure %d = %+v, %v; want error wrapping %v", i+1, result, err, buildErr)
		}
		if got := f.nextDelay(result.Outcome); got != want {
			t.Fatalf("delay after failure %d = %s, want %s", i+1, got, want)
		}
	}
	build.mu.Lock()
	build.err = nil
	build.outcome = postgres.ContentSearchIndexTryBuilt
	build.mu.Unlock()
	result, err := f.Tick(context.Background())
	if err != nil || result.Outcome != OutcomeSuccess {
		t.Fatalf("recovery = %+v, %v; want success", result, err)
	}
	if got := f.nextDelay(result.Outcome); got != time.Second {
		t.Fatalf("delay after success = %s, want the poll interval", got)
	}
}

func TestTickReadErrorIsCountedError(t *testing.T) {
	t.Parallel()

	readErr := errors.New("connection refused")
	database := &fakeDatabase{readErr: readErr}
	f := newTestFinalizer(database, &fakeBuild{}, nil, Options{})
	result, err := f.Tick(context.Background())
	if !errors.Is(err, readErr) || result.Outcome != OutcomeError || !result.Counted {
		t.Fatalf("read error = %+v, %v; want counted error wrapping %v", result, err, readErr)
	}
}

func TestTickCanceledBuildIsCanceledNotError(t *testing.T) {
	t.Parallel()

	database := &fakeDatabase{}
	database.set(true, stateNotBuilt)
	database.setDrain(drainedWithContent)
	build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt, block: make(chan struct{})}
	f := newTestFinalizer(database, build, nil, Options{})
	if f.options.PollInterval != 30*time.Second || f.options.MaxBackoff != time.Hour || f.options.StaleBuildingAfter != 15*time.Minute {
		t.Fatalf("default options = (%s, %s, %s), want (30s, 1h, 15m)", f.options.PollInterval, f.options.MaxBackoff, f.options.StaleBuildingAfter)
	}
	_, _ = f.Tick(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	go func() {
		result, _ := f.Tick(ctx)
		done <- result
	}()
	deadline := time.Now().Add(2 * time.Second)
	for build.callCount() == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("build did not start")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case result := <-done:
		if result.Outcome != OutcomeCanceled || !result.Counted {
			t.Fatalf("canceled build result = %+v, want counted canceled", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled build did not return")
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	t.Parallel()

	database := &fakeDatabase{}
	database.set(true, stateReady)
	f := newTestFinalizer(database, &fakeBuild{}, nil, Options{PollInterval: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		database.mu.Lock()
		reads := database.stateReads
		database.mu.Unlock()
		if reads > 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("Run did not execute first poll")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() = %v, want nil on cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
