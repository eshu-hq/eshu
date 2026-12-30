// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

type stubCompositeMember struct {
	kind         scope.CollectorKind
	seenAllCount int
	runs         []PlannedRun
	err          error
}

func (s *stubCompositeMember) CollectorKind() scope.CollectorKind { return s.kind }

func (s *stubCompositeMember) Plan(_ context.Context, input PlanInput) ([]PlannedRun, error) {
	s.seenAllCount = len(input.AllInstances)
	return s.runs, s.err
}

type stubTickReconciler struct {
	calls int
	seen  int
	err   error
}

func (s *stubTickReconciler) ReconcileTick(_ context.Context, allInstances []workflow.CollectorInstance, _ time.Time) error {
	s.calls++
	s.seen = len(allInstances)
	return s.err
}

type stubTickClaimPlane struct {
	instances []workflow.CollectorInstance
}

func (s *stubTickClaimPlane) ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error) {
	return append([]workflow.CollectorInstance(nil), s.instances...), nil
}

func (s *stubTickClaimPlane) ListRuns(context.Context, workflow.RunStatus, int, string) (claimplane.RunPage, error) {
	return claimplane.RunPage{}, nil
}

func (s *stubTickClaimPlane) CreateRun(context.Context, workflow.Run) error { return nil }

func (s *stubTickClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	return len(items), nil
}

func TestCompositeFamilyPlannerMergesAndValidates(t *testing.T) {
	t.Parallel()
	if _, err := NewCompositeFamilyPlanner("", &stubCompositeMember{kind: scope.CollectorScannerWorker}); err == nil {
		t.Fatal("blank collector kind succeeded, want error")
	}
	if _, err := NewCompositeFamilyPlanner(scope.CollectorScannerWorker); err == nil {
		t.Fatal("empty planners succeeded, want error")
	}
	if _, err := NewCompositeFamilyPlanner(scope.CollectorScannerWorker, &stubCompositeMember{kind: scope.CollectorAWS}); err == nil {
		t.Fatal("mismatched kind succeeded, want error")
	}

	first := &stubCompositeMember{
		kind: scope.CollectorScannerWorker,
		runs: []PlannedRun{{Run: workflow.Run{RunID: "run-1"}}},
	}
	second := &stubCompositeMember{
		kind: scope.CollectorScannerWorker,
		runs: []PlannedRun{{Run: workflow.Run{RunID: "run-2"}}},
	}
	composite, err := NewCompositeFamilyPlanner(scope.CollectorScannerWorker, first, second)
	if err != nil {
		t.Fatalf("NewCompositeFamilyPlanner() error = %v", err)
	}
	all := []workflow.CollectorInstance{
		{InstanceID: "s1", CollectorKind: scope.CollectorScannerWorker, Enabled: true, ClaimsEnabled: true},
		{InstanceID: "k1", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
	}
	got, err := composite.Plan(context.Background(), PlanInput{
		Instance:     all[0],
		AllInstances: all,
		ObservedAt:   time.Now().UTC(),
	})
	if err != nil || len(got) != 2 {
		t.Fatalf("CompositeFamilyPlanner.Plan() = (%d, %v), want (2, nil)", len(got), err)
	}
	if first.seenAllCount != 2 || second.seenAllCount != 2 {
		t.Fatalf("AllInstances not forwarded: first=%d second=%d, want 2/2", first.seenAllCount, second.seenAllCount)
	}
}

func TestServiceReconcileOnceRunsTickReconcilersWhenAllInstancesDisabled(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	reg, err := NewRegistry(&stubCompositeMember{kind: scope.CollectorScannerWorker})
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	rec := &stubTickReconciler{}
	cp := &stubTickClaimPlane{
		instances: []workflow.CollectorInstance{
			{InstanceID: "s1", CollectorKind: scope.CollectorScannerWorker, Enabled: false, ClaimsEnabled: true},
			{InstanceID: "k1", CollectorKind: scope.CollectorKubernetesLive, Enabled: false, ClaimsEnabled: true},
		},
	}
	svc := Service{
		ClaimPlane:      cp,
		Registry:        reg,
		TickReconcilers: []TickReconciler{rec},
		Now:             func() time.Time { return now },
	}
	if err := svc.ReconcileOnce(context.Background(), now); err != nil {
		t.Fatalf("ReconcileOnce() error = %v", err)
	}
	if rec.calls != 1 || rec.seen != 2 {
		t.Fatalf("TickReconciler = calls:%d seen:%d, want 1/2", rec.calls, rec.seen)
	}

	boom := errors.New("reconciler failed")
	rec.err = boom
	if err := svc.ReconcileOnce(context.Background(), now); !errors.Is(err, boom) {
		t.Fatalf("ReconcileOnce() error = %v, want %v", err, boom)
	}
}
