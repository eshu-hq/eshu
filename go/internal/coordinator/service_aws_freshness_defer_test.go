// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func securityActivation(t *testing.T, now time.Time) workflow.CollectorInstance {
	t.Helper()
	return awsComponentActivationInstance(t, "aws-security", "aws:123456789012:us-east-1:security",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty", "securityhub", "inspector2"}), now)
}

// TestAWSFreshnessComponentBurstAdmitsOneItemThenDefersToNextBucket is the
// hermetic half of proof (e): N triggers for one activation in one batch make
// one work item and are all handed off; a later trigger inside the same
// min-interval bucket finds the bucket's run already there and is deferred to
// the next bucket start, not marked handed off or failed.
func TestAWSFreshnessComponentBurstAdmitsOneItemThenDefersToNextBucket(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	burst := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
		awsComponentTrigger(t, "sh-1", "123456789012", "us-east-1", "securityhub", now),
		awsComponentTrigger(t, "in-1", "123456789012", "us-east-1", "inspector2", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, burst, counter, now)
	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("burst scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 1 || len(store.enqueuedItems) != 1 {
		t.Fatalf("runs/items = %d/%d, want 1/1 for a burst of three", len(store.createdRuns), len(store.enqueuedItems))
	}
	if len(burst.handedOffIDs) != 3 {
		t.Fatalf("handed off = %v, want all three burst triggers", burst.handedOffIDs)
	}

	// The run's item finishes; a later trigger still lands in the same bucket.
	store.enqueuedItems = nil
	later := now.Add(10 * time.Minute)
	again := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-2", "123456789012", "us-east-1", "guardduty", later),
	}}
	laterCounter := &recordingAWSFreshnessCounter{}
	laterService := awsComponentFreshnessService(store, again, laterCounter, later)
	if err := laterService.scheduleAWSFreshnessWork(context.Background(), later, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("later scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 1 {
		t.Fatalf("created runs = %d, want still 1 inside the bucket", len(store.createdRuns))
	}
	if len(again.handedOffIDs) != 0 || len(again.failedIDs) != 0 || len(again.deferredIDs) != 1 {
		t.Fatalf("handed off/failed/deferred = %v/%v/%v, want one deferred", again.handedOffIDs, again.failedIDs, again.deferredIDs)
	}
	phase := laterService.instanceSchedulePhase(instance, time.Hour)
	windowStart := time.Unix(schedule.DerivedTargetWindowStartUnixWithPhase(later, time.Hour, phase), 0).UTC()
	if want := windowStart.Add(time.Hour); !again.deferredNotBefore[0].Equal(want) {
		t.Fatalf("not_before = %s, want next bucket start %s", again.deferredNotBefore[0], want)
	}
	if laterCounter.count(awsFreshnessActionDeferred) != 1 || laterCounter.count(awsFreshnessActionSkipped) != 0 {
		t.Fatalf("actions = %v, want one %s and no %s", laterCounter.actions, awsFreshnessActionDeferred, awsFreshnessActionSkipped)
	}
}

// TestAWSFreshnessComponentOpenTargetDefersShortly is the hermetic half of
// proof (f): while the activation's host scope is open in another run (its
// scheduled claim), the trigger is deferred by the open-target delay rather
// than handed off, so it is re-admitted once that claim closes.
func TestAWSFreshnessComponentOpenTargetDefersShortly(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{enqueuedItems: []workflow.WorkItem{{
		RunID:               "aws:aws-security:schedule:open",
		CollectorKind:       scope.CollectorAWS,
		CollectorInstanceID: "aws-security",
		ScopeID:             "aws:123456789012:us-east-1:security",
		AcceptanceUnitID:    "aws:123456789012:us-east-1:security",
	}}}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 0 {
		t.Fatalf("created runs = %d, want 0 while the target is open", len(store.createdRuns))
	}
	if len(triggers.deferredIDs) != 1 || !triggers.deferredNotBefore[0].Equal(now.Add(awsFreshnessOpenTargetRetryDelay)) {
		t.Fatalf("deferred = %v at %v, want one at now+%s", triggers.deferredIDs, triggers.deferredNotBefore, awsFreshnessOpenTargetRetryDelay)
	}

	// The scheduled claim closes; the deferred trigger is claimed again.
	store.enqueuedItems = nil
	retryAt := now.Add(awsFreshnessOpenTargetRetryDelay)
	retry := &fakeAWSFreshnessTriggerStore{claimed: triggers.claimed}
	retryService := awsComponentFreshnessService(store, retry, &recordingAWSFreshnessCounter{}, retryAt)
	if err := retryService.scheduleAWSFreshnessWork(context.Background(), retryAt, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("retry scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 1 || len(retry.handedOffIDs) != 1 {
		t.Fatalf("runs = %d, handed off = %v; want the trigger admitted after the claim closed", len(store.createdRuns), retry.handedOffIDs)
	}
}

// TestAWSFreshnessComponentDeferWithoutRunLookupUsesShortDelay proves a store
// that cannot answer the run lookup still defers (never hands off or loses the
// trigger), using the short open-target delay.
func TestAWSFreshnessComponentDeferWithoutRunLookupUsesShortDelay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeStore{enqueuedItems: []workflow.WorkItem{{
		CollectorKind:       scope.CollectorAWS,
		CollectorInstanceID: "aws-security",
		ScopeID:             "aws:123456789012:us-east-1:security",
		AcceptanceUnitID:    "aws:123456789012:us-east-1:security",
	}}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	service := awsComponentFreshnessService(&fakeRunLookupStore{fakeStore: store}, triggers, &recordingAWSFreshnessCounter{}, now)
	service.Store = store

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(triggers.deferredIDs) != 1 || !triggers.deferredNotBefore[0].Equal(now.Add(awsFreshnessOpenTargetRetryDelay)) {
		t.Fatalf("deferred = %v at %v, want one at now+%s", triggers.deferredIDs, triggers.deferredNotBefore, awsFreshnessOpenTargetRetryDelay)
	}
}

// TestAWSFreshnessComponentEgressDenyFailsTrigger proves the triggered route
// applies the same hosted extension egress decision as the scheduled path:
// a denied activation gets no run, an audit event, and a failed trigger.
func TestAWSFreshnessComponentEgressDenyFailsTrigger(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	audit := &fakeGovernanceAuditAppender{}
	service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)
	service.Config.ExtensionEgressPolicy = mustParseExtensionEgressPolicy(t, `{"mode":"restricted"}`)
	service.GovernanceAudit = audit

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 0 {
		t.Fatalf("created runs = %d, want 0 under egress deny", len(store.createdRuns))
	}
	if len(triggers.failedIDs) != 1 || triggers.failureClass != awsFreshnessFailureEgressDenied {
		t.Fatalf("failed = %v class %q, want one %s", triggers.failedIDs, triggers.failureClass, awsFreshnessFailureEgressDenied)
	}
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(audit.events))
	}
}

// TestAWSFreshnessComponentTenantGrantDenialFails proves a tenant-grant
// denial is a failure with its own class, not a deferral.
func TestAWSFreshnessComponentTenantGrantDenialFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)
	service.Config.TenantBoundary = WorkflowTenantBoundary{
		TenantID:           "tenant-a",
		WorkspaceID:        "workspace-a",
		SubjectClass:       "collector",
		PolicyRevisionHash: "policy-a",
	}
	service.TenantGrantReader = &fakeTenantGrantReader{}

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(triggers.deferredIDs) != 0 || len(triggers.failedIDs) != 1 || triggers.failureClass != awsFreshnessFailureTenantGrantDenied {
		t.Fatalf("deferred = %v failed = %v class %q, want one %s failure", triggers.deferredIDs, triggers.failedIDs, triggers.failureClass, awsFreshnessFailureTenantGrantDenied)
	}
}

// failingRunLookupStore answers every run lookup with a store error.
type failingRunLookupStore struct {
	*fakeStore
}

func (failingRunLookupStore) GetRunRequestedScopeSet(context.Context, string) (string, error) {
	return "", errors.New("connection reset")
}

// TestAWSFreshnessDeferUntilClassifiesAdmission pins the not_before time and
// the operator-facing reason for each way a suppressed admission is read: the
// bucket's run exists, no run row (the target is open in another run), the
// lookup failed, and a store that cannot look runs up.
func TestAWSFreshnessDeferUntilClassifiesAdmission(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	interval, phase := time.Hour, 7*time.Minute
	runID := "aws:aws-security:freshness:bucket"
	nextBucket := time.Unix(schedule.DerivedTargetWindowStartUnixWithPhase(now, interval, phase), 0).UTC().Add(interval)
	short := now.Add(awsFreshnessOpenTargetRetryDelay)
	cases := map[string]struct {
		store         Store
		wantNotBefore time.Time
		wantReason    string
	}{
		"bucket run exists": {
			store:         fakeRunLookupStore{fakeStore: &fakeStore{createdRuns: []workflow.Run{{RunID: runID}}}},
			wantNotBefore: nextBucket, wantReason: "bucket_run_exists",
		},
		"run not found": {
			store:         fakeRunLookupStore{fakeStore: &fakeStore{}},
			wantNotBefore: short, wantReason: "target_open",
		},
		"lookup failed": {
			store:         failingRunLookupStore{fakeStore: &fakeStore{}},
			wantNotBefore: short, wantReason: "run_lookup_failed",
		},
		"lookup unavailable": {
			store:         &fakeStore{},
			wantNotBefore: short, wantReason: "run_lookup_unavailable",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			service := Service{Store: tc.store}
			notBefore, reason := service.awsFreshnessDeferUntil(context.Background(), now, runID, interval, phase)
			if !notBefore.Equal(tc.wantNotBefore) || reason != tc.wantReason {
				t.Fatalf("awsFreshnessDeferUntil() = %s, %q; want %s, %q", notBefore, reason, tc.wantNotBefore, tc.wantReason)
			}
		})
	}
}

// TestAWSFreshnessComponentUsesConfiguredMinInterval pins that the operator's
// ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL, not the 1h default,
// sets both the run's bucket plan key and the deferral's next bucket start.
func TestAWSFreshnessComponentUsesConfiguredMinInterval(t *testing.T) {
	t.Parallel()

	const interval = 15 * time.Minute
	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	first := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	service := awsComponentFreshnessService(store, first, &recordingAWSFreshnessCounter{}, now)
	service.Config.AWSFreshnessMinInterval = interval
	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 1 {
		t.Fatalf("created runs = %d, want 1", len(store.createdRuns))
	}
	phase := service.instanceSchedulePhase(instance, interval)
	planKey := schedule.DerivedTargetPlanKeyWithPhase("freshness", now, interval, phase, schedule.PlanningModeRotating)
	expected, _, err := extension.WorkPlanner{}.PlanComponentExtensionWork(context.Background(), extension.PlanRequest{
		Instance: instance, ObservedAt: now, PlanKey: planKey, TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil || expected.RunID != store.createdRuns[0].RunID {
		t.Fatalf("run id = %q, want %q planned under the %s bucket key %q (%v)", store.createdRuns[0].RunID, expected.RunID, interval, planKey, err)
	}

	// A second trigger in the same bucket defers to the next 15m bucket start.
	store.enqueuedItems = nil
	again := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-2", "123456789012", "us-east-1", "guardduty", now),
	}}
	laterService := awsComponentFreshnessService(store, again, &recordingAWSFreshnessCounter{}, now)
	laterService.Config.AWSFreshnessMinInterval = interval
	if err := laterService.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("second scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(again.deferredIDs) != 1 {
		t.Fatalf("deferred = %v, want one", again.deferredIDs)
	}
	windowStart := time.Unix(schedule.DerivedTargetWindowStartUnixWithPhase(now, interval, phase), 0).UTC()
	if want := windowStart.Add(interval); !again.deferredNotBefore[0].Equal(want) {
		t.Fatalf("not_before = %s, want next %s bucket start %s", again.deferredNotBefore[0], interval, want)
	}
}
