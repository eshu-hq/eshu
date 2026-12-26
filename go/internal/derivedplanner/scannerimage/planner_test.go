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

	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeDiscoveryStore struct {
	page             workflow.RunningImageDiscoveryPage
	pageErr          error
	prepareResult    pgscanner.PreparePageResult
	prepareErr       error
	advanceErr       error
	lastRequest      workflow.RunningImageDiscoveryRequest
	lastAuthority    pgscanner.InstanceAuthority
	prepareCalls     int
	advanceCalls     int
	lastExpected     workflow.RunningImageDiscoveryCursor
	lastNext         workflow.RunningImageDiscoveryCursor
	checkedOpenScope []string
}

func (f *fakeDiscoveryStore) ListAuthorizedRunningImageObservationsPage(
	_ context.Context,
	request workflow.RunningImageDiscoveryRequest,
	authority pgscanner.InstanceAuthority,
) (workflow.RunningImageDiscoveryPage, error) {
	f.lastRequest = request
	f.lastAuthority = authority
	return f.page, f.pageErr
}

func (f *fakeDiscoveryStore) PreparePage(
	_ context.Context,
	_ workflow.Run,
	items []workflow.WorkItem,
	_ []workflow.ScannerImageTarget,
	_ workflow.RunningImageDiscoveryRequest,
	_ pgscanner.InstanceAuthority,
	expected, next workflow.RunningImageDiscoveryCursor,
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
	_ workflow.RunningImageDiscoveryRequest,
	expected, next workflow.RunningImageDiscoveryCursor,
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

func testCandidate() workflow.RunningImageObservationCandidate {
	digest := "sha256:" + strings.Repeat("c", 64)
	return workflow.RunningImageObservationCandidate{
		ObservationID: 42, ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		SourceGenerationID: "gen-42", Registry: "123.dkr.ecr.us-east-1.amazonaws.com",
		Repository: "apps/api", RuntimeImageReference: "123.dkr.ecr.us-east-1.amazonaws.com/apps/api@" + digest,
		RuntimeDigest: digest, RuntimeDigestKind: workflow.RunningImageDigestManifest,
		ManifestDigest: digest, AuthorizationDomain: "ecr-prod",
		ProducerClass: workflow.RunningImageProducerKubernetesPod,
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
		page: workflow.RunningImageDiscoveryPage{
			ExpectedCursor: workflow.RunningImageDiscoveryCursor{Version: 3},
			NextCursor:     workflow.RunningImageDiscoveryCursor{Version: 4},
			Exhausted:      true,
			Candidates:     []workflow.RunningImageObservationCandidate{testCandidate()},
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

	// Ambiguous admission must hold cursor without advancing.
	err = plans[0].OnAdmitted(context.Background(), derivedplanner.AdmissionOutcome{
		RunID:          plans[0].Run.RunID,
		AdmittedScopes: map[string]derivedplanner.ScopeAdmissionOutcome{scopeID: derivedplanner.ScopeAdmissionAmbiguous},
	})
	if err == nil || store.advanceCalls != 0 {
		t.Fatalf("ambiguous outcome advanced cursor: err=%v calls=%d", err, store.advanceCalls)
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
		page: workflow.RunningImageDiscoveryPage{
			ExpectedCursor: workflow.RunningImageDiscoveryCursor{Version: 0},
			NextCursor:     workflow.RunningImageDiscoveryCursor{Version: 1},
			Exhausted:      true,
			Candidates:     []workflow.RunningImageObservationCandidate{testCandidate()},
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
	if store.lastRequest.AuthorizationNamespace != workflow.ScannerAuthorizationHosted ||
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
		Instance: testScannerInstance(now), ObservedAt: now, OpenRuns: openRuns,
	})
	if err != nil || len(plans) != 0 {
		t.Fatalf("rival-open Plan() = (%d, %v), want (0, nil)", len(plans), err)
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
	}).Plan(context.Background(), derivedplanner.PlanInput{Instance: testScannerInstance(time.Now().UTC())}); !errors.Is(err, storeErr) {
		t.Fatalf("expected wrapped store error, got %v", err)
	}
}
