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

type leaseContextManager struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releases       int
	releaseCtxErrs []error
	claimFn        func(call int) (bool, error)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	call := len(m.claimCtxErrs) + 1
	m.claimCtxErrs = append(m.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.claimDeadline = append(m.claimDeadline, ok)
	fn := m.claimFn
	m.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return true, nil
}

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, _ string, _, _ int, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releases++
	m.releaseCtxErrs = append(m.releaseCtxErrs, ctx.Err())
	return nil
}

func TestRollupReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(int) (bool, error) { return true, errAmbiguousRollupClaim }}
	m := Maintainer{Store: &fakeRollupStore{state: pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true}}, LeaseManager: leases, LeaseOwner: "o-1"}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousRollupClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
}

func TestRollupClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: func(call int) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	m := Maintainer{Store: &fakeRollupStore{state: pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true}}, LeaseManager: leases, LeaseOwner: "o-1"}
	_, _ = m.RunOnce(ctx)
	if len(leases.claimCtxErrs) == 0 || leases.claimCtxErrs[0] != nil || !leases.claimDeadline[0] {
		t.Fatalf("claim ctx errs=%v deadlines=%v, want first claim live and bounded", leases.claimCtxErrs, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErrs[0] != nil {
		t.Fatalf("releases=%d relErrs=%v, want one live release", leases.releases, leases.releaseCtxErrs)
	}
}
