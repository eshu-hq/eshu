// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

var errLateBackstopRenewal = errors.New("renewal failed after stop")

// runLateRenewalAfterStop starts the shard heartbeat, holds its first
// renewal in flight, requests stop, and only once stop has cancelled the
// heartbeat (synctest.Wait: the stop goroutine is durably blocked waiting
// for the renewal) lets the renewal return granted and err. It returns the
// recorded lease calls, stop's error, and the work context's cause after stop.
func runLateRenewalAfterStop(t *testing.T, granted bool, err error) ([]leaseCall, error, error) {
	t.Helper()
	workCtx, cancelWork := context.WithCancelCause(context.Background())
	defer cancelWork(nil)
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextStore{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return granted, err
	}}
	runner := leaseContextRunner(nil, leases, time.Minute)
	stop := runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)
	<-started
	stopped := make(chan struct{})
	var stopErr error
	go func() {
		stopErr = stop()
		close(stopped)
	}()
	synctest.Wait()
	close(gate)
	<-stopped
	return leases.leaseCalls(), stopErr, context.Cause(workCtx)
}

// TestBackstopHeartbeatReportsRefusalAfterStop: a refusal means another
// owner holds the shard lease, and stop waits for the renewal before the
// release, so this owner's release cannot cause it. Both stop and the work
// cause must report ErrLeaseLost even after stop (#12560).
func TestBackstopHeartbeatReportsRefusalAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		calls, stopErr, cause := runLateRenewalAfterStop(t, false, nil)
		if !errors.Is(stopErr, ErrLeaseLost) {
			t.Fatalf("stop() error = %v, want ErrLeaseLost for a renewal refused after stop", stopErr)
		}
		if !errors.Is(cause, ErrLeaseLost) {
			t.Fatalf("work cause = %v, want ErrLeaseLost for a renewal refused after stop", cause)
		}
		assertLeaseCallsBoundedAndScoped(t, calls)
	})
}

// TestBackstopHeartbeatDropsRenewalErrorAfterStop: no renewal error proves
// the lease was lost, no work remains after stop, and the owner-scoped
// release that follows settles the row, so a late error is dropped.
func TestBackstopHeartbeatDropsRenewalErrorAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		calls, stopErr, cause := runLateRenewalAfterStop(t, false, errLateBackstopRenewal)
		if stopErr != nil {
			t.Fatalf("stop() error = %v, want nil for a renewal that failed after stop", stopErr)
		}
		if cause != nil {
			t.Fatalf("work cause = %v, want nil for a renewal that failed after stop", cause)
		}
		assertLeaseCallsBoundedAndScoped(t, calls)
	})
}

// TestBackstopRefusalAfterRepairReportsLeaseLost drives one shard through
// RepairPartitions with a renewal in flight, then refuses that renewal
// only after runShard has stopped the heartbeat — both while the parent
// context is still live and after shutdown cancels the parent context
// before the refusal lands. In both cases the shard must report
// lease_lost and keep its cursor, not report success and advance (#12560).
func TestBackstopRefusalAfterRepairReportsLeaseLost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cancelParent bool
	}{
		{name: "parent_live", cancelParent: false},
		{name: "parent_cancelled", cancelParent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				inst, reader := newBackstopTestInstruments(t)
				renewalStarted, repaired, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var once sync.Once
				leases := &leaseContextStore{claimFn: func(_ context.Context, call int) (bool, error) {
					if call == 1 {
						return true, nil
					}
					once.Do(func() { close(renewalStarted) })
					<-gate
					return false, nil
				}}
				committed := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
				store := &fakeBackstopStore{
					windows: map[int]func(string, int) WindowSnapshot{
						1: func(string, int) WindowSnapshot {
							return WindowSnapshot{HasMore: true, Partitions: []DriftCandidate{{
								Partition:         Partition{ScopeID: "scope-1", GenerationID: "gen-1"},
								PhaseCommittedAt:  ptrTime(committed),
								ArgoCDIndexed:     true,
								ArgoCDFreshnessAt: ptrTime(committed),
								MemoFingerprint:   ptrStr("fp-cur"),
							}}}
						},
					},
					onRepairStart: func(context.Context) {
						<-renewalStarted
						close(repaired)
					},
				}
				runner := leaseContextRunner(store, leases, time.Minute)
				runner.Config.WindowLimit = 1
				runner.Instruments = inst
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				errc := make(chan error, 1)
				go func() {
					errc <- runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{CurrentCatalogFP: "fp-cur"}, 1)
				}()
				<-repaired
				// runShard is now durably blocked in stopHeartbeat, waiting for
				// the held renewal: the refusal lands after stop.
				synctest.Wait()
				if tc.cancelParent {
					cancel()
				}
				close(gate)
				if err := <-errc; !errors.Is(err, ErrLeaseLost) {
					t.Fatalf("runShard() error = %v, want ErrLeaseLost for a renewal refused after stop", err)
				}
				if got := runner.CursorSnapshot()[1]; got != "" {
					t.Fatalf("cursor = %q after a lost lease, want it unchanged", got)
				}
				lost := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
					telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeLeaseLost,
				})
				success := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
					telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeSuccess,
				})
				if lost != 1 || success != 0 {
					t.Fatalf("shard outcomes lease_lost=%d success=%d, want 1 and 0", lost, success)
				}
				assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
			})
		})
	}
}

// TestBackstopRefusalOnLoadAndEmptyWindowReportsLeaseLost drives one shard
// through the load-error path and the empty-window path with a renewal in
// flight, then refuses that renewal only after runShard has stopped the
// heartbeat — both while the parent context is live and after shutdown
// cancels the parent before the refusal lands. In every case the shard
// must report ErrLeaseLost, record outcome="lease_lost", and preserve its
// cursor instead of recording error/success or resetting the cursor (#12560).
func TestBackstopRefusalOnLoadAndEmptyWindowReportsLeaseLost(t *testing.T) {
	t.Parallel()
	loadErr := errors.New("load shard window failed")
	for _, tc := range []struct {
		name         string
		loadErr      error
		cancelParent bool
	}{
		{name: "empty_window/parent_live", cancelParent: false},
		{name: "empty_window/parent_cancelled", cancelParent: true},
		{name: "load_error/parent_live", loadErr: loadErr, cancelParent: false},
		{name: "load_error/parent_cancelled", loadErr: loadErr, cancelParent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				inst, reader := newBackstopTestInstruments(t)
				renewalStarted, loaded, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var once sync.Once
				leases := &leaseContextStore{claimFn: func(_ context.Context, call int) (bool, error) {
					if call == 1 {
						return true, nil
					}
					once.Do(func() { close(renewalStarted) })
					<-gate
					return false, nil
				}}
				store := &fakeBackstopStore{
					loadErr: tc.loadErr,
					onLoadStart: func(context.Context) {
						<-renewalStarted
						close(loaded)
					},
				}
				runner := leaseContextRunner(store, leases, time.Minute)
				runner.setCursor(1, "scope-keep")
				runner.Instruments = inst
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				errc := make(chan error, 1)
				go func() {
					errc <- runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{CurrentCatalogFP: "fp-cur"}, 1)
				}()
				<-loaded
				// runShard is now durably blocked in stopHeartbeat, waiting for
				// the held renewal: the refusal lands after stop.
				synctest.Wait()
				if tc.cancelParent {
					cancel()
				}
				close(gate)
				if err := <-errc; !errors.Is(err, ErrLeaseLost) {
					t.Fatalf("runShard() error = %v, want ErrLeaseLost for a renewal refused after stop", err)
				}
				if got := runner.CursorSnapshot()[1]; got != "scope-keep" {
					t.Fatalf("cursor = %q after a lost lease, want %q preserved", got, "scope-keep")
				}
				lost := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
					telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeLeaseLost,
				})
				success := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
					telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeSuccess,
				})
				errored := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
					telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeError,
				})
				if lost != 1 || success != 0 || errored != 0 {
					t.Fatalf("shard outcomes lease_lost=%d success=%d error=%d, want 1, 0, 0", lost, success, errored)
				}
				assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
			})
		})
	}
}

// TestBackstopReleasesEachShardItClaims runs a sweep over three shards on
// one worker and requires each release to name the shard, count, and owner
// of the claim it follows (#12560).
func TestBackstopReleasesEachShardItClaims(t *testing.T) {
	t.Parallel()
	leases := &leaseContextStore{}
	runner := leaseContextRunner(nil, leases, time.Minute)
	runner.Config.ShardCount = 3
	if err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	calls := leases.leaseCalls()
	shards := map[int]bool{}
	for _, call := range calls {
		if call.release {
			shards[call.partitionID] = true
		}
	}
	if len(shards) != 3 {
		t.Fatalf("released shards = %v, want all three", shards)
	}
	assertLeaseCallsBoundedAndScoped(t, calls)
}
