// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var errAmbiguousRetentionClaim = errors.New("claim committed then connection dropped")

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

func TestRetentionReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(int) (bool, error) { return true, errAmbiguousRetentionClaim }}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, _, _, err := runner.acquirePartitionLease(context.Background())
	require.ErrorIs(t, err, errAmbiguousRetentionClaim)
	require.Equal(t, 1, leases.releases, "granted-with-error claim needs a release (#12560)")
}

func TestRetentionClaimAndRenewalSurviveCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	renewed := make(chan struct{}, 1)
	leases := &leaseContextManager{claimFn: func(call int) (bool, error) {
		if call >= 2 {
			select {
			case renewed <- struct{}{}:
			default:
			}
		}
		return true, nil
	}}
	runner := &Runner{LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: 40 * time.Millisecond}}
	_, acquired, release, err := runner.acquirePartitionLease(ctx)
	require.NoError(t, err)
	require.True(t, acquired)
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("renewal never ran")
	}
	release()
	require.NotEmpty(t, leases.claimCtxErrs)
	for i, ctxErr := range leases.claimCtxErrs {
		require.NoError(t, ctxErr, "claim %d ctx must be live", i)
		require.True(t, leases.claimDeadline[i], "claim %d must be bounded", i)
	}
	require.Equal(t, 1, leases.releases)
	require.NoError(t, leases.releaseCtxErrs[0])
}
