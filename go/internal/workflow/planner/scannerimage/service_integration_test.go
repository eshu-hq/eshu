// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

type fakeClaimPlane struct {
	instances      []workflow.CollectorInstance
	openRuns       []workflow.Run
	createdRuns    []workflow.Run
	enqueuedItems  []workflow.WorkItem
	enqueueResult  int
	enqueueErr     error
	enqueueCounted bool
}

func (f *fakeClaimPlane) ListCollectorInstances(_ context.Context) ([]workflow.CollectorInstance, error) {
	return append([]workflow.CollectorInstance(nil), f.instances...), nil
}

func (f *fakeClaimPlane) ListRuns(_ context.Context, status workflow.RunStatus, _ int, _ string) (claimplane.RunPage, error) {
	var runs []workflow.Run
	for _, r := range f.openRuns {
		if r.Status == status {
			runs = append(runs, r)
		}
	}
	return claimplane.RunPage{Runs: runs}, nil
}

func (f *fakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	f.createdRuns = append(f.createdRuns, run)
	return nil
}

func (f *fakeClaimPlane) EnqueueWorkItemsAdmission(_ context.Context, items []workflow.WorkItem) (int, error) {
	if f.enqueueErr != nil {
		return 0, f.enqueueErr
	}
	f.enqueuedItems = append(f.enqueuedItems, items...)
	if f.enqueueCounted {
		return f.enqueueResult, nil
	}
	return len(items), nil
}

type stubSiblingScannerPlanner struct {
	calls int
}

func (s *stubSiblingScannerPlanner) CollectorKind() scope.CollectorKind {
	return scope.CollectorScannerWorker
}

func (s *stubSiblingScannerPlanner) Plan(_ context.Context, input derivedplanner.PlanInput) ([]derivedplanner.PlannedRun, error) {
	if input.Instance.InstanceID == "go-reach-1" {
		s.calls++
	}
	return nil, nil
}

func TestServiceReconcileOnceCompositeAndCrashReplay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)

	store := &fakeDiscoveryStore{
		page: vulnconfig.RunningImageDiscoveryPage{
			ExpectedCursor: vulnconfig.RunningImageDiscoveryCursor{Version: 5},
			NextCursor:     vulnconfig.RunningImageDiscoveryCursor{Version: 6},
			Exhausted:      true,
			Candidates:     []vulnconfig.RunningImageObservationCandidate{testCandidate()},
		},
	}
	imgPlanner := &Planner{
		Policy: Policy{
			Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1,
			DatabaseIdentity:    "00000000-0000-0000-0000-000000000001",
			LocalSourceScopeIDs: []string{"kubernetes://prod"},
		},
		Store: store,
	}
	sibling := &stubSiblingScannerPlanner{}
	composite, err := derivedplanner.NewCompositeFamilyPlanner(scope.CollectorScannerWorker, sibling, imgPlanner)
	if err != nil {
		t.Fatalf("NewCompositeFamilyPlanner: %v", err)
	}
	reg, err := derivedplanner.NewRegistry(composite)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	actInst := testScannerInstance(now)
	actInst.InstanceID = "go-reach-1"
	actInst.Configuration = `{"schema_version":"eshu.component.instance.v1","component_id":"eshu.scanner.go-reachability","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"h","runtime":{"sdk_protocol":"v1alpha3","adapter":"process"}}`

	cp := &fakeClaimPlane{
		instances: []workflow.CollectorInstance{
			actInst,
			testScannerInstance(now),
			{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
		},
	}
	svc := derivedplanner.Service{
		ClaimPlane:      cp,
		Registry:        reg,
		TickReconcilers: []derivedplanner.TickReconciler{imgPlanner},
		Now:             func() time.Time { return now },
	}

	// 1. Transport error during EnqueueWorkItemsAdmission holds cursor (no advance).
	cp.enqueueErr = errors.New("claim plane timeout")
	if err := svc.ReconcileOnce(context.Background(), now); err == nil {
		t.Fatal("expected ReconcileOnce error on enqueue transport failure")
	}
	if store.advanceCalls != 0 {
		t.Fatalf("AdvanceCursor called on transport failure (%d)", store.advanceCalls)
	}
	if sibling.calls != 1 {
		t.Fatalf("sibling scanner planner calls = %d, want 1", sibling.calls)
	}

	// 2. Crash-replay: previous own RunID is already open in claim plane, and
	// EnqueueWorkItemsAdmission returns 0 (already_present). Own run must NOT
	// be suppressed and OnAdmitted must advance cursor v5 -> v6.
	if len(cp.createdRuns) != 1 {
		t.Fatalf("expected 1 created run from attempt 1, got %d", len(cp.createdRuns))
	}
	ownRun := cp.createdRuns[0]
	ownRun.Status = workflow.RunStatusCollectionPending
	cp.openRuns = []workflow.Run{ownRun}
	cp.enqueueErr = nil
	cp.enqueueCounted = true
	cp.enqueueResult = 0

	if err := svc.ReconcileOnce(context.Background(), now); err != nil {
		t.Fatalf("crash-replay ReconcileOnce() error = %v", err)
	}
	if store.advanceCalls != 1 || store.lastExpected.Version != 5 || store.lastNext.Version != 6 {
		t.Fatalf("crash-replay AdvanceCursor = calls:%d cursor:%d->%d, want 1 / 5->6",
			store.advanceCalls, store.lastExpected.Version, store.lastNext.Version)
	}

	// 3. All instances disabled: TickReconciler still syncs Active=false epochs
	// and reconciles pending attempts via real RunID even when no family runs.
	disabledScanner := testScannerInstance(now)
	disabledScanner.Enabled = false
	cp.instances = []workflow.CollectorInstance{
		disabledScanner,
		{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: false, ClaimsEnabled: true},
	}
	store.pendingAttempts = []pgscanner.PendingAttempt{
		{WorkItemID: cp.enqueuedItems[0].WorkItemID, RunID: ownRun.RunID, CreatedAt: now},
	}
	imgPlanner.RunStatus = &fakeRunStatusReader{
		reports: map[string]claimplane.RunStatusReport{
			ownRun.RunID: {
				Run:      workflow.Run{RunID: ownRun.RunID, Status: workflow.RunStatusComplete},
				Progress: []workflow.CollectorRunProgress{{CollectorKind: scope.CollectorScannerWorker, TotalWorkItems: 1, CompletedWorkItems: 1}},
			},
		},
	}
	if err := svc.ReconcileOnce(context.Background(), now); err != nil {
		t.Fatalf("all-disabled ReconcileOnce() error = %v", err)
	}
	if store.recordedStatuses[cp.enqueuedItems[0].WorkItemID] != "completed" {
		t.Fatalf("expected disabled-tick attempt reconciliation to complete %q, got %+v",
			cp.enqueuedItems[0].WorkItemID, store.recordedStatuses)
	}
	for _, st := range store.syncedEpochs {
		if st.Active {
			t.Fatalf("expected all disabled instances synced Active=false, got %+v", store.syncedEpochs)
		}
	}
}
