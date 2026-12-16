// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type startupOrderRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *startupOrderRecorder) record(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *startupOrderRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

type startupOrderStore struct {
	*fakeStore
	recorder *startupOrderRecorder
}

func (s *startupOrderStore) ReconcileCollectorInstances(
	ctx context.Context,
	observedAt time.Time,
	desired []workflow.DesiredCollectorInstance,
) error {
	s.recorder.record("reconcile_instances")
	return s.fakeStore.ReconcileCollectorInstances(ctx, observedAt, desired)
}

func (s *startupOrderStore) ReapExpiredClaims(
	ctx context.Context,
	observedAt time.Time,
	limit int,
	requeueDelay time.Duration,
) ([]workflow.Claim, error) {
	s.recorder.record("reap_expired_claims")
	return s.fakeStore.ReapExpiredClaims(ctx, observedAt, limit, requeueDelay)
}

func (s *startupOrderStore) RetireUnclaimedNonClaimingWorkItems(ctx context.Context, observedAt time.Time) (int, error) {
	s.recorder.record("retire_nonclaiming")
	return s.fakeStore.RetireUnclaimedNonClaimingWorkItems(ctx, observedAt)
}

func (s *startupOrderStore) ReconcileWorkflowRuns(ctx context.Context, observedAt time.Time) (int, error) {
	s.recorder.record("reconcile_runs")
	return s.fakeStore.ReconcileWorkflowRuns(ctx, observedAt)
}

type startupOrderTerraformStatePlanner struct {
	recorder *startupOrderRecorder
	delegate *fakeTerraformStatePlanner
}

func (p *startupOrderTerraformStatePlanner) PlanTerraformStateWork(
	ctx context.Context,
	request tfstate.PlanRequest,
) (workflow.Run, []workflow.WorkItem, error) {
	p.recorder.record("plan_terraform_state")
	return p.delegate.PlanTerraformStateWork(ctx, request)
}

// TestServiceRunActiveModeRunsMaintenanceBeforeDerivedScopePlanning proves #12902:
// on startup in active mode, collector instance reconciliation is followed
// immediately by expired-claim reaping, unclaimed non-claiming work-item
// retirement, and workflow-run reconciliation BEFORE any derived-scope planner
// runs, so slow planning cannot delay control-plane startup recovery.
func TestServiceRunActiveModeRunsMaintenanceBeforeDerivedScopePlanning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 16, 11, 0, 0, 0, time.UTC)
	recorder := &startupOrderRecorder{}
	baseStore := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceTerraformStateInstance(now)},
	}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(baseStore) })
	store := &startupOrderStore{fakeStore: baseStore, recorder: recorder}
	planner := &startupOrderTerraformStatePlanner{
		recorder: recorder,
		delegate: &fakeTerraformStatePlanner{},
	}
	metrics := &fakeMetrics{}

	service := Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        time.Hour,
			ReapInterval:             time.Hour,
			RunReconcileInterval:     time.Hour,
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
		Metrics:               metrics,
		TerraformStatePlanner: planner,
		Clock:                 func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	wantOrder := []string{
		"reconcile_instances",
		"reap_expired_claims",
		"retire_nonclaiming",
		"reconcile_runs",
		"plan_terraform_state",
	}
	if got := recorder.snapshot(); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("startup call order = %v, want %v", got, wantOrder)
	}
	if got, want := len(metrics.observations), 1; got != want {
		t.Fatalf("reconcile metric observations = %d, want %d", got, want)
	}
	if got, want := metrics.observations[0].Outcome, reconcileOutcomeSuccess; got != want {
		t.Fatalf("reconcile metric outcome = %q, want %q", got, want)
	}
}

// TestServiceRunDarkModeSkipsMaintenanceAndDerivedScopePlanning proves that
// dark mode still reconciles desired collector instances and skips expired-claim
// reaping, non-claiming retirement, workflow-run reconciliation, and planning.
func TestServiceRunDarkModeSkipsMaintenanceAndDerivedScopePlanning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 16, 11, 5, 0, 0, time.UTC)
	recorder := &startupOrderRecorder{}
	baseStore := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceTerraformStateInstance(now)},
	}
	t.Cleanup(func() { fakeRetireNonClaimingStates.Delete(baseStore) })
	store := &startupOrderStore{fakeStore: baseStore, recorder: recorder}
	planner := &startupOrderTerraformStatePlanner{
		recorder: recorder,
		delegate: &fakeTerraformStatePlanner{},
	}
	metrics := &fakeMetrics{}

	service := Service{
		Config: Config{
			DeploymentMode:    deploymentModeDark,
			ClaimsEnabled:     true,
			ReconcileInterval: time.Hour,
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
		Metrics:               metrics,
		TerraformStatePlanner: planner,
		Clock:                 func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run(dark) error = %v, want nil", err)
	}

	wantOrder := []string{"reconcile_instances"}
	if got := recorder.snapshot(); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("dark-mode startup call order = %v, want %v", got, wantOrder)
	}
	if got, want := len(metrics.observations), 1; got != want {
		t.Fatalf("reconcile metric observations = %d, want %d", got, want)
	}
	if got, want := metrics.observations[0].Outcome, reconcileOutcomeSuccess; got != want {
		t.Fatalf("reconcile metric outcome = %q, want %q", got, want)
	}
}
