// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

var errAmbiguousBackstopClaim = errors.New("claim committed then connection dropped")

// leaseContextStore records, per claim, the claim context's error on
// entry, whether it has a deadline, and its error after claimFn returns.
// claimFn may cancel the caller's parent context mid-claim, so the exit
// error shows whether the claim context survives that cancellation
// (#12560).
type leaseContextStore struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	claimExitErrs  []error
	releaseCtxErrs []error
	releases       int
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int) (bool, error)
	releaseFn      func()
}

func (s *leaseContextStore) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	s.calls = append(s.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(s.claimCtxErrs) + 1
	s.claimCtxErrs = append(s.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	s.claimDeadline = append(s.claimDeadline, ok)
	fn := s.claimFn
	s.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call)
	}
	s.mu.Lock()
	s.claimExitErrs = append(s.claimExitErrs, ctx.Err())
	s.mu.Unlock()
	return granted, err
}

func (s *leaseContextStore) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	s.mu.Lock()
	s.calls = append(s.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	s.releases++
	s.releaseCtxErrs = append(s.releaseCtxErrs, ctx.Err())
	fn := s.releaseFn
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (s *leaseContextStore) leaseCalls() []leaseCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]leaseCall(nil), s.calls...)
}

func (s *leaseContextStore) snapshot() (claimErrs []error, claimDL []bool, claimExit []error, releases int, relErrs []error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimCtxErrs, s.claimDeadline, s.claimExitErrs, s.releases, s.releaseCtxErrs
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state.
func cancelParentOnCall(cancel func(), call int) func(context.Context, int) (bool, error) {
	return func(ctx context.Context, n int) (bool, error) {
		if n == call {
			cancel()
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, nil
	}
}

func leaseContextRunner(store *fakeBackstopStore, leases *leaseContextStore, ttl time.Duration) *Runner {
	if store == nil {
		store = &fakeBackstopStore{}
	}
	return &Runner{Store: store, LeaseStore: leases, Config: Config{Owner: "o-1", ShardCount: 2, Workers: 1, LeaseTTL: ttl}}
}

func TestBackstopReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextStore{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousBackstopClaim }}
	runner := leaseContextRunner(nil, leases, time.Minute)
	err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1)
	if !errors.Is(err, errAmbiguousBackstopClaim) {
		t.Fatalf("runShard() error = %v, want claim error", err)
	}
	if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextStore{claimFn: cancelParentOnCall(cancel, 1)}
	runner := leaseContextRunner(nil, leases, time.Minute)
	_ = runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{}, 1)
	claimErrs, claimDL, claimExit, releases, relErrs := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || claimExit[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx entry errs=%v exit errs=%v deadlines=%v, want the first claim bounded and outliving the shutdown cancel (#12560)", claimErrs, claimExit, claimDL)
	}
	if releases != 1 || relErrs[0] != nil {
		t.Fatalf("releases=%d relErrs=%v, want one live release", releases, relErrs)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextStore{}
	runner := leaseContextRunner(nil, leases, time.Minute)
	err := runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{}, 1)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "claim shard lease") {
		t.Fatalf("runShard() error = %v, want context.Canceled wrapped as a claim shard lease error", err)
	}
	if claimErrs, _, _, releases, _ := leases.snapshot(); len(claimErrs) != 0 || releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0 (#12560)", len(claimErrs), releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	workCtx, cancelWork := context.WithCancelCause(context.Background())
	defer cancelWork(nil)
	renewed := make(chan struct{})
	var once sync.Once
	cancelOnRenewal := cancelParentOnCall(func() { cancelWork(nil) }, 1)
	leases := &leaseContextStore{claimFn: func(ctx context.Context, call int) (bool, error) {
		defer once.Do(func() { close(renewed) })
		return cancelOnRenewal(ctx, call)
	}}
	runner := leaseContextRunner(nil, leases, 20*time.Millisecond)
	stop := runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)
	select {
	case <-renewed:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	stop()
	claimErrs, claimDL, claimExit, _, _ := leases.snapshot()
	if len(claimErrs) == 0 {
		t.Fatal("no renewal recorded")
	}
	for i := range claimErrs {
		if claimExit[i] != nil || !claimDL[i] {
			t.Fatalf("renewal %d ctx exit err=%v deadline=%v, want a bounded context that outlives the shutdown cancel (#12560)", i, claimExit[i], claimDL[i])
		}
	}
	if cause := context.Cause(workCtx); errors.Is(cause, ErrLeaseLost) {
		t.Fatalf("work cause = %v, want no lease loss from a renewal that outlived the shutdown cancel", cause)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestBackstopHeartbeatStartsNoRenewalAfterStop pins the tick-plus-stop
// recheck: each trial starts the heartbeat with its stop already requested
// and a tick already pending, so both select cases are ready. select picks
// among ready cases at random, so without the recheck each trial renews
// after stop with probability 1/2; the correct code never does.
func TestBackstopHeartbeatStartsNoRenewalAfterStop(t *testing.T) {
	t.Parallel()
	const trials = 64
	for trial := range trials {
		workCtx, cancelWork := context.WithCancelCause(context.Background())
		cancelWork(nil)
		ticks := make(chan time.Time, 1)
		ticks <- time.Time{}
		leases := &leaseContextStore{}
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.heartbeatTicks = ticks
		runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)()
		if claimErrs, _, _, _, _ := leases.snapshot(); len(claimErrs) != 0 {
			t.Fatalf("trial %d: %d renewal(s) started after stop, want 0 (#12560)", trial, len(claimErrs))
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

// TestBackstopStopsHeartbeatBeforeRelease pins the heartbeat/release order
// (#12560). Every normal return stops the heartbeat itself, so the
// deferred stop-then-release order matters when the shard work panics:
// the store waits for a renewal to be in flight and then panics. The
// renewal is held until the release runs or 300ms pass, so a release that
// does not wait for the heartbeat to stop lands within that window.
func TestBackstopStopsHeartbeatBeforeRelease(t *testing.T) {
	t.Parallel()
	for _, panics := range []bool{false, true} {
		assertBackstopHeartbeatStopsBeforeRelease(t, panics)
	}
}

func assertBackstopHeartbeatStopsBeforeRelease(t *testing.T, panics bool) {
	t.Helper()
	renewalStarted := make(chan struct{})
	gate := make(chan struct{})
	var startOnce, gateOnce sync.Once
	var mu sync.Mutex
	inFlight, releasedDuringRenewal := false, false
	leases := &leaseContextStore{
		claimFn: func(_ context.Context, call int) (bool, error) {
			if call == 1 {
				return true, nil
			}
			mu.Lock()
			inFlight = true
			mu.Unlock()
			startOnce.Do(func() { close(renewalStarted) })
			select {
			case <-gate:
			case <-time.After(300 * time.Millisecond):
			}
			mu.Lock()
			inFlight = false
			mu.Unlock()
			return true, nil
		},
		releaseFn: func() {
			mu.Lock()
			releasedDuringRenewal = releasedDuringRenewal || inFlight
			mu.Unlock()
			gateOnce.Do(func() { close(gate) })
		},
	}
	store := &fakeBackstopStore{onLoadStart: func(context.Context) {
		<-renewalStarted
		if panics {
			panic("shard store panicked")
		}
	}}
	runner := leaseContextRunner(store, leases, 2*time.Millisecond)
	func() {
		defer func() {
			if r := recover(); r != nil && !panics {
				t.Fatalf("unexpected panic: %v", r)
			}
		}()
		_ = runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1)
	}()
	mu.Lock()
	defer mu.Unlock()
	if releasedDuringRenewal {
		t.Fatalf("panics=%v: release ran while a heartbeat renewal was in flight; the heartbeat must stop before the release (#12560)", panics)
	}
	if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("panics=%v: releases = %d, want 1", panics, releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}
