// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var errAmbiguousCleanupClaim = errors.New("claim committed then connection dropped")

type leaseContextManager struct {
	mu            sync.Mutex
	claimCtxErr   error
	claimDeadline bool
	releases      int
	releaseCtxErr error
	claimExitErr  error
	claimFn       func(ctx context.Context) (bool, error)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	m.claimCtxErr = ctx.Err()
	_, m.claimDeadline = ctx.Deadline()
	fn := m.claimFn
	m.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx)
	}
	m.mu.Lock()
	m.claimExitErr = ctx.Err()
	m.mu.Unlock()
	return granted, err
}

// cancelParentThenObserve cancels the caller's parent context mid-claim,
// then reports the claim context's own state: a claim context that
// inherits cancellation fails, one that survives it is granted (#12560).
func cancelParentThenObserve(cancel context.CancelFunc) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		cancel()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, nil
	}
}

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, _ string, _, _ int, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releases++
	m.releaseCtxErr = ctx.Err()
	return nil
}

func leaseContextRunner(leases *leaseContextManager) *Runner {
	return &Runner{
		CurrentGenerations: &fakeCodeValueFlowCurrentGenerationReader{},
		TaintEvidence:      &recordingCodeValueFlowTaintSweeper{},
		InterprocEvidence:  &recordingCodeValueFlowInterprocSweeper{},
		LeaseManager:       leases,
		Config:             RunnerConfig{LeaseOwner: "o-1", LeaseTTL: time.Minute},
	}
}

func TestCleanupReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(context.Context) (bool, error) { return true, errAmbiguousCleanupClaim }}
	_, err := leaseContextRunner(leases).RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousCleanupClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
}

func TestCleanupClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: cancelParentThenObserve(cancel)}
	_, _ = leaseContextRunner(leases).RunOnce(ctx)
	if leases.claimCtxErr != nil || leases.claimExitErr != nil || !leases.claimDeadline {
		t.Fatalf("claim ctx entry err=%v exit err=%v deadline=%v, want a bounded claim that outlives the shutdown cancel (#12560)", leases.claimCtxErr, leases.claimExitErr, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErr != nil {
		t.Fatalf("releases=%d releaseCtxErr=%v, want one live release", leases.releases, leases.releaseCtxErr)
	}
}

func TestCleanupStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	claims := 0
	leases := &leaseContextManager{claimFn: func(context.Context) (bool, error) { claims++; return true, nil }}
	if _, err := leaseContextRunner(leases).RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled", err)
	}
	if claims != 0 || leases.releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0: the claim ignores cancellation, so none may start (#12560)", claims, leases.releases)
	}
}
