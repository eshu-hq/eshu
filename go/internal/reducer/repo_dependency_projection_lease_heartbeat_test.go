// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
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
	runner.releasePartitionLease(ctx)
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
