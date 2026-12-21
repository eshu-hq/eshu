// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// steadyStateGatePlanner answers the initial synchronous schedule pass
// immediately and parks every later (steady-state) plan on a gate, so a test
// can hold derived-scope planning open while the maintenance loop must keep
// ticking. A nil gate parks until ctx ends. The planning loop calls it from
// one goroutine while the test goroutine reads the counters.
type steadyStateGatePlanner struct {
	calls     atomic.Int32
	exited    atomic.Int32
	sawCancel atomic.Bool
	entered   chan struct{}
	enterOnce sync.Once
	gate      chan struct{}
}

func (p *steadyStateGatePlanner) PlanTerraformStateWork(
	ctx context.Context,
	_ tfstate.PlanRequest,
) (workflow.Run, []workflow.WorkItem, error) {
	if p.calls.Add(1) == 1 {
		p.exited.Add(1)
		return workflow.Run{}, nil, nil
	}
	p.enterOnce.Do(func() { close(p.entered) })
	defer p.exited.Add(1)
	if p.gate != nil {
		select {
		case <-p.gate:
			return workflow.Run{}, nil, nil
		case <-ctx.Done():
			p.sawCancel.Store(true)
			return workflow.Run{}, nil, ctx.Err()
		}
	}
	<-ctx.Done()
	p.sawCancel.Store(true)
	return workflow.Run{}, nil, ctx.Err()
}

// steadyStateReapCountingStore counts reaps with an atomic and a notification
// channel instead of touching fakeStore internals, so the test observes
// maintenance ticks without racing the planning loop's store access.
type steadyStateReapCountingStore struct {
	*fakeStore
	reaps  atomic.Int32
	notify chan int
}

func (s *steadyStateReapCountingStore) ReapExpiredClaims(
	ctx context.Context,
	observedAt time.Time,
	limit int,
	requeueDelay time.Duration,
) ([]workflow.Claim, error) {
	n := int(s.reaps.Add(1))
	select {
	case s.notify <- n:
	default:
	}
	return s.fakeStore.ReapExpiredClaims(ctx, observedAt, limit, requeueDelay)
}

// steadyStatePlanningErrorStore fails the second collector reconciliation
// (the first steady-state planning tick) only after the maintenance loop is
// demonstrably blocked inside a reap pass, and parks later reaps on ctx.
type steadyStatePlanningErrorStore struct {
	*fakeStore
	reconcileCalls atomic.Int32
	reapCalls      atomic.Int32
	blocked        chan struct{}
	blockOnce      sync.Once
	reapSawCancel  atomic.Bool
	reconcileErr   error
}

func (s *steadyStatePlanningErrorStore) ReconcileCollectorInstances(
	ctx context.Context,
	observedAt time.Time,
	desired []workflow.DesiredCollectorInstance,
) error {
	if s.reconcileCalls.Add(1) >= 2 {
		select {
		case <-s.blocked:
			return s.reconcileErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.fakeStore.ReconcileCollectorInstances(ctx, observedAt, desired)
}

func (s *steadyStatePlanningErrorStore) ReapExpiredClaims(
	ctx context.Context,
	observedAt time.Time,
	limit int,
	requeueDelay time.Duration,
) ([]workflow.Claim, error) {
	if s.reapCalls.Add(1) >= 2 {
		s.blockOnce.Do(func() { close(s.blocked) })
		<-ctx.Done()
		s.reapSawCancel.Store(true)
		return nil, ctx.Err()
	}
	return s.fakeStore.ReapExpiredClaims(ctx, observedAt, limit, requeueDelay)
}

// steadyStateMaintenanceErrorStore fails the second reap (the first
// steady-state maintenance tick) only after the planner is demonstrably
// blocked, so the error path always races an in-flight sibling pass.
type steadyStateMaintenanceErrorStore struct {
	*fakeStore
	plannerBlocked <-chan struct{}
	reapCalls      atomic.Int32
	reapErr        error
}

func (s *steadyStateMaintenanceErrorStore) ReapExpiredClaims(
	ctx context.Context,
	observedAt time.Time,
	limit int,
	requeueDelay time.Duration,
) ([]workflow.Claim, error) {
	if s.reapCalls.Add(1) >= 2 {
		select {
		case <-s.plannerBlocked:
			return nil, s.reapErr
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.fakeStore.ReapExpiredClaims(ctx, observedAt, limit, requeueDelay)
}

// steadyStateIsolationService wires an active-mode coordinator around one
// claim-capable Terraform-state instance, the smallest config whose
// steady-state ticks reach a derived-scope planner.
func steadyStateIsolationService(
	store Store,
	planner TerraformStatePlanner,
	reconcileInterval, reapInterval, runReconcileInterval time.Duration,
	now time.Time,
) Service {
	return Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        reconcileInterval,
			ReapInterval:             reapInterval,
			RunReconcileInterval:     runReconcileInterval,
			ClaimLeaseTTL:            time.Minute,
			HeartbeatInterval:        20 * time.Second,
			ExpiredClaimLimit:        10,
			ExpiredClaimRequeueDelay: 5 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{{
				InstanceID:    "collector-tfstate-primary",
				CollectorKind: scope.CollectorTerraformState,
				Mode:          workflow.CollectorModeContinuous,
				Enabled:       true,
				Bootstrap:     true,
				ClaimsEnabled: true,
				Configuration: testServiceTerraformStateConfiguration(),
			}},
		},
		Store:                 store,
		Metrics:               &fakeMetrics{},
		TerraformStatePlanner: planner,
		Clock:                 func() time.Time { return now },
	}
}

// drainInts drops every notification already queued, so the caller counts
// only ticks that fire after the drain.
func drainInts(ch <-chan int) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// waitForInts fails the test unless want notifications arrive before the
// timeout; what names the ticks for the failure message.
func waitForInts(t *testing.T, ch <-chan int, want int, timeout time.Duration, what string) {
	t.Helper()
	deadline := time.After(timeout)
	for i := 0; i < want; i++ {
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("timed out waiting for %d %s (got %d)", want, what, i)
		}
	}
}

// TestServiceRunReapsExpiredClaimsWhileDerivedScopePlanningBlocks proves
// #13137: while a steady-state derived-scope plan is parked, expired-claim
// reaping and workflow-run reconciliation keep ticking instead of starving
// behind the planner on one single-threaded select loop.
func TestServiceRunReapsExpiredClaimsWhileDerivedScopePlanningBlocks(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	inner := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceTerraformStateInstance(now)},
	}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(inner) })
	store := &steadyStateReapCountingStore{fakeStore: inner, notify: make(chan int, 4096)}
	planner := &steadyStateGatePlanner{entered: make(chan struct{}), gate: make(chan struct{})}
	runReconciled := make(chan int, 4096)
	inner.runReconcileHook = func(count int) {
		select {
		case runReconciled <- count:
		default:
		}
	}
	service := steadyStateIsolationService(store, planner, 5*time.Millisecond, 5*time.Millisecond, 5*time.Millisecond, now)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- service.Run(ctx) }()

	// Wait until a steady-state planning tick parks inside the planner...
	select {
	case <-planner.entered:
	case err := <-runErr:
		t.Fatalf("Run() returned %v before steady-state planning started", err)
	case <-time.After(10 * time.Second):
		t.Fatal("steady-state planning never started")
	}
	// ...then require maintenance to keep ticking while the gate stays shut.
	drainInts(store.notify)
	drainInts(runReconciled)
	waitForInts(t, store.notify, 2, 10*time.Second, "expired-claim reaps while planning is blocked")
	waitForInts(t, runReconciled, 2, 10*time.Second, "workflow-run reconciliations while planning is blocked")
	if got := planner.exited.Load(); got != 1 {
		t.Fatalf("planner exits = %d, want 1 (only the initial pass): reaps must fire while planning is still blocked", got)
	}

	close(planner.gate)
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return after the planning gate opened")
	}
	if got := planner.calls.Load(); got < 2 {
		t.Fatalf("planner calls = %d, want at least 2 (initial plus a steady-state tick)", got)
	}
}

// TestServiceRunPlanningErrorCancelsBlockedMaintenance proves the #13137
// fail-fast path: when steady-state planning fails while a maintenance pass
// is blocked, Run cancels the sibling loop, waits for both loops to exit, and
// returns the planning error instead of hanging.
func TestServiceRunPlanningErrorCancelsBlockedMaintenance(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 21, 12, 5, 0, 0, time.UTC)
	inner := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceTerraformStateInstance(now)},
	}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(inner) })
	store := &steadyStatePlanningErrorStore{
		fakeStore:    inner,
		blocked:      make(chan struct{}),
		reconcileErr: errors.New("boom"),
	}
	service := steadyStateIsolationService(store, &fakeTerraformStatePlanner{}, 5*time.Millisecond, 5*time.Millisecond, time.Hour, now)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- service.Run(ctx) }()

	select {
	case err := <-runErr:
		if err == nil || err.Error() != "reconcile collector instances: boom" {
			t.Fatalf("Run() error = %v, want reconcile collector instances: boom", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return: a planning error left blocked maintenance hanging")
	}
	if !store.reapSawCancel.Load() {
		t.Fatal("blocked reap pass never saw cancellation: Run did not cancel the sibling loop")
	}
}

// TestServiceRunMaintenanceErrorCancelsBlockedPlanning proves the other #13137
// fail-fast direction: when steady-state maintenance fails while planning is
// blocked, Run cancels the planner's pass, waits for both loops to exit, and
// returns the maintenance error instead of hanging.
func TestServiceRunMaintenanceErrorCancelsBlockedPlanning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 21, 12, 10, 0, 0, time.UTC)
	inner := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceTerraformStateInstance(now)},
	}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(inner) })
	planner := &steadyStateGatePlanner{entered: make(chan struct{})}
	store := &steadyStateMaintenanceErrorStore{
		fakeStore:      inner,
		plannerBlocked: planner.entered,
		reapErr:        errors.New("boom"),
	}
	service := steadyStateIsolationService(store, planner, 5*time.Millisecond, 5*time.Millisecond, time.Hour, now)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- service.Run(ctx) }()

	select {
	case err := <-runErr:
		if err == nil || err.Error() != "reap expired claims: boom" {
			t.Fatalf("Run() error = %v, want reap expired claims: boom", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return: a maintenance error left blocked planning hanging")
	}
	if !planner.sawCancel.Load() {
		t.Fatal("blocked planner never saw cancellation: Run did not cancel the sibling loop")
	}
}
