// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeStore struct {
	observed      []time.Time
	desired       [][]workflow.DesiredCollectorInstance
	instances     []workflow.CollectorInstance
	createdRuns   []workflow.Run
	enqueuedItems []workflow.WorkItem
	// plannedItems keeps every work item ever admitted, even after a test drains
	// enqueuedItems to model a finished run. It mirrors the real store's second
	// NOT EXISTS clause: a target already planned under the same run ID is never
	// re-admitted, whatever the run's status.
	plannedItems           []workflow.WorkItem
	reapedClaims           []workflow.Claim
	reconcileErr           error
	listErr                error
	createRunErr           error
	enqueueErr             error
	reapErr                error
	runReconcileErr        error
	reapCalls              int
	runReconcileCalls      int
	runReconcileObserved   []time.Time
	runReconcileHook       func(int)
	expireCalls            int
	expireErr              error
	expireHook             func()
	expiredItems           []workflow.ExpiredStaleRunItem
	retireNonClaimingCalls int
	retireNonClaimingCount int
	retireNonClaimingErr   error
	retireNonClaimingHook  func()
}

type fakeOwnedPackageTargetReader struct {
	requests []workflow.OwnedPackageDependencyTargetFilter
	targets  []workflow.OwnedPackageDependencyTarget
	window   workflow.OwnedPackageDependencyTargetWindow
	// selection is returned on the page as the progress-ordered selection of
	// the read (#9776); the zero value models a clock-ordered read.
	selection workflow.OwnedTargetSlotSelection
	err       error
}

type fakeGovernanceAuditAppender struct {
	events []governanceaudit.Event
	err    error
}

func (f *fakeGovernanceAuditAppender) Append(_ context.Context, events []governanceaudit.Event) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, events...)
	return nil
}

func (f *fakeOwnedPackageTargetReader) ListOwnedPackageDependencyTargets(
	_ context.Context,
	filter workflow.OwnedPackageDependencyTargetFilter,
) (workflow.OwnedPackageDependencyTargetPage, error) {
	f.requests = append(f.requests, filter)
	if f.err != nil {
		return workflow.OwnedPackageDependencyTargetPage{}, f.err
	}
	targets := append([]workflow.OwnedPackageDependencyTarget(nil), f.targets...)
	if filter.Limit > 0 && len(targets) > filter.Limit {
		targets = targets[:filter.Limit]
	}
	return workflow.OwnedPackageDependencyTargetPage{Targets: targets, Window: f.window, Selection: f.selection}, nil
}

func (f *fakeStore) ReconcileCollectorInstances(_ context.Context, observedAt time.Time, desired []workflow.DesiredCollectorInstance) error {
	f.observed = append(f.observed, observedAt)
	f.desired = append(f.desired, desired)
	return f.reconcileErr
}

func (f *fakeStore) ListCollectorInstances(context.Context) ([]workflow.CollectorInstance, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]workflow.CollectorInstance(nil), f.instances...), nil
}

func (f *fakeStore) CreateRun(_ context.Context, run workflow.Run) error {
	if f.createRunErr != nil {
		return f.createRunErr
	}
	f.createdRuns = append(f.createdRuns, run)
	return nil
}

func (f *fakeStore) CreateRunWithWorkItemsIfNoOpenTargets(
	ctx context.Context,
	run workflow.Run,
	items []workflow.WorkItem,
) (workflow.RunAdmission, error) {
	if f.createRunErr != nil {
		return workflow.RunAdmission{}, f.createRunErr
	}
	eligible := make([]workflow.WorkItem, 0, len(items))
	for _, item := range items {
		if fakeStoreHasOpenWorkItem(f.enqueuedItems, item) {
			continue
		}
		if fakeStoreHasPlannedWorkItemForRun(f.plannedItems, run.RunID, item) {
			continue
		}
		eligible = append(eligible, item)
	}
	if len(eligible) == 0 {
		return workflow.RunAdmission{}, nil
	}
	if err := f.CreateRun(ctx, run); err != nil {
		return workflow.RunAdmission{}, err
	}
	if err := f.EnqueueWorkItems(ctx, eligible); err != nil {
		return workflow.RunAdmission{}, err
	}
	f.plannedItems = append(f.plannedItems, eligible...)
	// This fake has no unique index, so every admitted target lands.
	scopes := make([]string, 0, len(eligible))
	for _, item := range eligible {
		scopes = append(scopes, item.ScopeID)
	}
	return workflow.RunAdmission{EligibleTargets: len(eligible), InsertedWorkItems: len(eligible), InsertedScopeIDs: scopes}, nil
}

func fakeStoreHasPlannedWorkItemForRun(planned []workflow.WorkItem, runID string, candidate workflow.WorkItem) bool {
	for _, item := range planned {
		if item.RunID == runID && fakeStoreHasOpenWorkItem([]workflow.WorkItem{item}, candidate) {
			return true
		}
	}
	return false
}

func fakeStoreHasOpenWorkItem(existing []workflow.WorkItem, candidate workflow.WorkItem) bool {
	for _, item := range existing {
		if item.CollectorKind == candidate.CollectorKind &&
			item.CollectorInstanceID == candidate.CollectorInstanceID &&
			item.ScopeID == candidate.ScopeID &&
			item.TenantID == candidate.TenantID &&
			item.WorkspaceID == candidate.WorkspaceID &&
			item.SubjectClass == candidate.SubjectClass &&
			item.PolicyRevisionHash == candidate.PolicyRevisionHash &&
			item.AcceptanceUnitID == candidate.AcceptanceUnitID {
			return true
		}
	}
	return false
}

func (f *fakeStore) EnqueueWorkItems(_ context.Context, items []workflow.WorkItem) error {
	if f.enqueueErr != nil {
		return f.enqueueErr
	}
	f.enqueuedItems = append(f.enqueuedItems, items...)
	return nil
}

func (f *fakeStore) ReapExpiredClaims(_ context.Context, observedAt time.Time, limit int, requeueDelay time.Duration) ([]workflow.Claim, error) {
	f.reapCalls++
	f.observed = append(f.observed, observedAt)
	if f.reapErr != nil {
		return nil, f.reapErr
	}
	return append([]workflow.Claim(nil), f.reapedClaims...), nil
}

func (f *fakeStore) ExpireStaleOpenRuns(_ context.Context, _ time.Time, _ time.Duration) ([]workflow.ExpiredStaleRunItem, error) {
	f.expireCalls++
	if f.expireHook != nil {
		f.expireHook()
	}
	if f.expireErr != nil {
		return nil, f.expireErr
	}
	return append([]workflow.ExpiredStaleRunItem(nil), f.expiredItems...), nil
}

func (f *fakeStore) RetireUnclaimedNonClaimingWorkItems(_ context.Context, _ time.Time) (int, error) {
	f.retireNonClaimingCalls++
	if f.retireNonClaimingHook != nil {
		f.retireNonClaimingHook()
	}
	if f.retireNonClaimingErr != nil {
		return 0, f.retireNonClaimingErr
	}
	return f.retireNonClaimingCount, nil
}

func (f *fakeStore) ReconcileWorkflowRuns(_ context.Context, observedAt time.Time) (int, error) {
	f.runReconcileCalls++
	f.runReconcileObserved = append(f.runReconcileObserved, observedAt)
	if f.runReconcileHook != nil {
		f.runReconcileHook(f.runReconcileCalls)
	}
	if f.runReconcileErr != nil {
		return 0, f.runReconcileErr
	}
	return 2, nil
}

type fakeMetrics struct {
	observations                  []ReconcileObservation
	reapObservations              []ReapObservation
	staleSkipObservations         []StaleActivationSkipObservation
	runReconcilations             []RunReconciliationObservation
	awsFreshnessReapObserved      []FreshnessReapObservation
	gcpFreshnessReapObserved      []FreshnessReapObservation
	incidentFreshnessReapObserved []FreshnessReapObservation
	scannerDerivedPagesObserved   []ScannerDerivedPageObservation
	ownedTargetRotationObserved   []OwnedTargetRotationObservation
	ownedTargetSlotObserved       []OwnedTargetSlotObservation
	epssDerivedObserved           []EPSSDerivedObservation
	ownedDerivedObserved          []OwnedDerivedObservation
	osvDeltaObserved              []OSVDeltaReplanMetricsObservation
	staleRunExpiryObserved        []StaleRunExpiryObservation
}

func (f *fakeMetrics) RecordReconcile(_ context.Context, observation ReconcileObservation) {
	f.observations = append(f.observations, observation)
}

func (f *fakeMetrics) RecordReap(_ context.Context, observation ReapObservation) {
	f.reapObservations = append(f.reapObservations, observation)
}

func (f *fakeMetrics) RecordStaleActivationSkip(_ context.Context, observation StaleActivationSkipObservation) {
	f.staleSkipObservations = append(f.staleSkipObservations, observation)
}

func (f *fakeMetrics) RecordRunReconciliation(_ context.Context, observation RunReconciliationObservation) {
	f.runReconcilations = append(f.runReconcilations, observation)
}

func (f *fakeMetrics) RecordAWSFreshnessReap(_ context.Context, observation FreshnessReapObservation) {
	f.awsFreshnessReapObserved = append(f.awsFreshnessReapObserved, observation)
}

func (f *fakeMetrics) RecordGCPFreshnessReap(_ context.Context, observation FreshnessReapObservation) {
	f.gcpFreshnessReapObserved = append(f.gcpFreshnessReapObserved, observation)
}

func (f *fakeMetrics) RecordIncidentFreshnessReap(_ context.Context, observation FreshnessReapObservation) {
	f.incidentFreshnessReapObserved = append(f.incidentFreshnessReapObserved, observation)
}

func (f *fakeMetrics) RecordScannerDerivedPage(_ context.Context, observation ScannerDerivedPageObservation) {
	f.scannerDerivedPagesObserved = append(f.scannerDerivedPagesObserved, observation)
}

func (f *fakeMetrics) RecordEPSSDerivedPage(_ context.Context, observation EPSSDerivedObservation) {
	f.epssDerivedObserved = append(f.epssDerivedObserved, observation)
}

func (f *fakeMetrics) RecordOwnedDerivedPage(_ context.Context, observation OwnedDerivedObservation) {
	f.ownedDerivedObserved = append(f.ownedDerivedObserved, observation)
}

func (f *fakeMetrics) RecordOwnedTargetRotation(_ context.Context, observation OwnedTargetRotationObservation) {
	f.ownedTargetRotationObserved = append(f.ownedTargetRotationObserved, observation)
}

func (f *fakeMetrics) RecordOwnedTargetSlotSelection(_ context.Context, observation OwnedTargetSlotObservation) {
	f.ownedTargetSlotObserved = append(f.ownedTargetSlotObserved, observation)
}

func (f *fakeMetrics) RecordOSVDeltaReplan(_ context.Context, observation OSVDeltaReplanMetricsObservation) {
	f.osvDeltaObserved = append(f.osvDeltaObserved, observation)
}

func (f *fakeMetrics) RecordStaleRunExpiry(_ context.Context, observation StaleRunExpiryObservation) {
	f.staleRunExpiryObserved = append(f.staleRunExpiryObserved, observation)
}
