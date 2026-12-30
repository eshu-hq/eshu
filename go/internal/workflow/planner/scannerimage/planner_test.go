// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

type fakeDiscoveryStore struct {
	page             vulnconfig.RunningImageDiscoveryPage
	pageErr          error
	prepareResult    pgscanner.PreparePageResult
	prepareErr       error
	advanceErr       error
	syncErr          error
	pendingAttempts  []pgscanner.PendingAttempt
	listPendingErr   error
	recordErr        error
	lastRequest      vulnconfig.RunningImageDiscoveryRequest
	lastAuthority    pgscanner.InstanceAuthority
	syncedEpochs     []pgscanner.InstanceEpochState
	recordedStatuses map[string]string
	listCalls        int
	prepareCalls     int
	advanceCalls     int
	lastExpected     vulnconfig.RunningImageDiscoveryCursor
	lastNext         vulnconfig.RunningImageDiscoveryCursor
	checkedOpenScope []string
}

func (f *fakeDiscoveryStore) SyncInstanceAuthorityEpochs(
	_ context.Context,
	_ int64,
	_ string,
	states []pgscanner.InstanceEpochState,
) error {
	f.syncedEpochs = append([]pgscanner.InstanceEpochState(nil), states...)
	return f.syncErr
}

func (f *fakeDiscoveryStore) ListPendingAttempts(
	_ context.Context,
	_ string,
	_ int,
) ([]pgscanner.PendingAttempt, error) {
	return append([]pgscanner.PendingAttempt(nil), f.pendingAttempts...), f.listPendingErr
}

func (f *fakeDiscoveryStore) RecordAttemptStatus(
	_ context.Context,
	workItemID, status string,
	_ int64,
	_ string,
) (bool, error) {
	if f.recordErr != nil {
		return false, f.recordErr
	}
	if f.recordedStatuses == nil {
		f.recordedStatuses = make(map[string]string)
	}
	f.recordedStatuses[workItemID] = status
	return true, nil
}

func (f *fakeDiscoveryStore) ListAuthorizedRunningImageObservationsPage(
	_ context.Context,
	request vulnconfig.RunningImageDiscoveryRequest,
	authority pgscanner.InstanceAuthority,
) (vulnconfig.RunningImageDiscoveryPage, error) {
	f.listCalls++
	f.lastRequest = request
	f.lastAuthority = authority
	return f.page, f.pageErr
}

func (f *fakeDiscoveryStore) PreparePage(
	_ context.Context,
	_ workflow.Run,
	items []workflow.WorkItem,
	_ []vulnconfig.ScannerImageTarget,
	_ vulnconfig.RunningImageDiscoveryRequest,
	_ pgscanner.InstanceAuthority,
	expected, next vulnconfig.RunningImageDiscoveryCursor,
	isScopeOpen func(scanScopeID string) bool,
) (pgscanner.PreparePageResult, error) {
	f.prepareCalls++
	f.lastExpected = expected
	f.lastNext = next
	if f.prepareErr != nil {
		return pgscanner.PreparePageResult{}, f.prepareErr
	}
	if len(f.prepareResult.EligibleItems) > 0 || f.prepareResult.CursorAdvanced {
		return f.prepareResult, nil
	}
	out := make([]workflow.WorkItem, 0, len(items))
	for _, item := range items {
		f.checkedOpenScope = append(f.checkedOpenScope, item.ScopeID)
		if isScopeOpen != nil && isScopeOpen(item.ScopeID) {
			continue
		}
		out = append(out, item)
	}
	return pgscanner.PreparePageResult{
		EligibleItems:  out,
		CursorAdvanced: len(out) == 0,
	}, nil
}

func (f *fakeDiscoveryStore) AdvanceCursor(
	_ context.Context,
	_ vulnconfig.RunningImageDiscoveryRequest,
	expected, next vulnconfig.RunningImageDiscoveryCursor,
) error {
	f.advanceCalls++
	f.lastExpected = expected
	f.lastNext = next
	return f.advanceErr
}

func testScannerInstance(now time.Time) workflow.CollectorInstance {
	return workflow.CollectorInstance{
		InstanceID: "scanner-image-1", CollectorKind: scope.CollectorScannerWorker,
		Mode: workflow.CollectorModeScheduled, Enabled: true, ClaimsEnabled: true,
		Configuration: `{"analyzer":"image_unpacking","derive_from_running_images":true,` +
			`"registry_domains":[{"authorization_domain":"ecr-prod","registry":"123.dkr.ecr.us-east-1.amazonaws.com"}]}`,
		LastObservedAt: now, CreatedAt: now, UpdatedAt: now,
	}
}

func testCandidate() vulnconfig.RunningImageObservationCandidate {
	digest := "sha256:" + strings.Repeat("c", 64)
	return vulnconfig.RunningImageObservationCandidate{
		ObservationID: 42, ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		SourceGenerationID: "gen-42", Registry: "123.dkr.ecr.us-east-1.amazonaws.com",
		Repository: "apps/api", RuntimeImageReference: "123.dkr.ecr.us-east-1.amazonaws.com/apps/api@" + digest,
		RuntimeDigest: digest, RuntimeDigestKind: vulnconfig.RunningImageDigestManifest,
		ManifestDigest: digest, AuthorizationDomain: "ecr-prod",
		ProducerClass: vulnconfig.RunningImageProducerKubernetesPod,
	}
}

func TestPlannerDisabledAndActivationSkipped(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)

	disabled := &Planner{Policy: Policy{Mode: ModeDisabled}}
	plans, err := disabled.Plan(context.Background(), derivedplanner.PlanInput{
		Instance: testScannerInstance(now), ObservedAt: now,
	})
	if err != nil || len(plans) != 0 {
		t.Fatalf("disabled Plan() = (%d, %v), want (0, nil)", len(plans), err)
	}

	store := &fakeDiscoveryStore{}
	actPlanner := &Planner{
		Policy: Policy{
			Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1,
			DatabaseIdentity:    "00000000-0000-0000-0000-000000000001",
			LocalSourceScopeIDs: []string{"kubernetes://prod"},
		},
		Store: store,
	}
	actInst := testScannerInstance(now)
	actInst.Configuration = `{"schema_version":"eshu.component.instance.v1","component_id":"eshu.scanner.go-reachability","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"h","runtime":{"sdk_protocol":"v1alpha3","adapter":"process"}}`
	plans, err = actPlanner.Plan(context.Background(), derivedplanner.PlanInput{
		Instance: actInst, ObservedAt: now,
	})
	if err != nil || len(plans) != 0 || store.prepareCalls != 0 {
		t.Fatalf("activation Plan() = (%d, %v, prepares=%d), want (0, nil, 0)", len(plans), err, store.prepareCalls)
	}
}

func TestPlannerTwoPhaseLocalAdmissionAndCursorAdvance(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	store := &fakeDiscoveryStore{
		page: vulnconfig.RunningImageDiscoveryPage{
			ExpectedCursor: vulnconfig.RunningImageDiscoveryCursor{Version: 3},
			NextCursor:     vulnconfig.RunningImageDiscoveryCursor{Version: 4},
			Exhausted:      true,
			Candidates:     []vulnconfig.RunningImageObservationCandidate{testCandidate()},
		},
	}
	p := &Planner{
		Policy: Policy{
			Mode: ModeLocal, Revision: 2, RolePolicyRevision: 7,
			DatabaseIdentity:    "00000000-0000-0000-0000-000000000007",
			LocalSourceScopeIDs: []string{"kubernetes://prod"},
		},
		Store: store,
	}
	allInstances := []workflow.CollectorInstance{
		testScannerInstance(now),
		{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
		{InstanceID: "aws-prod", CollectorKind: scope.CollectorAWS, Enabled: true, ClaimsEnabled: true},
		{InstanceID: "aws-disabled", CollectorKind: scope.CollectorAWS, Enabled: false, ClaimsEnabled: true},
		{InstanceID: "jira-1", CollectorKind: scope.CollectorJira, Enabled: true, ClaimsEnabled: true},
	}

	plans, err := p.Plan(context.Background(), derivedplanner.PlanInput{
		Instance: testScannerInstance(now), AllInstances: allInstances,
		ObservedAt: now, OpenRuns: derivedplanner.NewOpenRunIndex(nil),
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	wantProducers := []string{"aws:aws-prod", "kubernetes_live:k8s-prod"}
	if !slices.Equal(store.lastAuthority.EnabledProducers, wantProducers) {
		t.Fatalf("EnabledProducers = %v, want %v", store.lastAuthority.EnabledProducers, wantProducers)
	}
	if len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("Plan() returned %d plans, want 1 plan with 1 item", len(plans))
	}
	if store.advanceCalls != 0 {
		t.Fatalf("AdvanceCursor called prematurely before OnAdmitted (%d)", store.advanceCalls)
	}
	scopeID := plans[0].Items[0].ScopeID
	if _, tracked := plans[0].CommitTrackedScopes[scopeID]; !tracked {
		t.Fatalf("expected scope %q in CommitTrackedScopes", scopeID)
	}

	// Ambiguous, conflict_dropped, and SkippedByOpenGuard must all hold the cursor.
	for _, outcome := range []derivedplanner.AdmissionOutcome{
		{
			RunID:          plans[0].Run.RunID,
			AdmittedScopes: map[string]derivedplanner.ScopeAdmissionOutcome{scopeID: derivedplanner.ScopeAdmissionAmbiguous},
		},
		{
			RunID:          plans[0].Run.RunID,
			AdmittedScopes: map[string]derivedplanner.ScopeAdmissionOutcome{scopeID: derivedplanner.ScopeAdmissionConflictDropped},
		},
		{
			RunID:              plans[0].Run.RunID,
			SkippedByOpenGuard: true,
		},
	} {
		err = plans[0].OnAdmitted(context.Background(), outcome)
		if err == nil || store.advanceCalls != 0 {
			t.Fatalf("non-committed outcome %+v advanced cursor: err=%v calls=%d", outcome, err, store.advanceCalls)
		}
	}

	// Confirmed insert advances cursor from v3 -> v4.
	err = plans[0].OnAdmitted(context.Background(), derivedplanner.AdmissionOutcome{
		RunID:             plans[0].Run.RunID,
		InsertedWorkItems: 1,
		AdmittedScopes:    map[string]derivedplanner.ScopeAdmissionOutcome{scopeID: derivedplanner.ScopeAdmissionInserted},
	})
	if err != nil || store.advanceCalls != 1 || store.lastExpected.Version != 3 || store.lastNext.Version != 4 {
		t.Fatalf("OnAdmitted(inserted) = err:%v calls:%d cursor:%d->%d", err, store.advanceCalls, store.lastExpected.Version, store.lastNext.Version)
	}
}

func TestPlannerHostedTenantStampingAndRivalOpenSuppression(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	store := &fakeDiscoveryStore{
		page: vulnconfig.RunningImageDiscoveryPage{
			ExpectedCursor: vulnconfig.RunningImageDiscoveryCursor{Version: 0},
			NextCursor:     vulnconfig.RunningImageDiscoveryCursor{Version: 1},
			Exhausted:      true,
			Candidates:     []vulnconfig.RunningImageObservationCandidate{testCandidate()},
		},
	}
	p := &Planner{
		Policy: Policy{
			Mode: ModeHosted, Revision: 1, RolePolicyRevision: 5,
			DatabaseIdentity:   "00000000-0000-0000-0000-000000000005",
			TenantID:           "tenant-a",
			WorkspaceID:        "ws-a",
			SubjectClass:       "workload",
			PolicyRevisionHash: "policy-hash-1",
		},
		Store: store,
	}
	plans, err := p.Plan(context.Background(), derivedplanner.PlanInput{
		Instance: testScannerInstance(now),
		AllInstances: []workflow.CollectorInstance{
			testScannerInstance(now),
			{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
		},
		ObservedAt: now, OpenRuns: derivedplanner.NewOpenRunIndex(nil),
	})
	if err != nil {
		t.Fatalf("Plan(hosted) error = %v", err)
	}
	if store.lastRequest.AuthorizationNamespace != vulnconfig.ScannerAuthorizationHosted ||
		store.lastRequest.TenantID != "tenant-a" || store.lastRequest.PolicyRevisionHash != "policy-hash-1" {
		t.Fatalf("hosted discovery request mismatch: %+v", store.lastRequest)
	}
	if len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("expected 1 hosted plan/item, got %d", len(plans))
	}
	item := plans[0].Items[0]
	if item.TenantID != "tenant-a" || item.WorkspaceID != "ws-a" || item.SubjectClass != "workload" || item.PolicyRevisionHash != "policy-hash-1" {
		t.Fatalf("hosted tenant boundary not stamped on work item: %+v", item)
	}

	// Rival open run on the same scope suppresses admission in PreparePage and
	// lets PreparePage advance the cursor without emitting duplicate work.
	openRuns := derivedplanner.NewOpenRunIndex([]workflow.Run{{
		RunID:              "scanner_worker:scanner-image-1:schedule:rival-run",
		Status:             workflow.RunStatusCollectionActive,
		RequestedCollector: "scanner_worker",
		RequestedScopeSet:  `{"collector_instance_id":"scanner-image-1","targets":[{"scope_id":"` + item.ScopeID + `"}]}`,
	}})
	plans, err = p.Plan(context.Background(), derivedplanner.PlanInput{
		Instance: testScannerInstance(now),
		AllInstances: []workflow.CollectorInstance{
			testScannerInstance(now),
			{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
		},
		ObservedAt: now, OpenRuns: openRuns,
	})
	if err != nil || len(plans) != 0 {
		t.Fatalf("rival-open Plan() = (%d, %v), want (0, nil)", len(plans), err)
	}
}

type fakeRunStatusReader struct {
	reports map[string]claimplane.RunStatusReport
	errs    map[string]error
}

func (f *fakeRunStatusReader) GetRunStatus(_ context.Context, runID string) (claimplane.RunStatusReport, error) {
	if err, ok := f.errs[runID]; ok {
		return claimplane.RunStatusReport{}, err
	}
	report, ok := f.reports[runID]
	if !ok {
		return claimplane.RunStatusReport{}, workflow.ErrRunNotFound
	}
	return report, nil
}

func TestPlannerReconcilesPendingAttemptsAndSkipsEmptyProducers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)

	// Build REAL WorkItemID and RunID values from PlanDerivedImageWork so the
	// test proves production ID shapes work without string-splitting hacks.
	realRun, realItems, _, _, err := (WorkPlanner{}).PlanDerivedImageWork(context.Background(), DerivedImagePlanRequest{
		Instance:               testScannerInstance(now),
		ObservedAt:             now,
		PlanKey:                "derived-real-r1-v0",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
		Candidates:             []vulnconfig.RunningImageObservationCandidate{testCandidate()},
	})
	if err != nil || len(realItems) != 1 {
		t.Fatalf("PlanDerivedImageWork: err=%v items=%d", err, len(realItems))
	}
	if strings.Contains(realItems[0].WorkItemID, ":item:") {
		t.Fatalf("unexpected synthetic :item: in real WorkItemID %q", realItems[0].WorkItemID)
	}

	store := &fakeDiscoveryStore{
		pendingAttempts: []pgscanner.PendingAttempt{
			{WorkItemID: "scanner_worker:scanner-image-1:res", RunID: "run-res", CreatedAt: now, HasScanResult: true},
			{WorkItemID: realItems[0].WorkItemID, RunID: realRun.RunID, CreatedAt: now, HasScanResult: false},
			{WorkItemID: "scanner_worker:scanner-image-1:fail", RunID: "run-fail", CreatedAt: now, HasScanResult: false},
			{WorkItemID: "scanner_worker:scanner-image-1:open", RunID: "run-open", CreatedAt: now, HasScanResult: false},
			{WorkItemID: "scanner_worker:scanner-image-1:miss-young", RunID: "run-missing-young", CreatedAt: now.Add(-5 * time.Minute), HasScanResult: false},
			{WorkItemID: "scanner_worker:scanner-image-1:miss-old", RunID: "run-missing-old", CreatedAt: now.Add(-20 * time.Minute), HasScanResult: false},
			{WorkItemID: "scanner_worker:scanner-image-1:blank-run", RunID: "", CreatedAt: now, HasScanResult: false},
		},
	}
	runStatus := &fakeRunStatusReader{
		reports: map[string]claimplane.RunStatusReport{
			realRun.RunID: {
				Run:      workflow.Run{RunID: realRun.RunID, Status: workflow.RunStatusComplete},
				Progress: []workflow.CollectorRunProgress{{CollectorKind: scope.CollectorScannerWorker, TotalWorkItems: 1, CompletedWorkItems: 1}},
			},
			"run-fail": {
				Run:      workflow.Run{RunID: "run-fail", Status: workflow.RunStatusFailed},
				Progress: []workflow.CollectorRunProgress{{CollectorKind: scope.CollectorScannerWorker, TotalWorkItems: 1, FailedTerminalItems: 1}},
			},
			"run-open": {
				Run:      workflow.Run{RunID: "run-open", Status: workflow.RunStatusCollectionActive},
				Progress: []workflow.CollectorRunProgress{{CollectorKind: scope.CollectorScannerWorker, TotalWorkItems: 1, ClaimedWorkItems: 1}},
			},
		},
	}
	p := &Planner{
		Policy: Policy{
			Mode: ModeLocal, Revision: 1, RolePolicyRevision: 7,
			DatabaseIdentity:    "00000000-0000-0000-0000-000000000007",
			LocalSourceScopeIDs: []string{"kubernetes://prod"},
		},
		Store:     store,
		RunStatus: runStatus,
	}

	// ReconcileTick syncs disabled instances (Active=false) and reconciles
	// pending attempts even when EVERY scanner and producer is disabled.
	disabledScanner := testScannerInstance(now)
	disabledScanner.Enabled = false
	disabledProducer := workflow.CollectorInstance{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: false, ClaimsEnabled: true}
	if err := p.ReconcileTick(context.Background(), []workflow.CollectorInstance{disabledScanner, disabledProducer}, now); err != nil {
		t.Fatalf("ReconcileTick() error = %v", err)
	}
	if store.recordedStatuses["scanner_worker:scanner-image-1:res"] != "completed" ||
		store.recordedStatuses[realItems[0].WorkItemID] != "completed" ||
		store.recordedStatuses["scanner_worker:scanner-image-1:fail"] != "failed_terminal" ||
		store.recordedStatuses["scanner_worker:scanner-image-1:open"] != "" ||
		store.recordedStatuses["scanner_worker:scanner-image-1:miss-young"] != "" ||
		store.recordedStatuses["scanner_worker:scanner-image-1:miss-old"] != "expired" ||
		store.recordedStatuses["scanner_worker:scanner-image-1:blank-run"] != "" {
		t.Fatalf("unexpected reconciled statuses: %+v", store.recordedStatuses)
	}
	if len(store.syncedEpochs) != 2 || store.syncedEpochs[0].Active || store.syncedEpochs[1].Active {
		t.Fatalf("expected both disabled instances synced Active=false, got %+v", store.syncedEpochs)
	}

	// Empty enabled producers -> Plan skips discovery without advancing cursor.
	plans, err := p.Plan(context.Background(), derivedplanner.PlanInput{
		Instance:     testScannerInstance(now),
		AllInstances: []workflow.CollectorInstance{testScannerInstance(now)},
		ObservedAt:   now,
		OpenRuns:     derivedplanner.NewOpenRunIndex(nil),
	})
	if err != nil || len(plans) != 0 {
		t.Fatalf("Plan(empty producers) = (%d, %v), want (0, nil)", len(plans), err)
	}
	if store.listCalls != 0 || store.prepareCalls != 0 || store.advanceCalls != 0 {
		t.Fatalf("empty producers touched discovery/cursor: list=%d prepare=%d advance=%d",
			store.listCalls, store.prepareCalls, store.advanceCalls)
	}
}

func TestPolicyValidationErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		policy Policy
	}{
		{name: "unknown mode", policy: Policy{Mode: "bogus"}},
		{name: "local missing scopes", policy: Policy{Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id"}},
		{name: "local with tenant fields", policy: Policy{Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id", LocalSourceScopeIDs: []string{"s"}, TenantID: "t"}},
		{name: "hosted missing boundary", policy: Policy{Mode: ModeHosted, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id", TenantID: "t"}},
		{name: "hosted with local scopes", policy: Policy{Mode: ModeHosted, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id", TenantID: "t", WorkspaceID: "w", SubjectClass: "c", PolicyRevisionHash: "h", LocalSourceScopeIDs: []string{"s"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.policy.Validate(); err == nil {
				t.Fatalf("Policy.Validate(%s) = nil, want error", tc.name)
			}
		})
	}
	if _, err := (&Planner{Policy: Policy{Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id", LocalSourceScopeIDs: []string{"s"}}}).Plan(
		context.Background(), derivedplanner.PlanInput{Instance: testScannerInstance(time.Now().UTC())},
	); err == nil {
		t.Fatal("nil Store Plan() = nil, want error")
	}
	storeErr := errors.New("boom")
	if _, err := (&Planner{
		Policy: Policy{Mode: ModeLocal, Revision: 1, RolePolicyRevision: 1, DatabaseIdentity: "id", LocalSourceScopeIDs: []string{"s"}},
		Store:  &fakeDiscoveryStore{pageErr: storeErr},
	}).Plan(context.Background(), derivedplanner.PlanInput{
		Instance: testScannerInstance(time.Now().UTC()),
		AllInstances: []workflow.CollectorInstance{
			testScannerInstance(time.Now().UTC()),
			{InstanceID: "k8s-prod", CollectorKind: scope.CollectorKubernetesLive, Enabled: true, ClaimsEnabled: true},
		},
	}); !errors.Is(err, storeErr) {
		t.Fatalf("expected wrapped store error, got %v", err)
	}
}
