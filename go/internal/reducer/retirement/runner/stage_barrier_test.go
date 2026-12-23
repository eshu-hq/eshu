// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// barrierFake scripts the BarrierStage store seam.
type barrierFake struct {
	batches    [][2]int64
	batchErr   error
	batchCalls int
	stampAt    time.Time
	stampErr   error
	stamps     int
	added      []struct {
		table string
		delta int64
	}
	addErr   error
	addErrs  []error
	advances [][2]string
	advErr   error
	onBatch  func(call int)
}

func (f *barrierFake) DeleteSharedIntentsBatch(_ context.Context, _, _ string, _ int64, _ string, _ []string, _ int) (int64, int64, error) {
	f.batchCalls++
	if f.batchCalls > 10 {
		return 0, 0, errors.New("excessive delete batch iterations")
	}
	if f.onBatch != nil {
		f.onBatch(f.batchCalls)
	}
	if f.batchErr != nil {
		return 0, 0, f.batchErr
	}
	if len(f.batches) == 0 {
		return 0, 0, nil
	}
	batch := f.batches[0]
	f.batches = f.batches[1:]
	return batch[0], batch[1], nil
}

func (f *barrierFake) StampIntentBarrier(context.Context, string, string, int64) (time.Time, error) {
	f.stamps++
	return f.stampAt, f.stampErr
}

func (f *barrierFake) AddRowsDeleted(_ context.Context, _, _ string, _ int64, table string, delta int64) error {
	f.added = append(f.added, struct {
		table string
		delta int64
	}{table, delta})
	if len(f.addErrs) > 0 {
		err := f.addErrs[0]
		f.addErrs = f.addErrs[1:]
		return err
	}
	return f.addErr
}

func (f *barrierFake) AdvancePhase(_ context.Context, _, _ string, _ int64, expected, next string) error {
	f.advances = append(f.advances, [2]string{expected, next})
	return f.advErr
}

func barrierRec() *pgretirement.ClaimedRetirement {
	rec := claimed("")
	rec.Phase = "barrier"
	rec.GraphScopeIDs = []string{"scope-1"}
	return rec
}

func newBarrierStage(fake *barrierFake, blocking int64, countErr error) (*runner.BarrierStage, *[]string) {
	domainsSeen := new([]string)
	stage := &runner.BarrierStage{
		Store: fake,
		CountPreBarrierLeases: func(_ context.Context, domains []string, _ time.Time) (int64, runner.BlockingLease, error) {
			*domainsSeen = domains
			return blocking, runner.BlockingLease{Domain: "code_calls", PartitionID: 3, LeaseOwner: "worker-1"}, countErr
		},
		BatchSize: 2,
		Backoff:   time.Minute,
		Clock:     fixedClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
	}
	return stage, domainsSeen
}

func TestBarrierStageSkipsOtherPhases(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"fenced", "quiesce", "graph_retract", "census", "purge", "finalize", "done"} {
		fake := &barrierFake{}
		stage, _ := newBarrierStage(fake, 0, nil)
		rec := barrierRec()
		rec.Phase = phase
		if err := stage.Run(context.Background(), rec); err != nil {
			t.Fatalf("phase %s: %v", phase, err)
		}
		if fake.batchCalls != 0 || fake.stamps != 0 || len(fake.advances) != 0 {
			t.Fatalf("phase %s ran the barrier: %+v", phase, fake)
		}
	}
}

func TestBarrierStageDeletesStampsAndAdvances(t *testing.T) {
	t.Parallel()
	stamped := time.Date(2026, 12, 22, 12, 1, 0, 0, time.UTC)
	fake := &barrierFake{batches: [][2]int64{{2, 2}, {1, 0}, {0, 0}}, stampAt: stamped}
	stage, domainsSeen := newBarrierStage(fake, 0, nil)
	rec := barrierRec()
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("BarrierStage: %v", err)
	}
	if fake.batchCalls != 3 {
		t.Fatalf("batch calls = %d, want 3 chunks until both counts read zero", fake.batchCalls)
	}
	if len(fake.added) != 3 ||
		fake.added[0].table != "shared_projection_intents" || fake.added[0].delta != 2 ||
		fake.added[1].table != "shared_projection_unroutable_intents" || fake.added[1].delta != 2 ||
		fake.added[2].table != "shared_projection_intents" || fake.added[2].delta != 1 {
		t.Fatalf("rows_deleted adds = %+v, want per-chunk adds (shared=2, unroutable=2, shared=1)", fake.added)
	}
	if fake.stamps != 1 || !rec.IntentBarrierAt.Equal(stamped) {
		t.Fatalf("stamps = %d barrier = %v, want one stamp at %v", fake.stamps, rec.IntentBarrierAt, stamped)
	}
	if rec.Phase != "graph_retract" || len(fake.advances) != 1 || fake.advances[0] != [2]string{"barrier", "graph_retract"} {
		t.Fatalf("phase = %q advances = %v", rec.Phase, fake.advances)
	}
	seen := map[string]bool{}
	for _, domain := range *domainsSeen {
		seen[domain] = true
	}
	if !seen["code_calls"] || !seen["repo_dependency"] || seen["generation_retention"] || seen["graph_orphan_sweep"] {
		t.Fatalf("barrier domains = %v, want repo graph writers only", *domainsSeen)
	}
}

func TestBarrierStageResumePreservesStampAndParksOnLease(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	existing := now.Add(-time.Hour)
	fake := &barrierFake{stampAt: now}
	stage, _ := newBarrierStage(fake, 1, nil)
	rec := barrierRec()
	rec.IntentBarrierAt = existing
	err := stage.Run(context.Background(), rec)
	var parkErr *runner.ParkError
	if !errors.As(err, &parkErr) || parkErr.Reason != "shared_lease_live" || !parkErr.NextAttemptAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("err = %v, want shared_lease_live park at %v", err, now.Add(time.Minute))
	}
	if fake.stamps != 0 || !rec.IntentBarrierAt.Equal(existing) {
		t.Fatalf("resume re-stamped the barrier: stamps=%d at=%v, want %v preserved", fake.stamps, rec.IntentBarrierAt, existing)
	}
	if len(fake.added) != 0 || len(fake.advances) != 0 {
		t.Fatalf("resume wrote ledger/advance: added=%v advances=%v", fake.added, fake.advances)
	}

	// Deleting fresh intents on a resume re-stamps: the barrier must
	// postdate the new delete or a pre-delete reader could pass 2b'.
	fake = &barrierFake{batches: [][2]int64{{1, 0}}, stampAt: now}
	stage, _ = newBarrierStage(fake, 0, nil)
	rec = barrierRec()
	rec.IntentBarrierAt = existing
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("re-stamp resume: %v", err)
	}
	if fake.stamps != 1 || !rec.IntentBarrierAt.Equal(now) {
		t.Fatalf("re-stamp = %d at %v, want one stamp at %v", fake.stamps, rec.IntentBarrierAt, now)
	}
}

func TestBarrierStageFailuresWrap(t *testing.T) {
	t.Parallel()
	// Missing graph capture fails closed before any delete.
	fake := &barrierFake{}
	stage, _ := newBarrierStage(fake, 0, nil)
	rec := barrierRec()
	rec.GraphScopeIDs = nil
	err := stage.Run(context.Background(), rec)
	var failErr *runner.FailError
	if !errors.As(err, &failErr) || failErr.FailureClass != "missing_graph_capture" || fake.batchCalls != 0 {
		t.Fatalf("missing capture err = %v calls=%d", err, fake.batchCalls)
	}

	boom := errors.New("boom")
	cases := []struct {
		name     string
		fake     *barrierFake
		countErr error
	}{
		{"delete", &barrierFake{batchErr: boom}, nil},
		{"ledger", &barrierFake{batches: [][2]int64{{1, 0}}, addErr: boom}, nil},
		{"ledger-unroutable", &barrierFake{batches: [][2]int64{{1, 2}}, addErrs: []error{nil, boom}}, nil},
		{"stamp", &barrierFake{batches: [][2]int64{{1, 0}}, stampErr: boom}, nil},
		{"count", &barrierFake{stampAt: time.Now()}, boom},
		{"advance", &barrierFake{stampAt: time.Now(), advErr: boom}, nil},
	}
	for _, tc := range cases {
		stage, _ := newBarrierStage(tc.fake, 0, tc.countErr)
		if err := stage.Run(context.Background(), barrierRec()); !errors.Is(err, boom) {
			t.Fatalf("%s wrap = %v, want boom", tc.name, err)
		}
	}

	// Logging covers shared-only, unroutable-only, zero-delete silence, and
	// oldest_claimed_at presence when a pre-barrier lease carries claimed_at.
	for _, tc := range []struct {
		name    string
		batches [][2]int64
		wantLog bool
	}{
		{"shared-only", [][2]int64{{1, 0}}, true},
		{"unroutable-only", [][2]int64{{0, 1}}, true},
		{"zero-deletes", nil, false},
	} {
		var buf bytes.Buffer
		fake := &barrierFake{batches: tc.batches, stampAt: time.Now()}
		stage, _ := newBarrierStage(fake, 0, nil)
		stage.Logger = slog.New(slog.NewTextHandler(&buf, nil))
		if err := stage.Run(context.Background(), barrierRec()); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := strings.Contains(buf.String(), "repository retirement shared intents deleted")
		if got != tc.wantLog {
			t.Fatalf("%s logged delete=%v, want %v (logs=%s)", tc.name, got, tc.wantLog, buf.String())
		}
	}
	claimedAt := time.Date(2026, 12, 22, 11, 30, 0, 0, time.UTC)
	var waitBuf bytes.Buffer
	stageWithClaim := &runner.BarrierStage{
		Store: &barrierFake{stampAt: time.Now()},
		CountPreBarrierLeases: func(_ context.Context, _ []string, _ time.Time) (int64, runner.BlockingLease, error) {
			return 1, runner.BlockingLease{Domain: "code_calls", PartitionID: 2, LeaseOwner: "w", ClaimedAt: &claimedAt}, nil
		},
		Clock:  fixedClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		Logger: slog.New(slog.NewTextHandler(&waitBuf, nil)),
	}
	var pErr *runner.ParkError
	if err := stageWithClaim.Run(context.Background(), barrierRec()); !errors.As(err, &pErr) {
		t.Fatalf("claimed_at wait err = %v", err)
	}
	if !strings.Contains(waitBuf.String(), "oldest_claimed_at=") {
		t.Fatalf("wait log missing oldest_claimed_at: %s", waitBuf.String())
	}
	if !pErr.NextAttemptAt.Equal(time.Date(2026, 12, 22, 12, 0, 30, 0, time.UTC)) {
		t.Fatalf("default stage backoff next = %v, want +30s", pErr.NextAttemptAt)
	}

	// Context cancellation between chunks stops the loop and preserves
	// chunk-1's AddRowsDeleted ledger calls so committed deletes are never lost.
	ctx, cancel := context.WithCancel(context.Background())
	fake = &barrierFake{batches: [][2]int64{{2, 3}, {1, 1}}}
	fake.onBatch = func(call int) {
		if call == 1 {
			cancel()
		}
	}
	stage, _ = newBarrierStage(fake, 0, nil)
	if err := stage.Run(ctx, barrierRec()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled loop err = %v", err)
	}
	if fake.batchCalls != 1 {
		t.Fatalf("batch calls after cancel = %d, want 1", fake.batchCalls)
	}
	if len(fake.added) != 2 ||
		fake.added[0].table != "shared_projection_intents" || fake.added[0].delta != 2 ||
		fake.added[1].table != "shared_projection_unroutable_intents" || fake.added[1].delta != 3 {
		t.Fatalf("rows_deleted after mid-loop cancel = %+v, want chunk-1 counts (2, 3) preserved", fake.added)
	}
}
