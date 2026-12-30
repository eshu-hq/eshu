// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// #12508 heartbeat path: a renewal in flight when the heartbeat is stopped for
// shutdown must finish before stopHeartbeat returns. An abandoned renewal could
// commit after the release and revive a lease nobody holds.
func TestRepoDependencyLeaseHeartbeatRenewalOutlivesStopBeforeRelease(t *testing.T) {
	t.Parallel()

	leases := newLateCommitRepoDependencyLeaseManager()
	runner := RepoDependencyProjectionRunner{
		LeaseManager: leases,
		Config:       RepoDependencyProjectionRunnerConfig{LeaseTTL: time.Millisecond},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	heartbeatCtx, stopHeartbeat := runner.startLeaseHeartbeat(ctx)

	select {
	case <-leases.started:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat renewal did not enter ClaimPartitionLease")
	}
	stopDone := make(chan error, 1)
	go func() { stopDone <- stopHeartbeat() }()
	cancel()
	<-heartbeatCtx.Done()
	close(leases.proceed)

	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("stopHeartbeat() error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stopHeartbeat() did not return")
	}
	runner.releasePartitionLease(ctx, nil)
	leases.commitLate()

	if leases.leaseHeld() {
		t.Fatal("lease held after release: an abandoned renewal committed late")
	}
}

// renewalFailingRepoDependencyLeaseManager grants the first claim and fails
// every renewal with err.
type renewalFailingRepoDependencyLeaseManager struct {
	mu     sync.Mutex
	claims int
	err    error
}

func (m *renewalFailingRepoDependencyLeaseManager) ClaimPartitionLease(
	context.Context, string, int, int, string, time.Duration,
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claims++
	if m.claims == 1 {
		return true, nil
	}
	return false, m.err
}

func (*renewalFailingRepoDependencyLeaseManager) ReleasePartitionLease(
	context.Context, string, int, int, string,
) error {
	return nil
}

// contextErrorRepoDependencyWriter fails the way a real backend does when the
// work context is cancelled under it.
type contextErrorRepoDependencyWriter struct{}

func (contextErrorRepoDependencyWriter) RetractEdges(
	ctx context.Context, _ string, _ []sharedintent.Row, _ string,
) error {
	<-ctx.Done()
	return ctx.Err()
}

func (contextErrorRepoDependencyWriter) WriteEdges(
	ctx context.Context, _ string, _ []sharedintent.Row, _ string,
) (sharedintent.WriteReport, error) {
	<-ctx.Done()
	return sharedintent.WriteReport{}, ctx.Err()
}

// A renewal that hits its own deadline is a lost heartbeat, not an exhausted
// cycle, whether the interrupted work reports the cancellation or not. A cycle
// that really runs out of time keeps the cycle_deadline label.
func TestRepoDependencyLeaseQuarantineReasonSeparatesHeartbeatFromCycleDeadline(t *testing.T) {
	t.Parallel()

	renewalDeadline := fmt.Errorf("claim partition lease: %w", context.DeadlineExceeded)
	heartbeatConfig := RepoDependencyProjectionRunnerConfig{
		LeaseTTL:              30 * time.Millisecond,
		CycleTimeout:          5 * time.Second,
		GraphQuiescenceBudget: time.Millisecond,
	}
	cycleConfig := RepoDependencyProjectionRunnerConfig{
		LeaseTTL:              time.Minute,
		CycleTimeout:          20 * time.Millisecond,
		GraphQuiescenceBudget: time.Millisecond,
	}
	for _, tc := range []struct {
		name       string
		config     RepoDependencyProjectionRunnerConfig
		renewalErr error
		writer     sharedintent.EdgeWriter
		// blockSelection interrupts the selection scan instead of the write.
		blockSelection bool
		want           string
	}{
		{"renewal deadline, work ignores cancel", heartbeatConfig, renewalDeadline, blockUntilContextDoneRepoDependencyWriter{}, false, "heartbeat_lost"},
		{"renewal deadline, work reports cancel", heartbeatConfig, renewalDeadline, contextErrorRepoDependencyWriter{}, false, "heartbeat_lost"},
		{"renewal deadline during selection", heartbeatConfig, renewalDeadline, contextErrorRepoDependencyWriter{}, true, "heartbeat_lost"},
		{"cycle deadline", cycleConfig, nil, contextErrorRepoDependencyWriter{}, false, "cycle_deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runner := validRepoDependencyQuarantineRunner(t)
			runner.LeaseManager = &renewalFailingRepoDependencyLeaseManager{err: tc.renewalErr}
			runner.EdgeWriter = tc.writer
			runner.Config = tc.config
			if tc.blockSelection {
				runner.IntentReader = blockingRepoDependencyIntentReader{}
			}

			_, err := runner.processOnce(context.Background(), time.Now().UTC())
			if got := repoDependencyLeaseQuarantineReason(err); got != tc.want {
				t.Fatalf("quarantine reason = %q, want %q (error %v)", got, tc.want, err)
			}
			if tc.renewalErr != nil && !errors.Is(err, tc.renewalErr) {
				t.Fatalf("processOnce() error = %v, want the renewal cause", err)
			}
		})
	}
}

// A tick that is ready together with a stop must not renew the lease: select
// picks among ready cases at random, and a renewal started after stop blocks
// stopHeartbeat and extends a quarantined lease by one more TTL (#12508).
func TestRepoDependencyLeaseRenewalSkipsTickReadyWithStop(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		cancel      bool
		closeDone   bool
		wantRenewal int
	}{
		{name: "not stopped renews", wantRenewal: 1},
		{name: "done closed", closeDone: true},
		{name: "context cancelled", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Repeat so a random select cannot pass by luck.
			for i := range 200 {
				leases := &shutdownRecordingRepoDependencyLeaseManager{claimed: true}
				runner := RepoDependencyProjectionRunner{LeaseManager: leases}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				ticks := make(chan time.Time, 1)
				ticks <- time.Time{}
				if tc.cancel {
					cancel()
				}
				if tc.closeDone {
					close(done)
				}
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					runner.renewLeaseOnTicks(ctx, done, ticks, func(err error) {
						t.Errorf("renewal failure = %v, want none", err)
					})
				}()
				if !tc.cancel && !tc.closeDone {
					deadline := time.Now().Add(5 * time.Second)
					for leases.claimCount() < 1 && time.Now().Before(deadline) {
						time.Sleep(time.Millisecond)
					}
					cancel()
				}
				<-stopped
				cancel()
				if got := leases.claimCount(); got != tc.wantRenewal {
					t.Fatalf("iteration %d: renewals = %d, want %d", i, got, tc.wantRenewal)
				}
			}
		})
	}
}

// A claim that fails during shutdown ends runSerial without a cycle failure,
// so the claim error needs its own line or no operator ever sees it (#12508).
func TestRepoDependencyProjectionRunnerWarnsOnClaimErrorAtShutdown(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	recorder := &shutdownRecordingRepoDependencyLeaseManager{claimErr: errAmbiguousRepoDependencyClaim}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.LeaseManager = cancelingRepoDependencyLeaseManager{recorder, cancel}
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	if err := runner.runSerial(ctx); err != nil {
		t.Fatalf("runSerial() error = %v, want nil", err)
	}
	for _, want := range []string{
		`"level":"WARN"`,
		"repo dependency partition lease claim failed during shutdown",
		errAmbiguousRepoDependencyClaim.Error(),
		`"domain"`, `"partition_id"`, `"partition_count"`, `"lease_owner"`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("shutdown claim-error log must carry %s:\n%s", want, logs.String())
		}
	}
}

// blockingClaimLeaseManager holds each claim until release closes, so a test
// can land a stop while a renewal is in flight.
type blockingClaimLeaseManager struct {
	shutdownRecordingRepoDependencyLeaseManager
	entered chan struct{}
	release chan struct{}
}

func (m *blockingClaimLeaseManager) ClaimPartitionLease(
	ctx context.Context, domain string, partitionID, partitionCount int, owner string, ttl time.Duration,
) (bool, error) {
	claimed, err := m.shutdownRecordingRepoDependencyLeaseManager.ClaimPartitionLease(
		ctx, domain, partitionID, partitionCount, owner, ttl)
	m.entered <- struct{}{}
	<-m.release
	return claimed, err
}

// A stop that lands after the loop's re-check cannot cancel the renewal it
// already started. What renewLeaseOnTicks guarantees is narrower: it does not
// return until that renewal finishes, and it starts no other one, so the
// heartbeat's stop function (which waits for the loop) returns only after the
// last renewal and before the caller releases the lease (#12508).
func TestRepoDependencyLeaseRenewalInFlightAtStopFinishesBeforeLoopReturns(t *testing.T) {
	t.Parallel()

	leases := &blockingClaimLeaseManager{
		shutdownRecordingRepoDependencyLeaseManager: shutdownRecordingRepoDependencyLeaseManager{claimed: true},
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	runner := RepoDependencyProjectionRunner{LeaseManager: leases}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	ticks := make(chan time.Time, 2)
	ticks <- time.Time{}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runner.renewLeaseOnTicks(ctx, done, ticks, func(err error) {
			t.Errorf("renewal failure = %v, want none", err)
		})
	}()

	<-leases.entered
	// Stop lands after the re-check, mid-renewal, with another tick queued.
	close(done)
	cancel()
	ticks <- time.Time{}
	select {
	case <-stopped:
		t.Fatal("loop returned while its renewal was still in flight")
	case <-time.After(50 * time.Millisecond):
	}

	close(leases.release)
	<-stopped
	if got := leases.claimCount(); got != 1 {
		t.Fatalf("renewals = %d, want 1 (none after the stop)", got)
	}
}
