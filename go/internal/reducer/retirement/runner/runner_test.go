// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// fakeStore is a scripted claim store recording every mutation.
type fakeStore struct {
	mu          sync.Mutex
	rec         *pgretirement.ClaimedRetirement
	claimErr    error
	heartbeatFn func(call int) error
	heartbeats  int
	casErr      error
	casCalls    [][2]string
	parked      []time.Time
	failed      []string
}

func (f *fakeStore) ClaimNext(context.Context, string, time.Duration) (*pgretirement.ClaimedRetirement, error) {
	return f.rec, f.claimErr
}

func (f *fakeStore) Heartbeat(context.Context, string, string, int64, time.Duration) (time.Time, error) {
	f.mu.Lock()
	f.heartbeats++
	call := f.heartbeats
	fn := f.heartbeatFn
	f.mu.Unlock()
	if fn != nil {
		if err := fn(call); err != nil {
			return time.Time{}, err
		}
	}
	return time.Now().Add(time.Minute), nil
}

func (f *fakeStore) CompareAndSetPlanHash(_ context.Context, _, _ string, _ int64, expected, next string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.casCalls = append(f.casCalls, [2]string{expected, next})
	return f.casErr
}

func (f *fakeStore) Park(_ context.Context, _, _ string, _ int64, _ string, next time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parked = append(f.parked, next)
	return nil
}

func (f *fakeStore) Fail(_ context.Context, _, _ string, _ int64, class string, _ []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, class)
	return nil
}

// stageFunc adapts a test function to runner.Stage.
type stageFunc func(ctx context.Context, rec *pgretirement.ClaimedRetirement) error

func (f stageFunc) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	return f(ctx, rec)
}

func claimed(plan string) *pgretirement.ClaimedRetirement {
	return &pgretirement.ClaimedRetirement{
		RetirementID: "rr_1", RepoID: "repo-1", ScopeID: "scope-1",
		State: "running", Phase: "fenced", LeaseOwner: "owner-a", LeaseEpoch: 2,
		ClaimUntil: time.Now().Add(time.Minute), PlanHash: plan,
	}
}

func newRunner(store *fakeStore) *runner.Runner {
	return &runner.Runner{
		Store: store,
		Config: runner.Config{
			LeaseOwner: "owner-a", LeaseTTL: time.Minute,
			HeartbeatInterval: 10 * time.Millisecond, EmptyStagesBackoff: time.Second,
		},
	}
}

func TestRunOnceEmptyStagesParksBackToPending(t *testing.T) {
	t.Parallel()
	store := &fakeStore{rec: claimed("")}
	res, err := newRunner(store).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !res.Claimed || !res.Parked || res.Failed || len(store.parked) != 1 {
		t.Fatalf("result = %+v, parked = %v; want one park", res, store.parked)
	}
}

func TestRunOnceEmptyClaimIsNoOp(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	res, err := newRunner(store).RunOnce(context.Background())
	if err != nil || res.Claimed {
		t.Fatalf("result = %+v, %v; want unclaimed nil", res, err)
	}
}

func TestRunOncePlanHashStampAndMismatch(t *testing.T) {
	t.Parallel()
	// Unstamped row: CAS stamps the runner plan.
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	r.PlanHash = "plan-a"
	if _, err := r.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce stamp: %v", err)
	}
	if len(store.casCalls) != 1 || store.casCalls[0] != [2]string{"", "plan-a"} {
		t.Fatalf("cas calls = %v, want one empty->plan-a", store.casCalls)
	}
	// Drifted stored hash: fail closed, no park.
	store = &fakeStore{rec: claimed("plan-old")}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce mismatch: %v", err)
	}
	if !res.Failed || len(store.failed) != 1 || store.failed[0] != runner.FailureClassPlanHashMismatch || len(store.parked) != 0 {
		t.Fatalf("result = %+v failed = %v parked = %v; want one plan_hash_mismatch fail and no park",
			res, store.failed, store.parked)
	}
	// CAS-reported mismatch also fails closed.
	store = &fakeStore{rec: claimed("plan-a"), casErr: pgretirement.ErrPlanHashMismatch}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err = r.RunOnce(context.Background())
	if err != nil || !res.Failed {
		t.Fatalf("cas mismatch result = %+v, %v; want failed", res, err)
	}
}

func TestRunOnceStagesRunUnderLeaseDeadline(t *testing.T) {
	t.Parallel()
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	var deadline time.Time
	var hasDeadline bool
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		deadline, hasDeadline = ctx.Deadline()
		return nil
	})}
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if res.StagesRun != 1 || !res.Parked {
		t.Fatalf("result = %+v, want one stage then park", res)
	}
	if !hasDeadline || !deadline.Equal(store.rec.ClaimUntil) {
		t.Fatalf("stage deadline = %v (set %v), want the claim expiry %v", deadline, hasDeadline, store.rec.ClaimUntil)
	}
}

func TestRunOnceHeartbeatLeaseLostCancelsStage(t *testing.T) {
	t.Parallel()
	store := &fakeStore{rec: claimed("")}
	store.heartbeatFn = func(int) error { return pgretirement.ErrLeaseLost }
	r := newRunner(store)
	stageSawCancel := make(chan struct{})
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		<-ctx.Done()
		close(stageSawCancel)
		return ctx.Err()
	})}
	done := make(chan error, 1)
	go func() {
		_, err := r.RunOnce(context.Background())
		done <- err
	}()
	select {
	case <-stageSawCancel:
	case <-time.After(5 * time.Second):
		t.Fatal("stage never observed the lease-lost cancellation")
	}
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("RunOnce err = %v, want the stage cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not return after lease loss (heartbeat goroutine leak or hang)")
	}
}

func TestRunnerValidation(t *testing.T) {
	t.Parallel()
	if _, err := (&runner.Runner{}).RunOnce(context.Background()); !errors.Is(err, runner.ErrStoreRequired) {
		t.Fatalf("err = %v, want ErrStoreRequired", err)
	}
	r := &runner.Runner{Store: &fakeStore{}}
	if _, err := r.RunOnce(context.Background()); err == nil {
		t.Fatal("empty lease owner accepted")
	}
}

func TestRunPollsUntilCancel(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	r := newRunner(store)
	r.Config.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := r.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
