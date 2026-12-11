// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

var errAmbiguousWorkerClaim = errors.New("claim committed then connection dropped")

type leaseContextRecorder struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releaseCtxErrs []error
	releaseDeadln  []bool
	releases       int
	claimFn        func(call int) (bool, error)
}

func (r *leaseContextRecorder) ClaimPartitionLease(ctx context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	r.mu.Lock()
	call := len(r.claimCtxErrs) + 1
	r.claimCtxErrs = append(r.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.claimDeadline = append(r.claimDeadline, ok)
	fn := r.claimFn
	r.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return true, nil
}

func (r *leaseContextRecorder) ReleasePartitionLease(ctx context.Context, _ string, _, _ int, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releases++
	r.releaseCtxErrs = append(r.releaseCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.releaseDeadln = append(r.releaseDeadln, ok)
	return nil
}

func (r *leaseContextRecorder) snapshot() (claimErrs []error, claimDL []bool, releases int, relErrs []error, relDL []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claimCtxErrs, r.claimDeadline, r.releases, r.releaseCtxErrs, r.releaseDeadln
}

func TestProcessPartitionOnceReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextRecorder{claimFn: func(int) (bool, error) { return true, errAmbiguousWorkerClaim }}
	cfg := PartitionProcessorConfig{Domain: string(reducercontract.DomainHandlesRoute), PartitionID: 0, PartitionCount: 1, LeaseOwner: "w-1", LeaseTTL: time.Minute, BatchLimit: 10}
	_, err := ProcessPartitionOnce(context.Background(), time.Now().UTC(), cfg, leases, &fakeSharedIntentReader{}, &fakeEdgeWriter{}, acceptedGenerationFixed("gen-1", true), nil, nil, nil, nil, nil, nil, nil)
	if !errors.Is(err, errAmbiguousWorkerClaim) {
		t.Fatalf("ProcessPartitionOnce() error = %v, want claim error", err)
	}
	_, _, releases, relErrs, _ := leases.snapshot()
	if releases != 1 {
		t.Fatalf("releases = %d, want 1: a claim can return granted=true with an error, so every claim error needs a release (#12560)", releases)
	}
	if relErrs[0] != nil {
		t.Fatalf("release ctx err = %v, want live context", relErrs[0])
	}
}

func TestProcessPartitionOnceClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextRecorder{claimFn: func(call int) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	cfg := PartitionProcessorConfig{Domain: string(reducercontract.DomainHandlesRoute), PartitionID: 0, PartitionCount: 1, LeaseOwner: "w-1", LeaseTTL: time.Minute, BatchLimit: 10}
	_, _ = ProcessPartitionOnce(ctx, time.Now().UTC(), cfg, leases, &fakeSharedIntentReader{}, &fakeEdgeWriter{}, acceptedGenerationFixed("gen-1", true), nil, nil, nil, nil, nil, nil, nil)
	claimErrs, claimDL, releases, relErrs, relDL := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil {
		t.Fatalf("claim ctx errs = %v, want first claim on a live context after shutdown cancel (#12560)", claimErrs)
	}
	if !claimDL[0] {
		t.Fatal("claim ctx has no deadline, want the 10s claim bound")
	}
	if releases != 1 || relErrs[0] != nil || !relDL[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded release on a live context", releases, relErrs, relDL)
	}
}

func TestSharedProjectionHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	renewed := make(chan struct{}, 1)
	leases := &leaseContextRecorder{claimFn: func(call int) (bool, error) {
		if call >= 2 {
			select {
			case renewed <- struct{}{}:
			default:
			}
		}
		return true, nil
	}}
	cfg := PartitionProcessorConfig{Domain: string(reducercontract.DomainHandlesRoute), PartitionID: 0, PartitionCount: 1, LeaseOwner: "w-1", LeaseTTL: 40 * time.Millisecond}
	// First claim is the cycle claim; heartbeat renewals follow.
	if _, err := leases.ClaimPartitionLease(ctx, cfg.Domain, 0, 1, "w-1", cfg.LeaseTTL); err != nil {
		t.Fatalf("seed claim: %v", err)
	}
	_, stop := startSharedProjectionLeaseHeartbeat(ctx, cfg, leases, nil, nil)
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	cancel()
	_ = stop()
	claimErrs, claimDL, _, _, _ := leases.snapshot()
	for i := 1; i < len(claimErrs); i++ {
		if claimErrs[i] != nil {
			t.Fatalf("renewal %d ctx err = %v, want live bounded context", i, claimErrs[i])
		}
		if !claimDL[i] {
			t.Fatalf("renewal %d has no deadline, want bounded claim context", i)
		}
	}
}
