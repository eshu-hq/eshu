// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

var errAmbiguousCodeCallClaim = errors.New("claim committed then connection dropped")

type leaseContextRecorder struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releaseCtxErrs []error
	releaseDeadln  []bool
	claimExitErrs  []error
	releases       int
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int) (bool, error)
	releaseFn      func()
}

func (r *leaseContextRecorder) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	r.mu.Lock()
	r.calls = append(r.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(r.claimCtxErrs) + 1
	r.claimCtxErrs = append(r.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.claimDeadline = append(r.claimDeadline, ok)
	fn := r.claimFn
	r.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call)
	}
	r.mu.Lock()
	r.claimExitErrs = append(r.claimExitErrs, ctx.Err())
	r.mu.Unlock()
	return granted, err
}

func (r *leaseContextRecorder) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	r.mu.Lock()
	r.calls = append(r.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	r.releases++
	r.releaseCtxErrs = append(r.releaseCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.releaseDeadln = append(r.releaseDeadln, ok)
	fn := r.releaseFn
	r.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (r *leaseContextRecorder) leaseCalls() []leaseCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]leaseCall(nil), r.calls...)
}

func (r *leaseContextRecorder) exitErrs() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.claimExitErrs...)
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state: a claim
// context that inherits cancellation fails, one that survives it is
// granted (#12560).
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

func (r *leaseContextRecorder) snapshot() (claimErrs []error, claimDL []bool, releases int, relErrs []error, relDL []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claimCtxErrs, r.claimDeadline, r.releases, r.releaseCtxErrs, r.releaseDeadln
}

func leaseContextRunner(leases *leaseContextRecorder) Runner {
	return Runner{
		IntentReader: &fakeCodeCallIntentStore{},
		LeaseManager: leases,
		EdgeWriter:   &recordingCodeCallProjectionEdgeWriter{},
		AcceptedGen:  acceptedGenerationFixed("gen-1", true),
		Config:       RunnerConfig{LeaseTTL: 30 * time.Second, BatchLimit: 10, PartitionCount: 2, Workers: 1},
	}
}

func TestCodeCallReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousCodeCallClaim }}
	runner := leaseContextRunner(leases)
	_, err := runner.processPartitionOnce(context.Background(), time.Now().UTC(), 1, 2, "")
	if !errors.Is(err, errAmbiguousCodeCallClaim) {
		t.Fatalf("processPartitionOnce() error = %v, want claim error", err)
	}
	_, _, releases, relErrs, _ := leases.snapshot()
	if releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", releases)
	}
	if relErrs[0] != nil {
		t.Fatalf("release ctx err = %v, want live", relErrs[0])
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestCodeCallClaimAndReleaseSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextRecorder{claimFn: cancelParentOnCall(cancel, 1)}
	runner := leaseContextRunner(leases)
	result, _ := runner.processPartitionOnce(ctx, time.Now().UTC(), 1, 2, "")
	claimErrs, claimDL, releases, relErrs, relDL := leases.snapshot()
	claimExit := leases.exitErrs()
	if len(claimErrs) == 0 || claimErrs[0] != nil || claimExit[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx entry errs=%v exit errs=%v deadlines=%v, want the first claim bounded and outliving the shutdown cancel (#12560)", claimErrs, claimExit, claimDL)
	}
	if !result.LeaseAcquired {
		t.Fatal("LeaseAcquired = false, want the claim granted despite the shutdown cancel")
	}
	if releases != 1 || relErrs[0] != nil || !relDL[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded live release", releases, relErrs, relDL)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestCodeCallStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextRecorder{}
	runner := leaseContextRunner(leases)
	_, err := runner.processPartitionOnce(ctx, time.Now().UTC(), 1, 2, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("processPartitionOnce() error = %v, want context.Canceled", err)
	}
	claimErrs, _, releases, _, _ := leases.snapshot()
	if len(claimErrs) != 0 || releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0: the claim ignores cancellation, so none may start (#12560)", len(claimErrs), releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestCodeCallHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	renewed := make(chan struct{})
	var once sync.Once
	cancelOnRenewal := cancelParentOnCall(cancel, 1)
	leases := &leaseContextRecorder{claimFn: func(claimCtx context.Context, call int) (bool, error) {
		defer once.Do(func() { close(renewed) })
		return cancelOnRenewal(claimCtx, call)
	}}
	runner := leaseContextRunner(leases)
	runner.Config.LeaseTTL = 40 * time.Millisecond
	_, stop := runner.startLeaseHeartbeat(ctx, 1, 2)
	select {
	case <-renewed:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	if err := stop(); err != nil {
		t.Fatalf("stop() = %v, want nil: the renewal in flight at shutdown must complete, not fail", err)
	}
	claimErrs, claimDL, _, _, _ := leases.snapshot()
	claimExit := leases.exitErrs()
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

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
}

// TestCodeCallHeartbeatDropsRenewalErrorAfterStop holds a renewal in flight,
// stops the heartbeat, then fails the renewal. The cycle has finished and
// its owner-scoped release follows, so the late failure must not surface
// as an ERROR log or a stop() error.
func TestCodeCallHeartbeatDropsRenewalErrorAfterStop(t *testing.T) {
	t.Parallel()
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return false, context.DeadlineExceeded
	}}
	var logs bytes.Buffer
	runner := leaseContextRunner(leases)
	runner.Config.LeaseTTL = 2 * time.Millisecond
	runner.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	hbCtx, stop := runner.startLeaseHeartbeat(context.Background(), 1, 2)
	waitClosed(t, started, "heartbeat renewal never started")
	stopErr := make(chan error, 1)
	go func() { stopErr <- stop() }()
	waitClosed(t, hbCtx.Done(), "stop() did not cancel the heartbeat context")
	close(gate)
	select {
	case err := <-stopErr:
		if err != nil {
			t.Fatalf("stop() = %v, want nil: a renewal that fails after stop belongs to a finished cycle", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return")
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want no ERROR for a renewal that failed after stop", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestCodeCallHeartbeatReportsRenewalErrorBeforeStop is the positive pair:
// a renewal that fails while the cycle is still running is reported.
func TestCodeCallHeartbeatReportsRenewalErrorBeforeStop(t *testing.T) {
	t.Parallel()
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		return false, context.DeadlineExceeded
	}}
	var logs bytes.Buffer
	runner := leaseContextRunner(leases)
	runner.Config.LeaseTTL = 2 * time.Millisecond
	runner.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	hbCtx, stop := runner.startLeaseHeartbeat(context.Background(), 1, 2)
	waitClosed(t, hbCtx.Done(), "a failed renewal did not cancel the heartbeat context")
	if err := stop(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stop() = %v, want the renewal's DeadlineExceeded", err)
	}
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want an ERROR for the failed renewal", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestCodeCallHeartbeatReportsRefusalAfterStop holds a renewal in flight,
// stops the heartbeat, then refuses the renewal. A refusal means another
// owner holds the lease, and stop waits for the renewal before the release
// runs, so this owner's release cannot cause it: the refusal must reach
// stop() and the ERROR log even after stop (#12560).
func TestCodeCallHeartbeatReportsRefusalAfterStop(t *testing.T) {
	t.Parallel()
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return false, nil
	}}
	var logs bytes.Buffer
	runner := leaseContextRunner(leases)
	runner.Config.LeaseTTL = 2 * time.Millisecond
	runner.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	hbCtx, stop := runner.startLeaseHeartbeat(context.Background(), 1, 2)
	waitClosed(t, started, "heartbeat renewal never started")
	stopErr := make(chan error, 1)
	go func() { stopErr <- stop() }()
	waitClosed(t, hbCtx.Done(), "stop() did not cancel the heartbeat context")
	close(gate)
	select {
	case err := <-stopErr:
		if !errors.Is(err, errCodeCallLeaseHeartbeatRejected) {
			t.Fatalf("stop() = %v, want the heartbeat rejection: a refused renewal proves the lease was lost", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return")
	}
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want an ERROR for a renewal refused after stop", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}
