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

// fakePurger records claimed purge calls for the purge stage tests.
type fakePurger struct {
	calls  []runner.ClaimedPurgeRequest
	result runner.ClaimedPurgeResult
	err    error
}

func (f *fakePurger) PurgeClaimedRetirement(_ context.Context, req runner.ClaimedPurgeRequest) (runner.ClaimedPurgeResult, error) {
	f.calls = append(f.calls, req)
	return f.result, f.err
}

var purgeNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func purgeRec() *pgretirement.ClaimedRetirement {
	rec := claimed("")
	rec.Phase = "purge"
	rec.ClaimUntil = purgeNow.Add(4 * time.Minute)
	return rec
}

func newPurgeStage(purger *fakePurger) *runner.PurgeStage {
	return &runner.PurgeStage{
		Purger:  purger,
		Backoff: 45 * time.Second,
		Clock:   fixedClock(purgeNow),
	}
}

func TestPurgeStageSkipsOtherPhases(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"fenced", "quiesce", "barrier", "graph_retract", "census", "done"} {
		purger := &fakePurger{}
		rec := purgeRec()
		rec.Phase = phase
		if err := newPurgeStage(purger).Run(context.Background(), rec); err != nil {
			t.Fatalf("phase %s: %v", phase, err)
		}
		if len(purger.calls) != 0 {
			t.Fatalf("phase %s purged, want a no-op", phase)
		}
	}
}

func TestPurgeStageRefusesUnwiredPurger(t *testing.T) {
	t.Parallel()
	if err := (&runner.PurgeStage{}).Run(context.Background(), purgeRec()); err == nil {
		t.Fatal("unwired purge stage accepted a purge-phase row")
	}
}

func TestPurgeStageParksInsideTakeoverSafetyWindow(t *testing.T) {
	t.Parallel()
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	rec := purgeRec()
	rec.TakeoverAt = purgeNow.Add(-10 * time.Second)
	err := newPurgeStage(purger).Run(context.Background(), rec)
	var parkErr *runner.ParkError
	if !errors.As(err, &parkErr) {
		t.Fatalf("err = %v, want *ParkError", err)
	}
	if parkErr.Reason != runner.BlockedClaimFenceBusy {
		t.Fatalf("reason = %q, want %q", parkErr.Reason, runner.BlockedClaimFenceBusy)
	}
	if want := rec.TakeoverAt.Add(runner.DefaultMaxGraphStatementTimeout); !parkErr.NextAttemptAt.Equal(want) {
		t.Fatalf("next attempt = %v, want takeover+30s %v", parkErr.NextAttemptAt, want)
	}
	if len(purger.calls) != 0 {
		t.Fatalf("purge ran inside the safety window: %v", purger.calls)
	}
	if rec.State != "running" || rec.Phase != "purge" {
		t.Fatalf("rec = %s/%s, want untouched running/purge", rec.State, rec.Phase)
	}
}

func TestPurgeStageRunsAtSafetyWindowEdge(t *testing.T) {
	t.Parallel()
	// Exactly at takeover+window is past the window (Before is strict).
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	rec := purgeRec()
	rec.TakeoverAt = purgeNow.Add(-runner.DefaultMaxGraphStatementTimeout)
	if err := newPurgeStage(purger).Run(context.Background(), rec); err != nil {
		t.Fatalf("edge: %v", err)
	}
	if len(purger.calls) != 1 {
		t.Fatalf("calls = %v, want one purge at the window edge", purger.calls)
	}
	// A custom shorter window admits a fresher takeover.
	purger.calls = nil
	stage := newPurgeStage(purger)
	stage.SafetyWindow = 5 * time.Second
	rec = purgeRec()
	rec.TakeoverAt = purgeNow.Add(-10 * time.Second)
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("custom window: %v", err)
	}
	if len(purger.calls) != 1 {
		t.Fatalf("custom window calls = %v, want one purge", purger.calls)
	}
}

func TestPurgeStageCompletesTombstone(t *testing.T) {
	t.Parallel()
	merged := map[string]int64{
		"shared_projection_intents": 7, "parameter_retract_skipped": 1,
		"ingestion_scopes": 2, "code_taint_evidence_projected_node": 3,
	}
	purger := &fakePurger{result: runner.ClaimedPurgeResult{
		Completed: true, GenerationsPurged: 4, ScopesDeleted: 2,
		TaintNodesPruned: 3, InterprocEdgesPruned: 5, RowsDeleted: merged,
	}}
	rec := purgeRec()
	if err := newPurgeStage(purger).Run(context.Background(), rec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec.State != "complete" || rec.Phase != "done" {
		t.Fatalf("rec = %s/%s, want complete/done", rec.State, rec.Phase)
	}
	if rec.RowsDeleted["shared_projection_intents"] != 7 || rec.RowsDeleted["parameter_retract_skipped"] != 1 {
		t.Fatalf("rec rows_deleted lost prior stage counts: %v", rec.RowsDeleted)
	}
	if len(purger.calls) != 1 {
		t.Fatalf("calls = %v, want one", purger.calls)
	}
	call := purger.calls[0]
	if call.RetirementID != "rr_1" || call.LeaseOwner != "owner-a" || call.LeaseEpoch != 2 || !call.ClaimUntil.Equal(rec.ClaimUntil) {
		t.Fatalf("call = %+v, want the claimed lease identity", call)
	}
	// A nil result ledger leaves the recorded counts untouched.
	purger.result.RowsDeleted = nil
	rec = purgeRec()
	rec.RowsDeleted = map[string]int64{"shared_projection_intents": 9}
	if err := newPurgeStage(purger).Run(context.Background(), rec); err != nil {
		t.Fatalf("nil ledger Run: %v", err)
	}
	if rec.RowsDeleted["shared_projection_intents"] != 9 {
		t.Fatalf("nil result ledger clobbered rec counts: %v", rec.RowsDeleted)
	}
}

func TestPurgeStageParksLockBusy(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"scope_lock_busy", "derive_lock_busy"} {
		purger := &fakePurger{result: runner.ClaimedPurgeResult{BlockedReason: reason}}
		err := newPurgeStage(purger).Run(context.Background(), purgeRec())
		var parkErr *runner.ParkError
		if !errors.As(err, &parkErr) {
			t.Fatalf("%s: err = %v, want *ParkError", reason, err)
		}
		if parkErr.Reason != runner.BlockedScopeLockBusy {
			t.Fatalf("%s: park reason = %q, want %q", reason, parkErr.Reason, runner.BlockedScopeLockBusy)
		}
		if want := purgeNow.Add(45 * time.Second); !parkErr.NextAttemptAt.Equal(want) {
			t.Fatalf("%s: next attempt = %v, want %v", reason, parkErr.NextAttemptAt, want)
		}
		if !strings.Contains(parkErr.Detail, reason) {
			t.Fatalf("%s: detail %q does not name the lock", reason, parkErr.Detail)
		}
	}
	// A zero backoff still schedules a future retry.
	purger := &fakePurger{result: runner.ClaimedPurgeResult{BlockedReason: "scope_lock_busy"}}
	stage := &runner.PurgeStage{Purger: purger, Clock: fixedClock(purgeNow)}
	var parkErr *runner.ParkError
	if err := stage.Run(context.Background(), purgeRec()); !errors.As(err, &parkErr) || !parkErr.NextAttemptAt.After(purgeNow) {
		t.Fatalf("zero backoff park = %+v err %v, want a future retry", parkErr, err)
	}
}

func TestPurgeStageFailsClosedOnLiveGenerations(t *testing.T) {
	t.Parallel()
	purger := &fakePurger{result: runner.ClaimedPurgeResult{
		BlockedReason: "terminal_not_reached", BlockingStatuses: "active:1, pending:2",
	}}
	err := newPurgeStage(purger).Run(context.Background(), purgeRec())
	var failErr *runner.FailError
	if !errors.As(err, &failErr) {
		t.Fatalf("err = %v, want *FailError", err)
	}
	if failErr.FailureClass != runner.FailureClassTerminalNotReached {
		t.Fatalf("failure class = %q, want %q", failErr.FailureClass, runner.FailureClassTerminalNotReached)
	}
	if !strings.Contains(string(failErr.Details), "active:1, pending:2") ||
		!strings.Contains(string(failErr.Details), "blocking_statuses") {
		t.Fatalf("details = %s, want the blocking statuses readback", failErr.Details)
	}
	if !strings.Contains(failErr.Error(), "active:1") {
		t.Fatalf("cause does not name the live generations: %v", err)
	}
}

func TestPurgeStageFailsClosedOnGenerationCapExceeded(t *testing.T) {
	t.Parallel()
	purger := &fakePurger{result: runner.ClaimedPurgeResult{
		BlockedReason: "purge_generation_cap_exceeded",
		BlockedDetail: "501 generations exceed the single-transaction bound 500",
	}}
	err := newPurgeStage(purger).Run(context.Background(), purgeRec())
	var failErr *runner.FailError
	if !errors.As(err, &failErr) {
		t.Fatalf("err = %v, want *FailError", err)
	}
	if failErr.FailureClass != runner.FailureClassPurgeGenerationCap {
		t.Fatalf("failure class = %q, want %q", failErr.FailureClass, runner.FailureClassPurgeGenerationCap)
	}
	if !strings.Contains(string(failErr.Details), "501 generations") ||
		!strings.Contains(failErr.Error(), "501 generations") {
		t.Fatalf("details=%s err=%v, want generation bound detail", failErr.Details, err)
	}
}

func TestPurgeStageForwardsRenewedContextDeadline(t *testing.T) {
	t.Parallel()
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	rec := purgeRec()
	// Simulate an initial claim-time ClaimUntil that has already expired
	// during earlier stages, while Runner's leaseDeadlineContext carries
	// the live renewed deadline.
	rec.ClaimUntil = purgeNow.Add(-time.Minute)
	renewed := time.Now().Add(4 * time.Minute).Truncate(time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), renewed)
	defer cancel()
	if err := newPurgeStage(purger).Run(ctx, rec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(purger.calls) != 1 || !purger.calls[0].ClaimUntil.Equal(renewed) {
		t.Fatalf("ClaimUntil = %v, want live ctx deadline %v", purger.calls[0].ClaimUntil, renewed)
	}
}

func TestPurgeStageWrapsPurgerErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("db down")
	for _, cause := range []error{boom, pgretirement.ErrLeaseLost, pgretirement.ErrPhaseMismatch} {
		purger := &fakePurger{err: cause}
		if err := newPurgeStage(purger).Run(context.Background(), purgeRec()); !errors.Is(err, cause) {
			t.Fatalf("err = %v, want wrapped %v", err, cause)
		}
	}
	// A result that is neither completed nor a known blocked exit is a
	// wiring bug, never a silent completion.
	purger := &fakePurger{result: runner.ClaimedPurgeResult{BlockedReason: "surprise"}}
	if err := newPurgeStage(purger).Run(context.Background(), purgeRec()); err == nil ||
		!strings.Contains(err.Error(), "surprise") {
		t.Fatalf("unknown outcome err = %v, want a refusal naming it", err)
	}
	purger = &fakePurger{result: runner.ClaimedPurgeResult{}}
	if err := newPurgeStage(purger).Run(context.Background(), purgeRec()); err == nil {
		t.Fatal("empty outcome accepted as a completion")
	}
}

// TestRunOnceDoesNotParkACompletedTombstone pins the S4 runner contract:
// when the final stage finalizes the row complete/done, RunOnce stops
// the background heartbeat, performs one synchronous renewal before
// purge, passes the fresh deadline into PurgeStage, reports Completed,
// and never parks it back to pending or fires another heartbeat.
func TestRunOnceDoesNotParkACompletedTombstone(t *testing.T) {
	t.Parallel()
	rec := claimed("")
	rec.Phase = "purge"
	rec.ClaimUntil = time.Now().Add(30 * time.Second)
	renewed := time.Now().Add(5 * time.Minute).Truncate(time.Millisecond)
	store := &fakeStore{
		rec: rec,
		heartbeatUntilFn: func(int) (time.Time, error) {
			return renewed, nil
		},
	}
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	r := newRunner(store)
	r.Config.HeartbeatInterval = 5 * time.Millisecond
	r.Stages = []runner.Stage{newPurgeStage(purger)}
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !res.Completed || res.Parked || res.Failed {
		t.Fatalf("res = %+v, want completed only", res)
	}
	if len(store.parked) != 0 || len(store.failed) != 0 {
		t.Fatalf("parked=%v failed=%v, want no terminal write after finalize", store.parked, store.failed)
	}
	if len(purger.calls) != 1 || !purger.calls[0].ClaimUntil.Equal(renewed) {
		t.Fatalf("purge ClaimUntil = %v, want synchronously renewed %v", purger.calls[0].ClaimUntil, renewed)
	}
	hbAfter := store.heartbeats
	time.Sleep(25 * time.Millisecond)
	if store.heartbeats != hbAfter {
		t.Fatalf("heartbeats advanced after purge (%d -> %d); background heartbeat must be stopped before purge", hbAfter, store.heartbeats)
	}
}

func TestRunOnceStopsBeforePurgeWhenPrePurgeRenewLosesLease(t *testing.T) {
	t.Parallel()
	rec := claimed("")
	rec.Phase = "purge"
	store := &fakeStore{
		rec: rec,
		heartbeatUntilFn: func(int) (time.Time, error) {
			return time.Time{}, pgretirement.ErrLeaseLost
		},
	}
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	r := newRunner(store)
	r.Stages = []runner.Stage{newPurgeStage(purger)}
	res, err := r.RunOnce(context.Background())
	if !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
	if res.Completed || res.Parked || len(purger.calls) != 0 {
		t.Fatalf("res=%+v calls=%d, want purge skipped on lost lease", res, len(purger.calls))
	}
}

func TestRunOnceParksOnPrePurgeRenewTransientError(t *testing.T) {
	t.Parallel()
	boom := errors.New("transient pg error")
	rec := claimed("")
	rec.Phase = "purge"
	store := &fakeStore{
		rec: rec,
		heartbeatUntilFn: func(int) (time.Time, error) {
			return time.Time{}, boom
		},
	}
	purger := &fakePurger{result: runner.ClaimedPurgeResult{Completed: true}}
	r := newRunner(store)
	r.Stages = []runner.Stage{newPurgeStage(purger)}
	res, err := r.RunOnce(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if !res.Parked || res.Completed || len(purger.calls) != 0 {
		t.Fatalf("res=%+v calls=%d, want parked without running purge", res, len(purger.calls))
	}
}

// TestRunOnceRequiresBothCompleteStateAndDonePhase pins that a stage
// setting only state="complete" or only phase="done" does not bypass
// parking as Completed.
func TestRunOnceRequiresBothCompleteStateAndDonePhase(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*pgretirement.ClaimedRetirement){
		"complete-not-done": func(rec *pgretirement.ClaimedRetirement) { rec.State = "complete"; rec.Phase = "purge" },
		"done-not-complete": func(rec *pgretirement.ClaimedRetirement) { rec.State = "running"; rec.Phase = "done" },
	} {
		rec := claimed("")
		store := &fakeStore{rec: rec}
		r := newRunner(store)
		r.Stages = []runner.Stage{stageFunc(func(_ context.Context, r *pgretirement.ClaimedRetirement) error {
			mutate(r)
			return nil
		})}
		res, err := r.RunOnce(context.Background())
		if err != nil {
			t.Fatalf("%s: RunOnce: %v", name, err)
		}
		if res.Completed || !res.Parked {
			t.Fatalf("%s: res = %+v, want Parked=true Completed=false", name, res)
		}
	}
}
