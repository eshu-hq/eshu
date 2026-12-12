// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"sync"
	"testing"
	"time"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// TestProcessPartitionOnceOrderlyStopDoesNotMisreportInFlightRenewalCancellation
// is the worker.ProcessPartitionOnce half of this file; the code-call half moved to
// [projection] (code/call/projection/lease_heartbeat_orderly_stop_test.go)
// with the runner (issue #6061).
func TestProcessPartitionOnceOrderlyStopDoesNotMisreportInFlightRenewalCancellation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.August, 7, 12, 0, 0, 0, time.UTC)
	reader := &stubSharedIntentReader{pending: []sharedintent.Row{
		{
			IntentID:         "intent-shared-cancel",
			ProjectionDomain: "platform_infra",
			PartitionKey:     "pk-a",
			ScopeID:          "scope-a",
			AcceptanceUnitID: "repo-a",
			RepositoryID:     "repo-a",
			SourceRunID:      "run-1",
			GenerationID:     "gen-1",
			Payload:          map[string]any{"platform_id": "p1", "action": "upsert"},
			CreatedAt:        now,
		},
	}}
	leases := newInFlightCancellationLeaseManager()
	cfg := worker.PartitionProcessorConfig{
		Domain:         "platform_infra",
		PartitionID:    0,
		PartitionCount: 1,
		LeaseOwner:     "worker-1",
		LeaseTTL:       2 * time.Millisecond,
		BatchLimit:     10,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := worker.ProcessPartitionOnce(
		ctx,
		now,
		cfg,
		leases,
		reader,
		waitForLeaseRenewalWriter{renewalStarted: leases.renewalStarted, workCtxs: leases.workCtxs},
		acceptedGenerationFixed("gen-1", true),
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("worker.ProcessPartitionOnce() error = %v, want nil after orderly stop cancels an in-flight renewal", err)
	}
	if !result.LeaseAcquired {
		t.Fatal("LeaseAcquired = false, want true")
	}
	if !leases.wasReleased() {
		t.Fatal("partition lease was not released")
	}
}

// inFlightCancellationLeaseManager grants the initial claim, then holds
// the first renewal in flight until the lease context the work received
// is done, and fails it with context.DeadlineExceeded. Since #12560 a
// renewal runs on a shutdown-surviving bounded context, so an orderly stop
// cannot cancel it mid-statement: the heartbeat stop waits for it, and an
// error that lands after stop is dropped because the cycle has finished
// and its owner-scoped release follows. The renewalStarted close is a
// happens-before signal: production work cannot complete until a renewal
// is genuinely in flight. No timer decides the order.
type inFlightCancellationLeaseManager struct {
	mu             sync.Mutex
	claimCount     int
	released       bool
	renewalStarted chan struct{}
	renewalOnce    sync.Once
	workCtxs       chan context.Context
}

func newInFlightCancellationLeaseManager() *inFlightCancellationLeaseManager {
	return &inFlightCancellationLeaseManager{
		renewalStarted: make(chan struct{}),
		workCtxs:       make(chan context.Context, 1),
	}
}

func (m *inFlightCancellationLeaseManager) ClaimPartitionLease(
	ctx context.Context,
	_ string,
	_ int,
	_ int,
	_ string,
	_ time.Duration,
) (bool, error) {
	m.mu.Lock()
	m.claimCount++
	claimCount := m.claimCount
	m.mu.Unlock()
	if claimCount == 1 {
		return true, nil
	}

	m.renewalOnce.Do(func() { close(m.renewalStarted) })
	select {
	case workCtx := <-m.workCtxs:
		<-workCtx.Done()
		return false, context.DeadlineExceeded
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (m *inFlightCancellationLeaseManager) ReleasePartitionLease(
	context.Context,
	string,
	int,
	int,
	string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.released = true
	return nil
}

func (m *inFlightCancellationLeaseManager) wasReleased() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.released
}

// waitForLeaseRenewalWriter hands the lease context it receives to the
// lease manager, then completes the write once a renewal is in flight.
type waitForLeaseRenewalWriter struct {
	renewalStarted <-chan struct{}
	workCtxs       chan<- context.Context
}

func (w waitForLeaseRenewalWriter) RetractEdges(
	context.Context,
	string,
	[]sharedintent.Row,
	string,
) error {
	return nil
}

func (w waitForLeaseRenewalWriter) WriteEdges(
	ctx context.Context,
	_ string,
	_ []sharedintent.Row,
	_ string,
) (sharedintent.WriteReport, error) {
	select {
	case w.workCtxs <- ctx:
	default:
	}
	select {
	case <-w.renewalStarted:
		return sharedintent.WriteReport{}, nil
	case <-ctx.Done():
		return sharedintent.WriteReport{}, ctx.Err()
	}
}
