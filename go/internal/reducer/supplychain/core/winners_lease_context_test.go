// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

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

var errAmbiguousWinnersClaim = errors.New("claim committed then connection dropped")

type leaseContextManager struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	releases       int
	releaseCtxErrs []error
	releaseDeadln  []bool
	claimExitErrs  []error
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int, domain string) (bool, error)
	releaseErr     error
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (m *leaseContextManager) leaseCalls() []leaseCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]leaseCall(nil), m.calls...)
}

func (m *leaseContextManager) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	m.calls = append(m.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(m.claimCtxErrs) + 1
	m.claimCtxErrs = append(m.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.claimDeadline = append(m.claimDeadline, ok)
	fn := m.claimFn
	m.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call, domain)
	}
	m.mu.Lock()
	m.claimExitErrs = append(m.claimExitErrs, ctx.Err())
	m.mu.Unlock()
	return granted, err
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state: a claim
// context that inherits cancellation fails, one that survives it is
// granted (#12560).
func cancelParentOnCall(cancel context.CancelFunc, call int) func(context.Context, int, string) (bool, error) {
	return func(ctx context.Context, n int, _ string) (bool, error) {
		if n == call {
			cancel()
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, nil
	}
}

func (m *leaseContextManager) assertClaimsSurvivedCancel(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.claimCtxErrs) == 0 {
		t.Fatal("no claim recorded")
	}
	for i := range m.claimCtxErrs {
		if m.claimExitErrs[i] != nil || !m.claimDeadline[i] {
			t.Fatalf("claim %d ctx exit err=%v deadline=%v, want a bounded claim that outlives the shutdown cancel (#12560)", i, m.claimExitErrs[i], m.claimDeadline[i])
		}
	}
}

func (m *leaseContextManager) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	m.releases++
	m.releaseCtxErrs = append(m.releaseCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	m.releaseDeadln = append(m.releaseDeadln, ok)
	return m.releaseErr
}

func TestWinnersReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextManager{claimFn: func(context.Context, int, string) (bool, error) { return true, errAmbiguousWinnersClaim }}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, errAmbiguousWinnersClaim) {
		t.Fatalf("RunOnce() error = %v, want claim error", err)
	}
	if leases.releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", leases.releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestWinnersClaimAndReleaseSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: cancelParentOnCall(cancel, 1)}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	_, _ = m.RunOnce(ctx)
	leases.assertClaimsSurvivedCancel(t)
	if leases.releases != 1 || leases.releaseCtxErrs[0] != nil || !leases.releaseDeadln[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded live release", leases.releases, leases.releaseCtxErrs, leases.releaseDeadln)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestWinnersShardedClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextManager{claimFn: cancelParentOnCall(cancel, 1)}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases}
	sharded := &shardedMaintainerFakeRebuilder{}
	_, _ = m.runShardedKeyedTick(ctx, sharded, 1, 2)
	leases.assertClaimsSurvivedCancel(t)
	if leases.releases != 1 || leases.releaseCtxErrs[0] != nil {
		t.Fatalf("sharded releases=%d relErrs=%v, want one live release", leases.releases, leases.releaseCtxErrs)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestWinnersAuditClaimAndRenewalSurviveShutdownCancel(t *testing.T) {
	t.Parallel()
	for _, call := range []int{1, 2} {
		ctx, cancel := context.WithCancel(context.Background())
		leases := &leaseContextManager{claimFn: cancelParentOnCall(cancel, call)}
		auditor := &scriptedRangeAuditor{passes: []SupplyChainImpactWinnersAudit{rangePass("advanced", true, true)}}
		m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases, Auditor: auditor, AuditTickBudget: time.Hour}
		if err := m.runAuditOnce(ctx); err != nil {
			t.Fatalf("cancel on claim %d: runAuditOnce() error = %v, want nil: a claim or renewal in flight at shutdown completes (#12560)", call, err)
		}
		cancel()
		leases.assertClaimsSurvivedCancel(t)
		if got := len(leases.claimCtxErrs); got != call {
			t.Fatalf("cancel on claim %d: claims = %d, want %d (the audit stops renewing once shutdown is seen)", call, got, call)
		}
		if leases.releases != 1 || leases.releaseCtxErrs[0] != nil {
			t.Fatalf("cancel on claim %d: releases=%d relErrs=%v, want one live release", call, leases.releases, leases.releaseCtxErrs)
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

func TestWinnersShardedAndAuditReleaseOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	grantedWithErr := func(context.Context, int, string) (bool, error) { return true, errAmbiguousWinnersClaim }

	sharded := &leaseContextManager{claimFn: grantedWithErr}
	m := SupplyChainImpactWinnersMaintainer{Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: sharded}
	if _, err := m.runShardedKeyedTick(context.Background(), &shardedMaintainerFakeRebuilder{}, 1, 2); !errors.Is(err, errAmbiguousWinnersClaim) {
		t.Fatalf("runShardedKeyedTick() error = %v, want claim error", err)
	}
	if sharded.releases != 1 {
		t.Fatalf("sharded releases = %d, want 1 after granted-with-error claim (#12560)", sharded.releases)
	}
	assertLeaseCallsBoundedAndScoped(t, sharded.leaseCalls())

	audit := &leaseContextManager{claimFn: grantedWithErr}
	m = SupplyChainImpactWinnersMaintainer{
		Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: audit,
		Auditor: &scriptedRangeAuditor{passes: []SupplyChainImpactWinnersAudit{rangePass("completed", false, false)}},
	}
	if err := m.runAuditOnce(context.Background()); !errors.Is(err, errAmbiguousWinnersClaim) {
		t.Fatalf("runAuditOnce() error = %v, want claim error", err)
	}
	if audit.releases != 1 {
		t.Fatalf("audit releases = %d, want 1 after granted-with-error claim (#12560)", audit.releases)
	}
	assertLeaseCallsBoundedAndScoped(t, audit.leaseCalls())
}

func TestWinnersStartNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cases := map[string]func(SupplyChainImpactWinnersMaintainer) error{
		"tick": func(m SupplyChainImpactWinnersMaintainer) error {
			_, _, err := m.runTick(ctx, winnersTickFull)
			return err
		},
		"sharded": func(m SupplyChainImpactWinnersMaintainer) error {
			_, err := m.runShardedKeyedTick(ctx, &shardedMaintainerFakeRebuilder{}, 1, 2)
			return err
		},
		"audit": func(m SupplyChainImpactWinnersMaintainer) error { return m.runAuditOnce(ctx) },
	}
	for name, run := range cases {
		leases := &leaseContextManager{}
		m := SupplyChainImpactWinnersMaintainer{
			Rebuilder: &fakeWinnersRebuilder{}, LeaseManager: leases,
			Auditor: &scriptedRangeAuditor{passes: []SupplyChainImpactWinnersAudit{rangePass("completed", false, false)}},
		}
		if err := run(m); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: error = %v, want context.Canceled", name, err)
		}
		if len(leases.claimCtxErrs) != 0 || leases.releases != 0 {
			t.Fatalf("%s: claims=%d releases=%d after shutdown, want 0 and 0 (#12560)", name, len(leases.claimCtxErrs), leases.releases)
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

// TestWinnersReleaseWarnPinKeys pins the release-failure WARN schema on both
// claim_error and cycle_exit releases (#12560).
func TestWinnersReleaseWarnPinKeys(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	const wantMsg = "failed to release supply chain impact winners lease; the lease may stay held until its TTL"

	for _, tc := range []struct {
		name        string
		claimFn     func(context.Context, int, string) (bool, error)
		wantTrigger string
		wantClaim   string
	}{
		{
			name:        "claim_error",
			claimFn:     func(context.Context, int, string) (bool, error) { return true, errAmbiguousWinnersClaim },
			wantTrigger: "claim_error",
			wantClaim:   errAmbiguousWinnersClaim.Error(),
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
			m := SupplyChainImpactWinnersMaintainer{
				Rebuilder:    &fakeWinnersRebuilder{},
				LeaseManager: leases,
				LeaseOwner:   "o-1",
				Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
			}
			_, err := m.runShardedKeyedTick(context.Background(), &shardedMaintainerFakeRebuilder{}, 1, 2)
			if tc.wantClaim != "" {
				if !errors.Is(err, errAmbiguousWinnersClaim) {
					t.Fatalf("runShardedKeyedTick() error = %v, want claim error", err)
				}
			} else if !errors.Is(err, releaseErr) {
				t.Fatalf("runShardedKeyedTick() error = %v, want release error", err)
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
			if got := entry["domain"]; got != SupplyChainImpactWinnersDomain {
				t.Fatalf("domain = %v, want %q", got, SupplyChainImpactWinnersDomain)
			}
			if got := entry["partition_id"]; got != float64(1) {
				t.Fatalf("partition_id = %v, want 1", got)
			}
			if got := entry["partition_count"]; got != float64(2) {
				t.Fatalf("partition_count = %v, want 2", got)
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
