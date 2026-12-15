// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type blockingClaimedSource struct {
	startOnce   sync.Once
	started     chan struct{}
	observedErr atomic.Pointer[error]
	causeErr    atomic.Pointer[error]
}

func (s *blockingClaimedSource) NextClaimed(ctx context.Context, _ workflow.WorkItem) (CollectedGeneration, bool, error) {
	s.startOnce.Do(func() {
		if s.started != nil {
			close(s.started)
		}
	})
	<-ctx.Done()
	err := ctx.Err()
	cause := context.Cause(ctx)
	s.observedErr.Store(&err)
	s.causeErr.Store(&cause)
	return CollectedGeneration{}, false, err
}

type waitingClaimedSource struct {
	release   <-chan struct{}
	collected CollectedGeneration
	ctxErr    atomic.Pointer[error]
}

func (s *waitingClaimedSource) NextClaimed(ctx context.Context, _ workflow.WorkItem) (CollectedGeneration, bool, error) {
	select {
	case <-s.release:
		return s.collected, true, nil
	case <-ctx.Done():
		err := ctx.Err()
		s.ctxErr.Store(&err)
		return CollectedGeneration{}, false, err
	}
}

// TestClaimedServiceHeartbeatFailureCancelsClaimContextWithLeaseLost proves
// that a background heartbeat failure during NextClaimed immediately cancels
// the claim context with ErrClaimLeaseLost, logs a bounded WARN, increments
// eshu_dp_workflow_claim_lease_lost_total, and cleanly handles fenced
// FailClaimRetryable rejections without crashing the poll loop.
func TestClaimedServiceHeartbeatFailureCancelsClaimContextWithLeaseLost(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	var hbCalls atomic.Int32
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			// 1: initial heartbeat, 2: dispatch lease grant, 3: background lease lost
			if hbCalls.Add(1) >= 3 {
				return workflow.ErrClaimRejected
			}
			return nil
		},
		retryableFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return workflow.ErrClaimRejected
		},
	}

	source := &blockingClaimedSource{started: make(chan struct{})}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	service := testClaimedService(now, claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.ClaimLeaseTTL = 200 * time.Millisecond
	service.HeartbeatInterval = 25 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst
	service.Logger = logger

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil (fenced claim dropped cleanly)", err)
	}
	causePtr := source.causeErr.Load()
	if causePtr == nil || !errors.Is(*causePtr, ErrClaimLeaseLost) {
		t.Fatalf("context.Cause(claimCtx) = %v, want errors.Is(_, ErrClaimLeaseLost)", causePtr)
	}
	if !errors.Is(*causePtr, workflow.ErrClaimRejected) {
		t.Fatalf("context.Cause(claimCtx) = %v, want wrapped workflow.ErrClaimRejected", *causePtr)
	}
	if !strings.Contains(logs.String(), "claim heartbeat failed; canceling active claim") {
		t.Fatalf("logs missing lease-loss WARN: %s", logs.String())
	}

	assertClaimLeaseLostCount(t, reader, "fenced", 1)
}

type completeHookClaimStore struct {
	*stubClaimStore
	onComplete func()
}

func (s *completeHookClaimStore) CompleteClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	err := s.stubClaimStore.CompleteClaim(ctx, mutation)
	if s.onComplete != nil {
		s.onComplete()
	}
	return err
}

// TestClaimedServiceHungHeartbeatCancelsAtLocalLeaseDeadline proves P1 (#12854):
// when HeartbeatClaim hangs (e.g. half-open Postgres TCP socket), the local
// lease-expiry watchdog bounds the RPC context, cancels claimCtx with
// ErrClaimLeaseLost at ClaimLeaseTTL (well before a long MaxExecutionDuration),
// emits eshu_dp_workflow_claim_lease_lost_total{outcome="heartbeat_error"} = 1,
// and unblocks every hung HeartbeatClaim call cleanly with no goroutine leak.
func TestClaimedServiceHungHeartbeatCancelsAtLocalLeaseDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader, inst := newTestHeartbeatInstruments(t)

	var hbCalls, hungStarted, hungReturned atomic.Int32
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(hbCtx context.Context, _ workflow.ClaimMutation) error {
			// 1: initial heartbeat, 2: dispatch lease grant, 3+: hung socket
			if hbCalls.Add(1) < 3 {
				return nil
			}
			hungStarted.Add(1)
			defer hungReturned.Add(1)
			<-hbCtx.Done()
			return hbCtx.Err()
		},
		retryableFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return nil
		},
	}

	source := &blockingClaimedSource{started: make(chan struct{})}
	logs := &bytes.Buffer{}
	service := testClaimedService(now, claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.ClaimLeaseTTL = 200 * time.Millisecond
	service.HeartbeatInterval = 40 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst
	service.Logger = slog.New(slog.NewJSONHandler(logs, nil))

	started := time.Now()
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	elapsed := time.Since(started)
	if elapsed > 2*time.Second {
		t.Fatalf("Run() took %s on hung heartbeat, want prompt cancel near 200ms ClaimLeaseTTL", elapsed)
	}
	causePtr := source.causeErr.Load()
	if causePtr == nil || !errors.Is(*causePtr, ErrClaimLeaseLost) {
		t.Fatalf("context.Cause(claimCtx) = %v, want errors.Is(_, ErrClaimLeaseLost)", causePtr)
	}
	if !errors.Is(*causePtr, context.DeadlineExceeded) {
		t.Fatalf("context.Cause(claimCtx) = %v, want wrapped context.DeadlineExceeded", *causePtr)
	}
	if gotStarted, gotReturned := hungStarted.Load(), hungReturned.Load(); gotStarted == 0 || gotStarted != gotReturned {
		t.Fatalf("hung HeartbeatClaim calls started=%d returned=%d, want >0 and equal (no goroutine leak)", gotStarted, gotReturned)
	}
	if !strings.Contains(logs.String(), "claim heartbeat failed; canceling active claim") {
		t.Fatalf("logs missing lease-loss WARN: %s", logs.String())
	}
	assertClaimLeaseLostCount(t, reader, "heartbeat_error", 1)
	assertClaimLeaseLostCount(t, reader, "fenced", 0)
}

// TestClaimedServiceTransientHeartbeatErrorRetriesAndCompletes proves P2
// (#12854): a single transient non-fenced heartbeat error while the local lease
// is still valid logs a bounded WARN and retries on subsequent ticks instead of
// killing the active claim.
func TestClaimedServiceTransientHeartbeatErrorRetriesAndCompletes(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader, inst := newTestHeartbeatInstruments(t)

	recovered := make(chan struct{})
	var recoverOnce sync.Once
	var hbCalls atomic.Int32
	baseStore := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			n := hbCalls.Add(1)
			// 1: initial, 2: dispatch grant, 3: transient blip, 4+: healthy renewal
			if n == 3 {
				return errors.New("transient postgres connection reset")
			}
			if n >= 4 {
				recoverOnce.Do(func() { close(recovered) })
			}
			return nil
		},
	}
	store := &completeHookClaimStore{
		stubClaimStore: baseStore,
		onComplete:     cancel,
	}

	source := &waitingClaimedSource{
		release:   recovered,
		collected: FactsFromSlice(testScope(), testGeneration(now), testFacts(now)),
	}
	committer := &stubClaimedCommitter{}
	logs := &bytes.Buffer{}
	service := testClaimedService(now, claim, scope.CollectorGit, baseStore, source, committer)
	service.ControlStore = store
	service.ClaimLeaseTTL = 300 * time.Millisecond
	service.HeartbeatInterval = 30 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst
	service.Logger = slog.New(slog.NewJSONHandler(logs, nil))

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got := source.ctxErr.Load(); got != nil {
		t.Fatalf("claimCtx canceled with %v, want active claim to survive transient error", *got)
	}
	if baseStore.completeCalls != 1 {
		t.Fatalf("CompleteClaim calls = %d, want 1 (retryable=%d, terminal=%d)",
			baseStore.completeCalls, baseStore.retryableFailCalls, baseStore.terminalFailCalls)
	}
	if committer.claimedCalls != 1 {
		t.Fatalf("claimed commits = %d, want 1", committer.claimedCalls)
	}
	if !strings.Contains(logs.String(), "claim heartbeat transient error; retrying before lease expiry") {
		t.Fatalf("logs missing transient heartbeat retry WARN: %s", logs.String())
	}
	assertClaimLeaseLostCount(t, reader, "heartbeat_error", 0)
	assertClaimLeaseLostCount(t, reader, "fenced", 0)
}

// TestClaimedServiceRepeatedTransientHeartbeatErrorsCancelAtLeaseExpiry proves
// that repeated non-fenced heartbeat errors retry while the lease is valid and
// cancel claimCtx promptly with ErrClaimLeaseLost when ClaimLeaseTTL elapses.
func TestClaimedServiceRepeatedTransientHeartbeatErrorsCancelAtLeaseExpiry(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader, inst := newTestHeartbeatInstruments(t)

	transientErr := errors.New("persistent postgres outage")
	var hbCalls, failedCalls atomic.Int32
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			if hbCalls.Add(1) < 3 {
				return nil
			}
			failedCalls.Add(1)
			return transientErr
		},
		retryableFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return nil
		},
	}

	source := &blockingClaimedSource{started: make(chan struct{})}
	logs := &bytes.Buffer{}
	service := testClaimedService(now, claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.ClaimLeaseTTL = 200 * time.Millisecond
	service.HeartbeatInterval = 35 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst
	service.Logger = slog.New(slog.NewJSONHandler(logs, nil))

	started := time.Now()
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	elapsed := time.Since(started)
	if elapsed < 150*time.Millisecond {
		t.Fatalf("Run() canceled after only %s, want retries until ~200ms ClaimLeaseTTL elapses", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Run() took %s, want prompt cancel at 200ms ClaimLeaseTTL", elapsed)
	}
	if got := failedCalls.Load(); got < 2 {
		t.Fatalf("failed background heartbeat attempts = %d, want >= 2 retries before lease expiry", got)
	}
	causePtr := source.causeErr.Load()
	if causePtr == nil || !errors.Is(*causePtr, ErrClaimLeaseLost) {
		t.Fatalf("context.Cause(claimCtx) = %v, want errors.Is(_, ErrClaimLeaseLost)", causePtr)
	}
	if !errors.Is(*causePtr, transientErr) {
		t.Fatalf("context.Cause(claimCtx) = %v, want wrapped transient heartbeat error", *causePtr)
	}
	assertClaimLeaseLostCount(t, reader, "heartbeat_error", 1)
	assertClaimLeaseLostCount(t, reader, "fenced", 0)
}

// TestClaimedServiceHeartbeatRenewalExtendsLocalLeaseDeadline proves that
// successful background renewals advance the local lease watchdog past
// ClaimLeaseTTL so a healthy claim running >2x TTL completes cleanly (#12854).
func TestClaimedServiceHeartbeatRenewalExtendsLocalLeaseDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader, inst := newTestHeartbeatInstruments(t)
	var hbCalls atomic.Int32
	baseStore := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			hbCalls.Add(1)
			return nil
		},
	}
	store := &completeHookClaimStore{stubClaimStore: baseStore, onComplete: cancel}

	release := make(chan struct{})
	time.AfterFunc(360*time.Millisecond, func() { close(release) })
	source := &waitingClaimedSource{
		release:   release,
		collected: FactsFromSlice(testScope(), testGeneration(now), testFacts(now)),
	}
	committer := &stubClaimedCommitter{}
	service := testClaimedService(now, claim, scope.CollectorGit, baseStore, source, committer)
	service.ControlStore = store
	service.ClaimLeaseTTL = 150 * time.Millisecond
	service.HeartbeatInterval = 25 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got := source.ctxErr.Load(); got != nil {
		t.Fatalf("claimCtx canceled with %v despite continuous successful renewals", *got)
	}
	if got := hbCalls.Load(); got < 6 {
		t.Fatalf("heartbeat calls = %d, want >= 6 across >2x ClaimLeaseTTL", got)
	}
	if baseStore.completeCalls != 1 || committer.claimedCalls != 1 {
		t.Fatalf("complete=%d commit=%d, want 1/1", baseStore.completeCalls, committer.claimedCalls)
	}
	assertClaimLeaseLostCount(t, reader, "heartbeat_error", 0)
	assertClaimLeaseLostCount(t, reader, "fenced", 0)
}

// TestClaimedServiceWatchdogFiresBetweenHeartbeatTicks proves the local lease
// watchdog cancels claimCtx at ClaimLeaseTTL instead of waiting for a later
// heartbeat tick when HeartbeatInterval is close to ClaimLeaseTTL (#12854).
func TestClaimedServiceWatchdogFiresBetweenHeartbeatTicks(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader, inst := newTestHeartbeatInstruments(t)
	var hbCalls atomic.Int32
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			if hbCalls.Add(1) < 3 {
				return nil
			}
			return errors.New("temporary db outage")
		},
		retryableFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return nil
		},
	}

	source := &blockingClaimedSource{started: make(chan struct{})}
	service := testClaimedService(now, claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.ClaimLeaseTTL = 180 * time.Millisecond
	service.HeartbeatInterval = 130 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst

	started := time.Now()
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if elapsed := time.Since(started); elapsed > 245*time.Millisecond {
		t.Fatalf("Run() took %s, want watchdog cancel at ~180ms TTL before 260ms second tick", elapsed)
	}
	causePtr := source.causeErr.Load()
	if causePtr == nil || !errors.Is(*causePtr, ErrClaimLeaseLost) {
		t.Fatalf("context.Cause(claimCtx) = %v, want errors.Is(_, ErrClaimLeaseLost)", causePtr)
	}
	assertClaimLeaseLostCount(t, reader, "heartbeat_error", 1)
	assertClaimLeaseLostCount(t, reader, "fenced", 0)
}

func newTestHeartbeatInstruments(t *testing.T) (*sdkmetric.ManualReader, *telemetry.Instruments) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return reader, inst
}

func assertClaimLeaseLostCount(t *testing.T, reader *sdkmetric.ManualReader, outcome string, want int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_workflow_claim_lease_lost_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value("outcome"); ok && v.AsString() == outcome {
					got += dp.Value
				}
			}
		}
	}
	if got != want {
		t.Fatalf("eshu_dp_workflow_claim_lease_lost_total{outcome=%s} = %d, want %d", outcome, got, want)
	}
}
