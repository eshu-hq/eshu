// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var errAmbiguousRetentionClaim = errors.New("claim committed then connection dropped")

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
	releaseErr     error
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
	err := m.releaseErr
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
	return err
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (m *leaseContextManager) leaseCalls() []leaseCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]leaseCall(nil), m.calls...)
}

func (m *leaseContextManager) snapshot() (claimDL []bool, claimExit []error, releases int, relErrs []error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claimDeadline, m.claimExitErrs, m.releases, m.releaseCtxErrs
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

func TestRetentionReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousRetentionClaim }}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, _, _, err := runner.acquirePartitionLease(context.Background())
	require.ErrorIs(t, err, errAmbiguousRetentionClaim)
	_, _, releases, _ := leases.snapshot()
	require.Equal(t, 1, releases, "granted-with-error claim needs a release (#12560)")
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestRetentionStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextManager{}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, _, _, err := runner.acquirePartitionLease(ctx)
	require.ErrorIs(t, err, context.Canceled)
	claimDL, _, releases, _ := leases.snapshot()
	require.Empty(t, claimDL, "the claim ignores cancellation, so none may start after shutdown (#12560)")
	require.Zero(t, releases)
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestRetentionClaimAndRenewalSurviveCancel cancels the parent context in
// the middle of the claim (call 1) and of the first renewal (call 2): both
// must outlive that cancellation on a bounded context (#12560).
func TestRetentionClaimAndRenewalSurviveCancel(t *testing.T) {
	t.Parallel()
	for _, call := range []int{1, 2} {
		ctx, cancel := context.WithCancel(context.Background())
		renewed := make(chan struct{})
		var once sync.Once
		cancelOnCall := cancelParentOnCall(cancel, call)
		leases := &leaseContextManager{claimFn: func(claimCtx context.Context, n int) (bool, error) {
			if n >= 2 {
				defer once.Do(func() { close(renewed) })
			}
			return cancelOnCall(claimCtx, n)
		}}
		runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: 40 * time.Millisecond}}
		passCtx, acquired, release, err := runner.acquirePartitionLease(ctx)
		require.NoError(t, err)
		require.True(t, acquired)
		if call == 2 {
			select {
			case <-renewed:
			case <-time.After(5 * time.Second):
				t.Fatal("renewal never ran")
			}
		}
		release()
		require.False(t, generationRetentionLeaseLost(passCtx), "cancel on call %d: a renewal outliving shutdown must not read as a lost lease", call)
		claimDL, claimExit, releases, relErrs := leases.snapshot()
		for i, exitErr := range claimExit {
			require.NoError(t, exitErr, "cancel on call %d: claim %d ctx must outlive the shutdown cancel", call, i)
			require.True(t, claimDL[i], "cancel on call %d: claim %d must be bounded", call, i)
		}
		require.Equal(t, 1, releases)
		require.NoError(t, relErrs[0])
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
		cancel()
	}
}

// TestRetentionRenewalBoundNeverExceedsClaimBound pins the shutdown bound:
// a non-cancellable renewal in flight at stop adds at most the claim bound,
// so shutdown waits at most 10s + 10s release, never 15s + 10s (#12560).
func TestRetentionRenewalBoundNeverExceedsClaimBound(t *testing.T) {
	t.Parallel()
	for _, ttl := range []time.Duration{time.Minute, defaultGenerationRetentionLeaseTTL, time.Hour} {
		got := generationRetentionLeaseRenewTimeout(ttl / 2)
		require.LessOrEqual(t, got, generationRetentionLeaseClaimTimeout, "ttl %s", ttl)
	}
	require.Equal(t, 10*time.Second, generationRetentionLeaseRenewTimeout(defaultGenerationRetentionLeaseTTL/2))
}

// TestRetentionHeartbeatStartsNoRenewalAfterStop pins the tick-plus-stop
// recheck. Each trial holds a renewal in flight, requests stop, then lets
// the renewal finish with a tick already pending (1ns interval), so both
// select cases are ready. select picks among ready cases at random, so
// without the recheck each trial renews after stop with probability 1/2;
// the correct code never does.
func TestRetentionHeartbeatStartsNoRenewalAfterStop(t *testing.T) {
	t.Parallel()
	const trials = 64
	for trial := range trials {
		ctx, cancel := context.WithCancel(context.Background())
		entered := make(chan struct{})
		gate := make(chan struct{})
		var stopped atomic.Bool
		var late atomic.Int32
		leases := &leaseContextManager{claimFn: func(_ context.Context, call int) (bool, error) {
			if stopped.Load() {
				late.Add(1)
				return true, nil
			}
			if call == 1 {
				close(entered)
				<-gate
			}
			return true, nil
		}}
		runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1"}}
		done := make(chan struct{})
		go runner.renewPartitionLeaseLoop(ctx, func(error) {}, done, 2*time.Nanosecond)
		<-entered
		stopped.Store(true)
		cancel()
		close(gate)
		<-done
		require.Zero(t, late.Load(), "trial %d: renewal started after stop (#12560)", trial)
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

// TestRetentionStopsHeartbeatBeforeRelease pins the heartbeat/release order
// (#12560). The renewal is held until the release runs or its own bounded
// context expires (TTL/4 = 200ms), so a release that does not wait for the
// heartbeat to stop is caught while the renewal is still held.
func TestRetentionStopsHeartbeatBeforeRelease(t *testing.T) {
	t.Parallel()
	renewalStarted := make(chan struct{})
	gate := make(chan struct{})
	var startOnce, gateOnce sync.Once
	var inFlight, releasedDuringRenewal atomic.Bool
	leases := &leaseContextManager{
		claimFn: func(ctx context.Context, call int) (bool, error) {
			if call == 1 {
				return true, nil
			}
			inFlight.Store(true)
			startOnce.Do(func() { close(renewalStarted) })
			select {
			case <-gate:
			case <-ctx.Done():
			}
			inFlight.Store(false)
			return true, nil
		},
		releaseFn: func() {
			if inFlight.Load() {
				releasedDuringRenewal.Store(true)
			}
			gateOnce.Do(func() { close(gate) })
		},
	}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: 800 * time.Millisecond}}
	_, acquired, release, err := runner.acquirePartitionLease(context.Background())
	require.NoError(t, err)
	require.True(t, acquired)
	<-renewalStarted
	release()
	require.False(t, releasedDuringRenewal.Load(), "release ran while a heartbeat renewal was in flight; the heartbeat must stop before the release")
	_, _, releases, _ := leases.snapshot()
	require.Equal(t, 1, releases)
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestRetentionReleaseIsIdempotent pins that calling the release closure
// returned by acquirePartitionLease more than once only releases the lease
// once (#12560).
func TestRetentionReleaseIsIdempotent(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, acquired, release, err := runner.acquirePartitionLease(context.Background())
	require.NoError(t, err)
	require.True(t, acquired)
	release()
	release()
	_, _, releases, _ := leases.snapshot()
	require.Equal(t, 1, releases, "calling release() twice must issue only one store release (#12560)")
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}
