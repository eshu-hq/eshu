// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var errAmbiguousEvidenceClaim = errors.New("claim committed then connection dropped")

type leaseContextManager struct {
	mu            sync.Mutex
	claimCtxErr   error
	claimDeadline bool
	releases      int
	releaseCtxErr error
	releaseDeadln bool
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
	_, m.releaseDeadln = ctx.Deadline()
	return nil
}

func TestEvidenceReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func() (bool, error) { return true, errAmbiguousEvidenceClaim }}
	m := Maintainer{Rebuilder: &fakeCollectorEvidenceRebuilder{}, LeaseManager: leases}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousEvidenceClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
}

func TestEvidenceClaimAndReleaseSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: func() (bool, error) { cancel(); return true, nil }}
	m := Maintainer{Rebuilder: &fakeCollectorEvidenceRebuilder{}, LeaseManager: leases}
	_, _ = m.RunOnce(ctx)
	if leases.claimCtxErr != nil || !leases.claimDeadline {
		t.Fatalf("claim ctx err=%v deadline=%v, want live bounded", leases.claimCtxErr, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErr != nil || !leases.releaseDeadln {
		t.Fatalf("releases=%d releaseCtxErr=%v deadline=%v, want one bounded live release", leases.releases, leases.releaseCtxErr, leases.releaseDeadln)
	}
}
