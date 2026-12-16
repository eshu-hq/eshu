// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

type fakeRetireNonClaimingState struct {
	mu    sync.Mutex
	calls int
	count int
	err   error
	hook  func()
}

var fakeRetireNonClaimingStates sync.Map // map[*fakeStore]*fakeRetireNonClaimingState

func (f *fakeStore) retireNonClaimingState() *fakeRetireNonClaimingState {
	if state, ok := fakeRetireNonClaimingStates.Load(f); ok {
		return state.(*fakeRetireNonClaimingState)
	}
	fresh := &fakeRetireNonClaimingState{}
	actual, _ := fakeRetireNonClaimingStates.LoadOrStore(f, fresh)
	return actual.(*fakeRetireNonClaimingState)
}

func (f *fakeStore) RetireUnclaimedNonClaimingWorkItems(_ context.Context, _ time.Time) (int, error) {
	state := f.retireNonClaimingState()
	state.mu.Lock()
	state.calls++
	hook := state.hook
	err := state.err
	count := state.count
	state.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return 0, err
	}
	return count, nil
}

// TestActiveMaintenanceRetiresNonClaimingBeforeReconcile proves #12884:
// active maintenance retires never-claimed pending items for non-claiming
// instances before running workflow run reconciliation, so paused instances
// close their runs on the same pass instead of stalling coordinator health.
func TestActiveMaintenanceRetiresNonClaimingBeforeReconcile(t *testing.T) {
	t.Parallel()

	order := make([]string, 0, 3)
	store := &fakeStore{}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(store) })
	state := store.retireNonClaimingState()
	state.count = 2
	state.hook = func() { order = append(order, "retire_nonclaiming") }
	store.expireHook = func() { order = append(order, "expire_stale") }
	store.runReconcileHook = func(int) { order = append(order, "reconcile_runs") }

	service := Service{
		Config: Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
		}.withDefaults(),
		Store:  store,
		Logger: slog.Default(),
		Clock:  func() time.Time { return time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC) },
	}
	if err := service.runActiveMaintenance(context.Background()); err != nil {
		t.Fatalf("runActiveMaintenance() error = %v, want nil", err)
	}
	if state.calls != 1 {
		t.Fatalf("retireNonClaimingCalls = %d, want 1", state.calls)
	}
	if len(order) != 3 || order[0] != "retire_nonclaiming" || order[1] != "expire_stale" || order[2] != "reconcile_runs" {
		t.Fatalf("call order = %v, want [retire_nonclaiming expire_stale reconcile_runs]", order)
	}
}

func TestActiveMaintenancePropagatesRetireNonClaimingError(t *testing.T) {
	t.Parallel()

	boom := errors.New("retire failed")
	store := &fakeStore{}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(store) })
	store.retireNonClaimingState().err = boom
	service := Service{
		Config: Config{DeploymentMode: deploymentModeActive, ClaimsEnabled: true}.withDefaults(),
		Store:  store,
	}
	err := service.runActiveMaintenance(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("runActiveMaintenance() error = %v, want wrapped %v", err, boom)
	}
}

func TestServiceRunSkipsNonClaimingRetirementInDarkMode(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	store := &fakeStore{}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(store) })
	service := Service{
		Config: Config{
			DeploymentMode:    deploymentModeDark,
			ReconcileInterval: time.Hour,
		}.withDefaults(),
		Store: store,
		Clock: func() time.Time {
			cancel()
			return time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC)
		},
	}
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run(dark) error = %v, want nil", err)
	}
	if got := store.retireNonClaimingState().calls; got != 0 {
		t.Fatalf("dark mode called RetireUnclaimedNonClaimingWorkItems %d times, want 0", got)
	}
}
