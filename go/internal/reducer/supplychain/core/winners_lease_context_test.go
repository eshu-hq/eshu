// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var errAmbiguousWinnersClaim = errors.New("claim committed then connection dropped")

type leaseContextManager struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releases       int
	releaseCtxErrs []error
	releaseDeadln  []bool
	claimFn        func(call int, domain string) (bool, error)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, domain string, _, _ int, _ string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	call := len(m.claimCtxErrs) + 1
	m.claimCtxErrs = append(m.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.claimDeadline = append(m.claimDeadline, ok)
	fn := m.claimFn
	m.mu.Unlock()
	if fn != nil {
		return fn(call, domain)
	}
	return true, nil
}

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, _ string, _, _ int, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releases++
	m.releaseCtxErrs = append(m.releaseCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.releaseDeadln = append(m.releaseDeadln, ok)
	return nil
}

func TestWinnersReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(int, string) (bool, error) { return true, errAmbiguousWinnersClaim }}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousWinnersClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
}

func TestWinnersClaimAndReleaseSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: func(call int, _ string) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	_, _ = m.RunOnce(ctx)
	if len(leases.claimCtxErrs) == 0 || leases.claimCtxErrs[0] != nil || !leases.claimDeadline[0] {
		t.Fatalf("claim ctx errs=%v deadlines=%v, want first claim live and bounded", leases.claimCtxErrs, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErrs[0] != nil || !leases.releaseDeadln[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded live release", leases.releases, leases.releaseCtxErrs, leases.releaseDeadln)
	}
}

func TestWinnersShardedAndAuditClaimsSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: func(call int, _ string) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	sharded := &shardedMaintainerFakeRebuilder{}
	_, _ = m.runShardedKeyedTick(ctx, sharded, 1, 2)
	if len(leases.claimCtxErrs) == 0 || leases.claimCtxErrs[0] != nil || !leases.claimDeadline[0] {
		t.Fatalf("sharded claim ctx errs=%v deadlines=%v, want live bounded", leases.claimCtxErrs, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErrs[0] != nil {
		t.Fatalf("sharded releases=%d relErrs=%v, want one live release", leases.releases, leases.releaseCtxErrs)
	}
}
