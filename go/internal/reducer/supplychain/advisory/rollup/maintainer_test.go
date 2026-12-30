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

type fakeLeaseManager struct {
	mu              sync.Mutex
	claimed         bool
	claimResults    []bool
	claimErr        error
	claimErrs       []error
	releaseErr      error
	claimCalls      int
	releaseCalls    int
	lastDomain      string
	lastOwner       string
	lastTTL         time.Duration
	onClaimCallback func(call int)
}

func (f *fakeLeaseManager) ClaimPartitionLease(_ context.Context, domain string, partitionID, partitionCount int, owner string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	f.claimCalls++
	call := f.claimCalls
	f.lastDomain = domain
	f.lastOwner = owner
	f.lastTTL = ttl
	res := f.claimed
	if len(f.claimResults) > 0 {
		if call-1 < len(f.claimResults) {
			res = f.claimResults[call-1]
		} else {
			res = f.claimResults[len(f.claimResults)-1]
		}
	}
	err := f.claimErr
	if len(f.claimErrs) > 0 {
		if call-1 < len(f.claimErrs) {
			err = f.claimErrs[call-1]
		} else {
			err = f.claimErrs[len(f.claimErrs)-1]
		}
	}
	cb := f.onClaimCallback
	f.mu.Unlock()
	if partitionID != 0 || partitionCount != 1 {
		return false, errors.New("unexpected partition geometry")
	}
	if cb != nil {
		cb(call)
	}
	return res, err
}

func (f *fakeLeaseManager) ReleasePartitionLease(_ context.Context, domain string, _, _ int, owner string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseCalls++
	f.lastDomain = domain
	f.lastOwner = owner
	return f.releaseErr
}

func (f *fakeLeaseManager) counts() (claims, releases int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claimCalls, f.releaseCalls
}

type fakeRollupStore struct {
	state           pgrollup.State
	stateErr        error
	shouldSweep     bool
	sweepResult     pgrollup.SweepResult
	sweepErr        error
	sweepCalls      int
	dirtyDepth      int64
	dirtyDepthErr   error
	drainResult     pgrollup.DrainResult
	drainErr        error
	drainCalls      int
	onSweepComplete func()
	onSweepCtx      func(ctx context.Context) (pgrollup.SweepResult, error)
}

func (f *fakeRollupStore) EnsureState(context.Context) (pgrollup.State, error) {
	return f.state, f.stateErr
}

func (f *fakeRollupStore) ShouldRunFullSweep(pgrollup.State, time.Time) bool {
	return f.shouldSweep
}

func (f *fakeRollupStore) RunFullSweep(ctx context.Context) (pgrollup.SweepResult, error) {
	f.sweepCalls++
	if f.onSweepCtx != nil {
		return f.onSweepCtx(ctx)
	}
	if f.sweepErr == nil && f.onSweepComplete != nil {
		f.onSweepComplete()
	}
	return f.sweepResult, f.sweepErr
}

func (f *fakeRollupStore) DirtyQueueDepth(context.Context) (int64, int64, error) {
	return f.dirtyDepth, f.dirtyDepth, f.dirtyDepthErr
}

func (f *fakeRollupStore) DrainDirtyScopes(context.Context) (pgrollup.DrainResult, error) {
	f.drainCalls++
	return f.drainResult, f.drainErr
}

func TestMaintainerRunOnceBackfillAndLeaseRelease(t *testing.T) {
	t.Parallel()

	leases := &fakeLeaseManager{claimed: true}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: false},
		shouldSweep: true,
		sweepResult: pgrollup.SweepResult{KeysScanned: 42, Completed: true},
	}
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		LeaseOwner:   "host-a:1234",
	}
	more, err := m.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if more {
		t.Fatal("workRemains = true, want false when dirty queue empty")
	}
	if leases.claimCalls != 1 || leases.releaseCalls != 1 {
		t.Fatalf("lease calls claim=%d release=%d, want 1/1", leases.claimCalls, leases.releaseCalls)
	}
	if leases.lastDomain != Domain || leases.lastOwner != "host-a:1234" {
		t.Fatalf("lease domain=%q owner=%q, want %q / host-a:1234", leases.lastDomain, leases.lastOwner, Domain)
	}
	if store.sweepCalls != 1 || store.drainCalls != 0 {
		t.Fatalf("sweepCalls=%d drainCalls=%d, want 1/0", store.sweepCalls, store.drainCalls)
	}
}

func TestMaintainerRunOnceDrainsDirtyQueueAndReportsRemainingWork(t *testing.T) {
	t.Parallel()

	leases := &fakeLeaseManager{claimed: true}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true},
		shouldSweep: false,
		dirtyDepth:  12,
		drainResult: pgrollup.DrainResult{DirtyRowsDrained: 10, RemainingDirtyRows: 2, KeysRecomputed: 5},
	}
	m := Maintainer{Store: store, LeaseManager: leases}
	more, err := m.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if !more {
		t.Fatal("workRemains = false, want true when remaining dirty rows > 0")
	}
	if store.drainCalls != 1 || leases.releaseCalls != 1 {
		t.Fatalf("drainCalls=%d releaseCalls=%d, want 1/1", store.drainCalls, leases.releaseCalls)
	}
}

func TestMaintainerRunOnceStandsDownOnHigherContract(t *testing.T) {
	t.Parallel()

	leases := &fakeLeaseManager{claimed: true}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion + 1, BackfillComplete: true},
		shouldSweep: true,
		dirtyDepth:  5,
	}
	m := Maintainer{Store: store, LeaseManager: leases}
	more, err := m.RunOnce(context.Background())
	if err != nil || more {
		t.Fatalf("RunOnce() = (%v, %v), want (false, nil)", more, err)
	}
	if store.sweepCalls != 0 || store.drainCalls != 0 {
		t.Fatalf("expected stand-down with 0 writes, got sweep=%d drain=%d", store.sweepCalls, store.drainCalls)
	}
	if leases.releaseCalls != 1 {
		t.Fatalf("releaseCalls = %d, want 1", leases.releaseCalls)
	}
}

func TestMaintainerRunRetriesErrorsAndNeverReturnsLoopError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	leases := &fakeLeaseManager{claimed: true}
	store := &fakeRollupStore{
		state:      pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true},
		dirtyDepth: 1,
		drainErr:   errors.New("transient postgres timeout"),
	}
	waits := 0
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		PollInterval: 10 * time.Millisecond,
		Wait: func(_ context.Context, _ time.Duration) error {
			waits++
			if waits >= 2 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}
	if err := m.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil (loop errors must never fail Service.Run)", err)
	}
	if store.drainCalls < 2 {
		t.Fatalf("drainCalls = %d, want >= 2 retries", store.drainCalls)
	}
	if leases.releaseCalls != leases.claimCalls {
		t.Fatalf("lease leak: claims=%d releases=%d", leases.claimCalls, leases.releaseCalls)
	}
}

func TestMaintainerRunOnceRenewsLeaseDuringLongSweep(t *testing.T) {
	t.Parallel()

	renewed := make(chan struct{})
	var once sync.Once
	leases := &fakeLeaseManager{
		claimed: true,
		onClaimCallback: func(call int) {
			if call >= 2 {
				once.Do(func() { close(renewed) })
			}
		},
	}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: false},
		shouldSweep: true,
		onSweepCtx: func(ctx context.Context) (pgrollup.SweepResult, error) {
			select {
			case <-renewed:
				return pgrollup.SweepResult{KeysScanned: 10, Completed: true}, nil
			case <-ctx.Done():
				return pgrollup.SweepResult{}, ctx.Err()
			case <-time.After(2 * time.Second):
				return pgrollup.SweepResult{}, errors.New("timed out waiting for lease renewal heartbeat")
			}
		},
	}
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		LeaseTTL:     30 * time.Millisecond,
	}
	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	claims, releases := leases.counts()
	if claims < 2 || releases != 1 {
		t.Fatalf("claims=%d releases=%d, want claims>=2 and releases=1", claims, releases)
	}
}

func TestMaintainerRunOnceCancelsWorkOnLeaseLoss(t *testing.T) {
	t.Parallel()

	leases := &fakeLeaseManager{
		claimResults: []bool{true, false},
	}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: false},
		shouldSweep: true,
		onSweepCtx: func(ctx context.Context) (pgrollup.SweepResult, error) {
			select {
			case <-ctx.Done():
				return pgrollup.SweepResult{}, ctx.Err()
			case <-time.After(2 * time.Second):
				return pgrollup.SweepResult{}, errors.New("expected workCtx cancellation on lease loss")
			}
		},
	}
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		LeaseTTL:     30 * time.Millisecond,
	}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled when lease is lost", err)
	}
}

func TestMaintainerRunOnceCancelsWorkOnConsecutiveLeaseRenewErrors(t *testing.T) {
	t.Parallel()

	leases := &fakeLeaseManager{
		claimResults: []bool{true, false, false},
		claimErrs:    []error{nil, errors.New("pg down 1"), errors.New("pg down 2")},
	}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: false},
		shouldSweep: true,
		onSweepCtx: func(ctx context.Context) (pgrollup.SweepResult, error) {
			select {
			case <-ctx.Done():
				return pgrollup.SweepResult{}, ctx.Err()
			case <-time.After(500 * time.Millisecond):
				return pgrollup.SweepResult{}, errors.New("expected workCtx cancellation when lease renewals keep failing")
			}
		},
	}
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		LeaseTTL:     30 * time.Millisecond,
	}
	_, err := m.RunOnce(context.Background())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled when lease renewal errors exhaust TTL window", err)
	}
}

func TestMaintainerRunOnceToleratesSingleTransientLeaseRenewError(t *testing.T) {
	t.Parallel()

	recovered := make(chan struct{})
	var once sync.Once
	leases := &fakeLeaseManager{
		claimResults: []bool{true, false, true},
		claimErrs:    []error{nil, errors.New("transient blip"), nil},
		onClaimCallback: func(call int) {
			if call >= 3 {
				once.Do(func() { close(recovered) })
			}
		},
	}
	store := &fakeRollupStore{
		state:       pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: false},
		shouldSweep: true,
		onSweepCtx: func(ctx context.Context) (pgrollup.SweepResult, error) {
			select {
			case <-recovered:
				return pgrollup.SweepResult{KeysScanned: 7, Completed: true}, nil
			case <-ctx.Done():
				return pgrollup.SweepResult{}, ctx.Err()
			case <-time.After(2 * time.Second):
				return pgrollup.SweepResult{}, errors.New("timed out waiting for recovered renewal")
			}
		},
	}
	m := Maintainer{
		Store:        store,
		LeaseManager: leases,
		LeaseTTL:     90 * time.Millisecond,
	}
	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil after single transient renewal failure recovers", err)
	}
}
