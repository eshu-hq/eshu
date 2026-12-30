// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// renewalGatedIntentStore holds the cycle's first read until a heartbeat
// renewal is in flight, then opens the renewal gate once the cycle's
// lease context ends. Only stopHeartbeat ends that context, so in the
// correct order the release cannot run while the renewal is held.
type renewalGatedIntentStore struct {
	*fakeCodeCallIntentStore
	renewalStarted <-chan struct{}
	openGate       func()
	once           sync.Once
}

func (s *renewalGatedIntentStore) ListPendingDomainIntents(ctx context.Context, domain string, limit int) ([]model.Row, error) {
	s.once.Do(func() {
		<-s.renewalStarted
		go func() {
			<-ctx.Done()
			s.openGate()
		}()
	})
	return s.fakeCodeCallIntentStore.ListPendingDomainIntents(ctx, domain, limit)
}

// TestCodeCallStopsHeartbeatBeforeRelease pins the heartbeat/release order
// (#12560): a renewal still in flight when the release runs could re-grant
// the lease after the release clears it, stranding the partition until its
// TTL. The renewal is held until either the heartbeat stops or the release
// runs, so the check is deterministic.
func TestCodeCallStopsHeartbeatBeforeRelease(t *testing.T) {
	t.Parallel()
	renewalStarted := make(chan struct{})
	gate := make(chan struct{})
	var startOnce, gateOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	var inFlight, releasedDuringRenewal atomic.Bool
	leases := &leaseContextRecorder{
		claimFn: func(_ context.Context, call int) (bool, error) {
			if call == 1 {
				return true, nil
			}
			inFlight.Store(true)
			startOnce.Do(func() { close(renewalStarted) })
			<-gate
			inFlight.Store(false)
			return true, nil
		},
		releaseFn: func() {
			if inFlight.Load() {
				releasedDuringRenewal.Store(true)
			}
			openGate()
		},
	}
	runner := leaseContextRunner(leases)
	runner.IntentReader = &renewalGatedIntentStore{fakeCodeCallIntentStore: &fakeCodeCallIntentStore{}, renewalStarted: renewalStarted, openGate: openGate}
	runner.Config.LeaseTTL = 2 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := runner.processPartitionOnce(ctx, time.Now().UTC(), 1, 2, ""); err != nil {
		t.Fatalf("processPartitionOnce() error = %v", err)
	}
	if releasedDuringRenewal.Load() {
		t.Fatal("release ran while a heartbeat renewal was in flight; stopHeartbeat must return before the release (#12560)")
	}
	if _, _, releases, _, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("releases = %d, want 1", releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestCodeCallHeartbeatStartsNoRenewalAfterStop pins the tick-plus-stop
// recheck. Each trial holds a renewal in flight, requests stop, then lets
// the renewal finish with a tick already pending (1ns interval), so both
// select cases are ready. select picks among ready cases at random, so
// without the recheck each trial starts a renewal after stop with
// probability 1/2; the correct code never does.
func TestCodeCallHeartbeatStartsNoRenewalAfterStop(t *testing.T) {
	t.Parallel()
	const trials = 64
	for trial := range trials {
		ctx, cancel := context.WithCancel(context.Background())
		entered := make(chan struct{})
		gate := make(chan struct{})
		var stopped atomic.Bool
		var late atomic.Int32
		leases := &leaseContextRecorder{claimFn: func(_ context.Context, call int) (bool, error) {
			if stopped.Load() {
				late.Add(1)
				return true, nil
			}
			if call == 1 {
				close(entered)
				<-gate
			}
			return true, nil
		}}
		runner := leaseContextRunner(leases)
		runner.Config.LeaseTTL = 2 * time.Nanosecond
		_, stop := runner.startLeaseHeartbeat(ctx, 1, 2)
		<-entered
		stopped.Store(true)
		cancel()
		close(gate)
		_ = stop()
		if n := late.Load(); n != 0 {
			t.Fatalf("trial %d: %d renewal(s) started after stop, want 0 (#12560)", trial, n)
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}
