// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var errAmbiguousBackstopClaim = errors.New("claim committed then connection dropped")

type leaseContextStore struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releaseCtxErrs []error
	releases       int
	claimFn        func(call int) (bool, error)
}

func (s *leaseContextStore) ClaimPartitionLease(ctx context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	call := len(s.claimCtxErrs) + 1
	s.claimCtxErrs = append(s.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	s.claimDeadline = append(s.claimDeadline, ok)
	fn := s.claimFn
	s.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return true, nil
}

func (s *leaseContextStore) ReleasePartitionLease(ctx context.Context, _ string, _, _ int, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases++
	s.releaseCtxErrs = append(s.releaseCtxErrs, ctx.Err())
	return nil
}

func (s *leaseContextStore) snapshot() (claimErrs []error, claimDL []bool, releases int, relErrs []error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimCtxErrs, s.claimDeadline, s.releases, s.releaseCtxErrs
}

func TestBackstopReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextStore{claimFn: func(int) (bool, error) { return true, errAmbiguousBackstopClaim }}
	runner := &Runner{Store: &fakeBackstopStore{}, LeaseStore: leases, Config: Config{Owner: "o-1", ShardCount: 1, Workers: 1, LeaseTTL: time.Minute}}
	err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 0)
	if !errors.Is(err, errAmbiguousBackstopClaim) {
		t.Fatalf("runShard() error = %v, want claim error", err)
	}
	_, _, releases, _ := leases.snapshot()
	if releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", releases)
	}
}

func TestBackstopClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextStore{claimFn: func(call int) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	runner := &Runner{Store: &fakeBackstopStore{}, LeaseStore: leases, Config: Config{Owner: "o-1", ShardCount: 1, Workers: 1, LeaseTTL: time.Minute}}
	_ = runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{}, 0)
	claimErrs, claimDL, releases, relErrs := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx errs=%v deadlines=%v, want first claim live and bounded", claimErrs, claimDL)
	}
	if releases != 1 || relErrs[0] != nil {
		t.Fatalf("releases=%d relErrs=%v, want one live release", releases, relErrs)
	}
}
