// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orphan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

var errAmbiguousOrphanClaim = errors.New("claim committed then connection dropped")

type leaseContextManager struct {
	mu            sync.Mutex
	claimCtxErr   error
	claimDeadline bool
	releases      int
	releaseCtxErr error
	claimExitErr  error
	calls         []leaseCall
	claimFn       func(ctx context.Context) (bool, error)
	releaseErr    error
}

// leaseCalls returns every claim and release recorded so far.
func (m *leaseContextManager) leaseCalls() []leaseCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]leaseCall(nil), m.calls...)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	m.calls = append(m.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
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

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	m.releases++
	m.releaseCtxErr = ctx.Err()
	return m.releaseErr
}

func TestOrphanReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(context.Context) (bool, error) { return true, errAmbiguousOrphanClaim }}
	runner := &Runner{Sweeper: &fakeGraphOrphanSweeper{}, LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, err := runner.RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousOrphanClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestOrphanClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: cancelParentThenObserve(cancel)}
	runner := &Runner{Sweeper: &fakeGraphOrphanSweeper{}, LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	_, _ = runner.RunOnce(ctx)
	if leases.claimCtxErr != nil || leases.claimExitErr != nil || !leases.claimDeadline {
		t.Fatalf("claim ctx entry err=%v exit err=%v deadline=%v, want a bounded claim that outlives the shutdown cancel (#12560)", leases.claimCtxErr, leases.claimExitErr, leases.claimDeadline)
	}
	if leases.releases != 1 || leases.releaseCtxErr != nil {
		t.Fatalf("releases=%d releaseCtxErr=%v, want one live release", leases.releases, leases.releaseCtxErr)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestOrphanStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	claims := 0
	leases := &leaseContextManager{claimFn: func(context.Context) (bool, error) { claims++; return true, nil }}
	runner := &Runner{Sweeper: &fakeGraphOrphanSweeper{}, LeaseManager: leases, Config: Config{LeaseOwner: "o-1", LeaseTTL: time.Minute}}
	if _, err := runner.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled", err)
	}
	if claims != 0 || leases.releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0: the claim ignores cancellation, so none may start (#12560)", claims, leases.releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestOrphanReleaseWarnPinKeys pins the release-failure WARN schema on both
// claim_error and cycle_exit releases (#12560).
func TestOrphanReleaseWarnPinKeys(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	const wantMsg = "graph orphan sweep partition lease release failed; the lease may stay held until its TTL"

	for _, tc := range []struct {
		name        string
		claimFn     func(context.Context) (bool, error)
		wantTrigger string
		wantClaim   string
	}{
		{
			name:        "claim_error",
			claimFn:     func(context.Context) (bool, error) { return true, errAmbiguousOrphanClaim },
			wantTrigger: "claim_error",
			wantClaim:   errAmbiguousOrphanClaim.Error(),
		},
		{
			name:        "cycle_exit",
			wantTrigger: "cycle_exit",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			leases := &leaseContextManager{claimFn: tc.claimFn, releaseErr: releaseErr}
			var logs bytes.Buffer
			runner := &Runner{
				Sweeper:      &fakeGraphOrphanSweeper{},
				LeaseManager: leases,
				Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
				Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
			}
			_, err := runner.RunOnce(context.Background())
			if tc.wantClaim != "" {
				if !errors.Is(err, errAmbiguousOrphanClaim) {
					t.Fatalf("RunOnce() error = %v, want claim error", err)
				}
			} else if err != nil {
				t.Fatalf("RunOnce() error = %v, want nil", err)
			}
			var entry map[string]any
			for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
				if line == "" {
					continue
				}
				var rec map[string]any
				if decErr := json.Unmarshal([]byte(line), &rec); decErr != nil {
					t.Fatalf("decode log line %q: %v", line, decErr)
				}
				if rec["msg"] == wantMsg {
					entry = rec
					break
				}
			}
			if entry == nil {
				t.Fatalf("missing release WARN %q in logs:\n%s", wantMsg, logs.String())
			}
			if got := entry["level"]; got != "WARN" {
				t.Fatalf("level = %v, want WARN", got)
			}
			if got := entry["domain"]; got != graphOrphanSweepLeaseDomain {
				t.Fatalf("domain = %v, want %q", got, graphOrphanSweepLeaseDomain)
			}
			if got := entry["partition_id"]; got != float64(graphOrphanSweepLeasePartitionID) {
				t.Fatalf("partition_id = %v, want %d", got, graphOrphanSweepLeasePartitionID)
			}
			if got := entry["partition_count"]; got != float64(graphOrphanSweepLeasePartitionCount) {
				t.Fatalf("partition_count = %v, want %d", got, graphOrphanSweepLeasePartitionCount)
			}
			if got := entry["lease_owner"]; got != "o-1" {
				t.Fatalf("lease_owner = %v, want o-1", got)
			}
			if got, _ := entry["error"].(string); !strings.Contains(got, releaseErr.Error()) {
				t.Fatalf("error = %q, want %q", got, releaseErr.Error())
			}
			if got := entry["release_trigger"]; got != tc.wantTrigger {
				t.Fatalf("release_trigger = %v, want %q", got, tc.wantTrigger)
			}
			if tc.wantClaim != "" {
				if got, _ := entry["claim_error"].(string); !strings.Contains(got, tc.wantClaim) {
					t.Fatalf("claim_error = %q, want %q", got, tc.wantClaim)
				}
			} else if _, has := entry["claim_error"]; has {
				t.Fatalf("cycle_exit release WARN unexpectedly carries claim_error: %v", entry)
			}
		})
	}
}
