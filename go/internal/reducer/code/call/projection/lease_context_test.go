// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"context"
	"errors"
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

func leaseContextRunner(leases *leaseContextRecorder) Runner {
	return Runner{
		IntentReader: &fakeCodeCallIntentStore{},
		LeaseManager: leases,
		EdgeWriter:   &recordingCodeCallProjectionEdgeWriter{},
		AcceptedGen:  acceptedGenerationFixed("gen-1", true),
		Config:       RunnerConfig{LeaseTTL: 30 * time.Second, BatchLimit: 10, PartitionCount: 1, Workers: 1},
	}
}

func TestCodeCallReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextRecorder{claimFn: func(int) (bool, error) { return true, errAmbiguousCodeCallClaim }}
	runner := leaseContextRunner(leases)
	_, err := runner.processPartitionOnce(context.Background(), time.Now().UTC(), 0, 1, "")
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
}

func TestCodeCallClaimAndReleaseSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextRecorder{claimFn: func(call int) (bool, error) {
		if call == 1 {
			cancel()
		}
		return true, nil
	}}
	runner := leaseContextRunner(leases)
	_, _ = runner.processPartitionOnce(ctx, time.Now().UTC(), 0, 1, "")
	claimErrs, claimDL, releases, relErrs, relDL := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx errs=%v deadlines=%v, want first claim live and bounded", claimErrs, claimDL)
	}
	if releases != 1 || relErrs[0] != nil || !relDL[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded live release", releases, relErrs, relDL)
	}
}

func TestCodeCallHeartbeatRenewalUsesBoundedLiveContext(t *testing.T) {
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
	runner := leaseContextRunner(leases)
	runner.Config.LeaseTTL = 40 * time.Millisecond
	if _, err := leases.ClaimPartitionLease(ctx, "code_calls", 0, 1, "o", time.Second); err != nil {
		t.Fatalf("seed claim: %v", err)
	}
	_, stop := runner.startLeaseHeartbeat(ctx, 0, 1)
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	cancel()
	_ = stop()
	claimErrs, claimDL, _, _, _ := leases.snapshot()
	for i := 1; i < len(claimErrs); i++ {
		if claimErrs[i] != nil || !claimDL[i] {
			t.Fatalf("renewal %d ctx err=%v deadline=%v, want live bounded", i, claimErrs[i], claimDL[i])
		}
	}
}
