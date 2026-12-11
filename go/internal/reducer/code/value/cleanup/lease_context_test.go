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
	claimFn       func() (bool, error)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	m.claimCtxErr = ctx.Err()
	_, m.claimDeadline = ctx.Deadline()
	fn := m.claimFn
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return true, nil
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
	leases := &leaseContextManager{claimFn: func() (bool, error) { return true, errAmbiguousCleanupClaim }}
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
	leases := &leaseContextManager{claimFn: func() (bool, error) { cancel(); return true, nil }}
	_, _ = leaseContextRunner(leases).RunOnce(ctx)
	if leases.claimCtxErr != nil || !leases.claimDeadline {
		t.Fatalf("claim ctx err=%v deadline=%v, want live bounded", leases.claimCtxErr, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErr != nil {
		t.Fatalf("releases=%d releaseCtxErr=%v, want one live release", leases.releases, leases.releaseCtxErr)
	}
}
