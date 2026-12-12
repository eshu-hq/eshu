// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	pgrollup "github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
)

var errAmbiguousRollupClaim = errors.New("claim committed then connection dropped")

// leaseContextManager records, per claim, the claim context's error on
// entry, whether it has a deadline, and its error after claimFn returns.
// claimFn may cancel the caller's parent context mid-claim, so the exit
// error shows whether the claim context survives that cancellation
// (#12560).
type leaseContextManager struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	claimExitErrs  []error
	releases       int
	releaseCtxErrs []error
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int) (bool, error)
	releaseFn      func()
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	m.calls = append(m.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(m.claimCtxErrs) + 1
	m.claimCtxErrs = append(m.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.claimDeadline = append(m.claimDeadline, ok)
	fn := m.claimFn
	m.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call)
	}
	m.mu.Lock()
	m.claimExitErrs = append(m.claimExitErrs, ctx.Err())
	m.mu.Unlock()
	return granted, err
}

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	m.mu.Lock()
	m.calls = append(m.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	m.releases++
	m.releaseCtxErrs = append(m.releaseCtxErrs, ctx.Err())
	fn := m.releaseFn
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (m *leaseContextManager) leaseCalls() []leaseCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]leaseCall(nil), m.calls...)
}

func (m *leaseContextManager) snapshot() (claimErrs []error, claimDL []bool, claimExit []error, releases int, relErrs []error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claimCtxErrs, m.claimDeadline, m.claimExitErrs, m.releases, m.releaseCtxErrs
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state.
func cancelParentOnCall(cancel context.CancelFunc, call int) func(context.Context, int) (bool, error) {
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

func leaseContextMaintainer(store Store, leases *leaseContextManager) Maintainer {
	if store == nil {
		store = &fakeRollupStore{state: pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true}}
	}
	return Maintainer{Store: store, LeaseManager: leases, LeaseOwner: "o-1"}
}

func TestRollupReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousRollupClaim }}
	_, err := leaseContextMaintainer(nil, leases).RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousRollupClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestRollupClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: cancelParentOnCall(cancel, 1)}
	_, _ = leaseContextMaintainer(nil, leases).RunOnce(ctx)
	claimErrs, claimDL, claimExit, releases, relErrs := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || claimExit[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx entry errs=%v exit errs=%v deadlines=%v, want the first claim bounded and outliving the shutdown cancel (#12560)", claimErrs, claimExit, claimDL)
	}
	if releases != 1 || relErrs[0] != nil {
		t.Fatalf("releases=%d relErrs=%v, want one live release", releases, relErrs)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestRollupStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextManager{}
	_, err := leaseContextMaintainer(nil, leases).RunOnce(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled", err)
	}
	if claimErrs, _, _, releases, _ := leases.snapshot(); len(claimErrs) != 0 || releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0 (#12560)", len(claimErrs), releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestRollupHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	workCtx, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	renewed := make(chan struct{})
	var once sync.Once
	cancelOnRenewal := cancelParentOnCall(cancelWork, 1)
	leases := &leaseContextManager{claimFn: func(ctx context.Context, call int) (bool, error) {
		defer once.Do(func() { close(renewed) })
		return cancelOnRenewal(ctx, call)
	}}
	stop := leaseContextMaintainer(nil, leases).startLeaseHeartbeat(workCtx, cancelWork, "o-1", 30*time.Millisecond)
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
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestRollupHeartbeatStartsNoRenewalAfterStop pins the tick-plus-stop
// recheck: each trial starts the heartbeat with its stop already requested
// and a tick already pending, so both select cases are ready. select picks
// among ready cases at random, so without the recheck each trial renews
// after stop with probability 1/2; the correct code never does.
func TestRollupHeartbeatStartsNoRenewalAfterStop(t *testing.T) {
	t.Parallel()
	const trials = 64
	for trial := range trials {
		workCtx, cancelWork := context.WithCancel(context.Background())
		cancelWork()
		ticks := make(chan time.Time, 1)
		ticks <- time.Time{}
		leases := &leaseContextManager{}
		m := leaseContextMaintainer(nil, leases)
		m.heartbeatTicks = ticks
		m.startLeaseHeartbeat(workCtx, cancelWork, "o-1", time.Minute)()
		if claimErrs, _, _, _, _ := leases.snapshot(); len(claimErrs) != 0 {
			t.Fatalf("trial %d: %d renewal(s) started after stop, want 0 (#12560)", trial, len(claimErrs))
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

// renewalGatedRollupStore holds EnsureState until a heartbeat renewal is
// in flight.
type renewalGatedRollupStore struct {
	*fakeRollupStore
	renewalStarted <-chan struct{}
}

func (s renewalGatedRollupStore) EnsureState(ctx context.Context) (pgrollup.State, error) {
	<-s.renewalStarted
	return s.fakeRollupStore.EnsureState(ctx)
}

// TestRollupStopsHeartbeatBeforeRelease pins the heartbeat/release order
// (#12560). The renewal is held until the release runs or its own bounded
// context expires (the 300ms TTL bound), so a release that does not wait
// for the heartbeat to stop is caught while the renewal is still held.
func TestRollupStopsHeartbeatBeforeRelease(t *testing.T) {
	t.Parallel()
	renewalStarted := make(chan struct{})
	gate := make(chan struct{})
	var startOnce, gateOnce sync.Once
	var mu sync.Mutex
	inFlight, releasedDuringRenewal := false, false
	leases := &leaseContextManager{
		claimFn: func(ctx context.Context, call int) (bool, error) {
			if call == 1 {
				return true, nil
			}
			mu.Lock()
			inFlight = true
			mu.Unlock()
			startOnce.Do(func() { close(renewalStarted) })
			select {
			case <-gate:
			case <-ctx.Done():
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
	base := &fakeRollupStore{state: pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true}}
	m := leaseContextMaintainer(renewalGatedRollupStore{fakeRollupStore: base, renewalStarted: renewalStarted}, leases)
	m.LeaseTTL = 300 * time.Millisecond
	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if releasedDuringRenewal {
		t.Fatal("release ran while a heartbeat renewal was in flight; the heartbeat must stop before the release (#12560)")
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}
