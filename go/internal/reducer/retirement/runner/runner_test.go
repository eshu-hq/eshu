// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// fakeStore is a scripted claim store recording every mutation.
type fakeStore struct {
	mu               sync.Mutex
	rec              *pgretirement.ClaimedRetirement
	claimFn          func(call int, ttl time.Duration) (*pgretirement.ClaimedRetirement, error)
	claimCalls       int
	claimTTLs        []time.Duration
	claimErr         error
	heartbeatFn      func(call int) error
	heartbeatUntilFn func(call int) (time.Time, error)
	heartbeats       int
	casErr           error
	casCalls         [][2]string
	parkFn           func(ctx context.Context, next time.Time) error
	parkErr          error
	parked           []time.Time
	parkReasons      []string
	failFn           func(class string) error
	failErr          error
	failed           []string
	failDetails      [][]byte
}

func (f *fakeStore) ClaimNext(_ context.Context, _ string, ttl time.Duration) (*pgretirement.ClaimedRetirement, error) {
	f.mu.Lock()
	f.claimCalls++
	call := f.claimCalls
	f.claimTTLs = append(f.claimTTLs, ttl)
	fn := f.claimFn
	rec := f.rec
	err := f.claimErr
	f.mu.Unlock()
	if fn != nil {
		return fn(call, ttl)
	}
	return rec, err
}

func (f *fakeStore) Heartbeat(context.Context, string, string, int64, time.Duration) (time.Time, error) {
	f.mu.Lock()
	f.heartbeats++
	call := f.heartbeats
	fn := f.heartbeatFn
	untilFn := f.heartbeatUntilFn
	f.mu.Unlock()
	if untilFn != nil {
		return untilFn(call)
	}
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

func (f *fakeStore) Park(ctx context.Context, _, _ string, _ int64, reason string, next time.Time) error {
	f.mu.Lock()
	f.parked = append(f.parked, next)
	f.parkReasons = append(f.parkReasons, reason)
	fn := f.parkFn
	err := f.parkErr
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, next)
	}
	return err
}

func (f *fakeStore) Fail(_ context.Context, _, _ string, _ int64, class string, details []byte) error {
	f.mu.Lock()
	f.failed = append(f.failed, class)
	f.failDetails = append(f.failDetails, details)
	fn := f.failFn
	err := f.failErr
	f.mu.Unlock()
	if fn != nil {
		return fn(class)
	}
	return err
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
	// Unstamped row: CAS stamps the runner plan and proceeds to park (not failed).
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	r.PlanHash = "plan-a"
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce stamp: %v", err)
	}
	if res.Failed || !res.Parked {
		t.Fatalf("RunOnce stamp result = %+v, want Failed=false Parked=true", res)
	}
	if len(store.casCalls) != 1 || store.casCalls[0] != [2]string{"", "plan-a"} {
		t.Fatalf("cas calls = %v, want one empty->plan-a", store.casCalls)
	}
	// Already matching hash: skip redundant CompareAndSetPlanHash write.
	store = &fakeStore{rec: claimed("plan-a")}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err = r.RunOnce(context.Background())
	if err != nil || res.Failed || !res.Parked {
		t.Fatalf("matching plan result = %+v, %v; want Failed=false Parked=true", res, err)
	}
	if len(store.casCalls) != 0 {
		t.Fatalf("matching plan issued redundant CAS calls: %v", store.casCalls)
	}
	// Drifted stored hash: fail closed, no park.
	store = &fakeStore{rec: claimed("plan-old")}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err = r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce mismatch: %v", err)
	}
	if !res.Failed || len(store.failed) != 1 || store.failed[0] != runner.FailureClassPlanHashMismatch || len(store.parked) != 0 {
		t.Fatalf("result = %+v failed = %v parked = %v; want one plan_hash_mismatch fail and no park",
			res, store.failed, store.parked)
	}
	// CAS-reported mismatch on unstamped row (raced stamp) also fails closed.
	store = &fakeStore{rec: claimed(""), casErr: pgretirement.ErrPlanHashMismatch}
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

	// An earlier parent deadline caps stageCtx.Deadline() below ClaimUntil.
	parentCtx, parentCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer parentCancel()
	parentDeadline, _ := parentCtx.Deadline()
	var capped time.Time
	var cappedOK bool
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		capped, cappedOK = ctx.Deadline()
		return nil
	})}
	if _, err := r.RunOnce(parentCtx); err != nil {
		t.Fatalf("RunOnce with parent deadline: %v", err)
	}
	if !cappedOK || !capped.Equal(parentDeadline) {
		t.Fatalf("capped stage deadline = %v (ok %v), want earlier parent deadline %v", capped, cappedOK, parentDeadline)
	}
}

func TestRunOnceHeartbeatRenewsStageDeadline(t *testing.T) {
	t.Parallel()
	rec := claimed("")
	initial := time.Now().Add(80 * time.Millisecond)
	extended := initial.Add(time.Minute)
	rec.ClaimUntil = initial
	renewed := make(chan struct{})
	var closeOnce sync.Once
	store := &fakeStore{
		rec: rec,
		heartbeatUntilFn: func(call int) (time.Time, error) {
			switch call {
			case 1:
				// Zero and earlier timestamps are ignored (monotonic guard).
				return time.Time{}, nil
			case 2:
				return initial.Add(-time.Second), nil
			default:
				closeOnce.Do(func() { close(renewed) })
				return extended, nil
			}
		},
	}
	r := newRunner(store)
	r.Config.HeartbeatInterval = 10 * time.Millisecond
	var afterRenew time.Time
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		select {
		case <-renewed:
		case <-time.After(time.Second):
			return errors.New("timed out waiting for heartbeat renewal")
		}
		// Wait past the initial claim_until: stageCtx must stay live because
		// Heartbeat extended claim_until.
		waitPast := time.Until(initial) + 30*time.Millisecond
		if waitPast > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("stage context expired despite renewal: %w", ctx.Err())
			case <-time.After(waitPast):
			}
		}
		afterRenew, _ = ctx.Deadline()
		return ctx.Err()
	})}
	res, err := r.RunOnce(context.Background())
	if err != nil || res.StagesRun != 1 || !res.Parked {
		t.Fatalf("RunOnce renewed = %+v, %v; want StagesRun=1 Parked=true", res, err)
	}
	if !afterRenew.Equal(extended.UTC()) {
		t.Fatalf("renewed stage deadline = %v, want %v", afterRenew, extended.UTC())
	}
}

func TestRunOnceExpiresStageContextWhenHeartbeatsFail(t *testing.T) {
	t.Parallel()
	// Already-expired initial ClaimUntil cancels immediately with DeadlineExceeded.
	expiredRec := claimed("")
	expiredRec.ClaimUntil = time.Now().Add(-time.Second)
	rExpired := newRunner(&fakeStore{rec: expiredRec})
	rExpired.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		return ctx.Err()
	})}
	if _, err := rExpired.RunOnce(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("already-expired err = %v, want context.DeadlineExceeded", err)
	}

	// Failing heartbeats let the lease timer fire with context.DeadlineExceeded.
	rec := claimed("")
	rec.ClaimUntil = time.Now().Add(40 * time.Millisecond)
	store := &fakeStore{
		rec:         rec,
		heartbeatFn: func(int) error { return errors.New("transient pg error") },
	}
	r := newRunner(store)
	r.Config.HeartbeatInterval = 15 * time.Millisecond
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
			return errors.New("stage did not expire after failed heartbeats")
		}
	})}
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lapsed lease err = %v, want context.DeadlineExceeded", err)
	}
}

func TestRunOnceHeartbeatLeaseLostCancelsStage(t *testing.T) {
	t.Parallel()
	store := &fakeStore{rec: claimed(""), parkErr: pgretirement.ErrLeaseLost}
	store.heartbeatFn = func(int) error { return pgretirement.ErrLeaseLost }
	r := newRunner(store)
	stageSawCancel := make(chan struct{})
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		select {
		case <-ctx.Done():
			close(stageSawCancel)
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
			return errors.New("stage timed out waiting for lease-lost cancel")
		}
	})}
	type outcome struct {
		res runner.CycleResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := r.RunOnce(context.Background())
		done <- outcome{res: res, err: err}
	}()
	select {
	case <-stageSawCancel:
	case <-time.After(time.Second):
		t.Fatal("stage never observed the lease-lost cancellation")
	}
	select {
	case got := <-done:
		if got.err == nil || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("RunOnce err = %v, want the stage cancellation", got.err)
		}
		if got.res.Parked {
			t.Fatalf("RunOnce reported Parked=true after Park returned ErrLeaseLost: %+v", got.res)
		}
	case <-time.After(time.Second):
		t.Fatal("RunOnce did not return after lease loss (heartbeat goroutine leak or hang)")
	}
}

func TestRunOnceStageErrorParkOutcomes(t *testing.T) {
	t.Parallel()
	stageErr := errors.New("stage boom")
	parkErr := errors.New("park db boom")

	// Stage fails, Park succeeds -> Parked=true, wraps stageErr.
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	r.Stages = []runner.Stage{stageFunc(func(context.Context, *pgretirement.ClaimedRetirement) error { return stageErr })}
	res, err := r.RunOnce(context.Background())
	if !errors.Is(err, stageErr) || !res.Parked {
		t.Fatalf("stage error + park ok: res=%+v err=%v", res, err)
	}

	// Stage fails, Park fails with non-lease-lost error -> Parked=false, error includes both.
	store = &fakeStore{rec: claimed(""), parkErr: parkErr}
	r = newRunner(store)
	r.Stages = []runner.Stage{stageFunc(func(context.Context, *pgretirement.ClaimedRetirement) error { return stageErr })}
	res, err = r.RunOnce(context.Background())
	if !errors.Is(err, stageErr) || res.Parked {
		t.Fatalf("stage error + park error: res=%+v err=%v", res, err)
	}

	// Empty stages Park error returns wrapped error and Parked=false.
	store = &fakeStore{rec: claimed(""), parkErr: parkErr}
	res, err = newRunner(store).RunOnce(context.Background())
	if !errors.Is(err, parkErr) || res.Parked {
		t.Fatalf("empty stage park error: res=%+v err=%v", res, err)
	}

	// Non-mismatch CAS error propagates wrapped error without failing the row.
	casErr := errors.New("cas transient")
	store = &fakeStore{rec: claimed(""), casErr: casErr}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err = r.RunOnce(context.Background())
	if !errors.Is(err, casErr) || res.Failed {
		t.Fatalf("cas transient error: res=%+v err=%v", res, err)
	}

	// Plan mismatch where Fail returns ErrLeaseLost reports Failed=false.
	store = &fakeStore{rec: claimed("plan-old"), failErr: pgretirement.ErrLeaseLost}
	r = newRunner(store)
	r.PlanHash = "plan-a"
	res, err = r.RunOnce(context.Background())
	if err != nil || res.Failed {
		t.Fatalf("plan mismatch fail lost lease: res=%+v err=%v", res, err)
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

	// isContextDone treats Canceled, DeadlineExceeded, or a done ctx as a clean stop.
	for _, waitErr := range []error{context.Canceled, context.DeadlineExceeded} {
		r := newRunner(&fakeStore{})
		r.Wait = func(context.Context, time.Duration) error { return waitErr }
		if err := r.Run(context.Background()); err != nil {
			t.Fatalf("Run wait %v: %v", waitErr, err)
		}
	}
	doneCtx, doneCancel := context.WithCancel(context.Background())
	r2 := newRunner(&fakeStore{})
	r2.Wait = func(context.Context, time.Duration) error {
		doneCancel()
		return errors.New("wait interrupted")
	}
	if err := r2.Run(doneCtx); err != nil {
		t.Fatalf("Run wait with cancelled ctx: %v", err)
	}
}
