// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

// TestActiveMaintenanceRetiresNonClaimingBeforeReconcile proves #12884:
// active maintenance retires never-claimed pending items for non-claiming
// instances before running workflow run reconciliation, so paused instances
// close their runs on the same pass instead of stalling coordinator health.
func TestActiveMaintenanceRetiresNonClaimingBeforeReconcile(t *testing.T) {
	t.Parallel()

	order := make([]string, 0, 3)
	store := &fakeStore{retireNonClaimingCount: 2}
	store.retireNonClaimingHook = func() { order = append(order, "retire_nonclaiming") }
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
	if store.retireNonClaimingCalls != 1 {
		t.Fatalf("retireNonClaimingCalls = %d, want 1", store.retireNonClaimingCalls)
	}
	if len(order) != 3 || order[0] != "retire_nonclaiming" || order[1] != "expire_stale" || order[2] != "reconcile_runs" {
		t.Fatalf("call order = %v, want [retire_nonclaiming expire_stale reconcile_runs]", order)
	}
}

func TestActiveMaintenancePropagatesRetireNonClaimingError(t *testing.T) {
	t.Parallel()

	boom := errors.New("retire failed")
	store := &fakeStore{retireNonClaimingErr: boom}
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
	if store.retireNonClaimingCalls != 0 {
		t.Fatalf("dark mode called RetireUnclaimedNonClaimingWorkItems %d times, want 0", store.retireNonClaimingCalls)
	}
}
