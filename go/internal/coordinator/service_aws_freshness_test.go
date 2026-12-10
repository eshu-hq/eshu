// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"go.opentelemetry.io/otel/metric"
)

type fakeAWSFreshnessTriggerStore struct {
	claimed         []awsfreshness.StoredTrigger
	claimCalls      int
	claimedLeases   []time.Duration
	handedOffIDs    []string
	failedIDs       []string
	failureClass    string
	failureReason   string
	markFailedErr   error
	reclaimed       []awsfreshness.StoredTrigger
	reclaimCalls    int
	reclaimErr      error
	reclaimAsOfSeen []time.Time

	// currentFencingToken simulates the store's claim_fencing_token column
	// (#4576): keyed by trigger id, it holds the token the CURRENT claim
	// holder must present. MarkTriggersHandedOff/MarkTriggersFailed only
	// complete a trigger whose passed-in ClaimFencingToken still matches,
	// letting tests prove a stale (reaped-then-reassigned) holder cannot
	// complete a claim it no longer holds.
	currentFencingToken map[string]int64
	fencedOutIDs        []string

	// deferredIDs and deferredNotBefore record MarkTriggersDeferred calls
	// (#12470), fenced like the other completions.
	deferredIDs       []string
	deferredNotBefore []time.Time
}

func (f *fakeAWSFreshnessTriggerStore) ClaimQueuedTriggers(
	_ context.Context,
	_ string,
	_ time.Time,
	_ int,
	leaseDuration time.Duration,
) ([]awsfreshness.StoredTrigger, error) {
	f.claimCalls++
	f.claimedLeases = append(f.claimedLeases, leaseDuration)
	if f.currentFencingToken == nil {
		f.currentFencingToken = make(map[string]int64)
	}
	claimed := append([]awsfreshness.StoredTrigger(nil), f.claimed...)
	for i := range claimed {
		f.currentFencingToken[claimed[i].TriggerID]++
		claimed[i].ClaimFencingToken = f.currentFencingToken[claimed[i].TriggerID]
	}
	return claimed, nil
}

func (f *fakeAWSFreshnessTriggerStore) ReapExpiredTriggerClaims(
	_ context.Context,
	asOf time.Time,
	_ int,
) ([]awsfreshness.StoredTrigger, error) {
	f.reclaimCalls++
	f.reclaimAsOfSeen = append(f.reclaimAsOfSeen, asOf)
	if f.reclaimErr != nil {
		return nil, f.reclaimErr
	}
	return append([]awsfreshness.StoredTrigger(nil), f.reclaimed...), nil
}

func (f *fakeAWSFreshnessTriggerStore) MarkTriggersHandedOff(
	_ context.Context,
	triggers []awsfreshness.StoredTrigger,
	_ time.Time,
) error {
	for _, trigger := range triggers {
		if f.currentFencingToken != nil && f.currentFencingToken[trigger.TriggerID] != trigger.ClaimFencingToken {
			f.fencedOutIDs = append(f.fencedOutIDs, trigger.TriggerID)
			continue
		}
		f.handedOffIDs = append(f.handedOffIDs, trigger.TriggerID)
	}
	return nil
}

func (f *fakeAWSFreshnessTriggerStore) MarkTriggersFailed(
	_ context.Context,
	triggers []awsfreshness.StoredTrigger,
	_ time.Time,
	failureClass string,
	failureReason string,
) error {
	for _, trigger := range triggers {
		if f.currentFencingToken != nil && f.currentFencingToken[trigger.TriggerID] != trigger.ClaimFencingToken {
			f.fencedOutIDs = append(f.fencedOutIDs, trigger.TriggerID)
			continue
		}
		f.failedIDs = append(f.failedIDs, trigger.TriggerID)
	}
	f.failureClass = failureClass
	f.failureReason = failureReason
	return f.markFailedErr
}

func (f *fakeAWSFreshnessTriggerStore) MarkTriggersDeferred(
	_ context.Context,
	triggers []awsfreshness.StoredTrigger,
	_ time.Time,
	notBefore time.Time,
) error {
	for _, trigger := range triggers {
		if f.currentFencingToken != nil && f.currentFencingToken[trigger.TriggerID] != trigger.ClaimFencingToken {
			f.fencedOutIDs = append(f.fencedOutIDs, trigger.TriggerID)
			continue
		}
		f.deferredIDs = append(f.deferredIDs, trigger.TriggerID)
		f.deferredNotBefore = append(f.deferredNotBefore, notBefore)
	}
	return nil
}

type fakeAWSFreshnessCounter struct {
	events int
}

func (f *fakeAWSFreshnessCounter) Add(context.Context, int64, ...metric.AddOption) {
	f.events++
}

func TestServiceRunActiveModeHandsOffAWSFreshnessTriggers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 15, 18, 30, 0, 0, time.UTC)
	trigger, err := awsfreshness.NewStoredTrigger(awsfreshness.Trigger{
		EventID:     "event-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "lambda",
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("NewStoredTrigger() error = %v", err)
	}
	freshnessStore := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{trigger}}
	counter := &fakeAWSFreshnessCounter{}
	store := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceAWSInstance(now)},
	}
	service := Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        time.Hour,
			ReapInterval:             time.Hour,
			ClaimLeaseTTL:            time.Minute,
			HeartbeatInterval:        20 * time.Second,
			ExpiredClaimLimit:        10,
			ExpiredClaimRequeueDelay: 5 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{{
				InstanceID:    "collector-aws",
				CollectorKind: scope.CollectorAWS,
				Mode:          workflow.CollectorModeContinuous,
				Enabled:       true,
				ClaimsEnabled: true,
				Configuration: testServiceAWSConfiguration(),
			}},
		},
		Store:                store,
		AWSFreshnessTriggers: freshnessStore,
		AWSFreshnessPlanner:  freshness.WorkPlanner{},
		AWSFreshnessEvents:   counter,
		Clock:                func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if freshnessStore.claimCalls != 1 {
		t.Fatalf("claim calls = %d, want 1", freshnessStore.claimCalls)
	}
	if got, want := len(store.createdRuns), 1; got != want {
		t.Fatalf("created runs = %d, want %d", got, want)
	}
	if got, want := len(store.enqueuedItems), 1; got != want {
		t.Fatalf("enqueued items = %d, want %d", got, want)
	}
	if got, want := len(freshnessStore.handedOffIDs), 1; got != want {
		t.Fatalf("handed off ids = %d, want %d", got, want)
	}
	if got, want := counter.events, 2; got != want {
		t.Fatalf("AWS freshness metric events = %d, want %d", got, want)
	}
}

func TestServiceRunActiveModeSkipsAWSFreshnessWhenPriorTargetIsOpen(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 15, 18, 30, 0, 0, time.UTC)
	trigger, err := awsfreshness.NewStoredTrigger(awsfreshness.Trigger{
		EventID:     "event-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "lambda",
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("NewStoredTrigger() error = %v", err)
	}
	freshnessStore := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{trigger}}
	counter := &fakeAWSFreshnessCounter{}
	store := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceAWSInstance(now)},
		enqueuedItems: []workflow.WorkItem{{
			CollectorKind:       scope.CollectorAWS,
			CollectorInstanceID: "collector-aws",
			ScopeID:             "aws:123456789012:us-east-1:lambda",
			AcceptanceUnitID:    `{"account_id":"123456789012","region":"us-east-1","service_kind":"lambda"}`,
		}},
	}
	service := Service{
		Config: Config{
			DeploymentMode:           deploymentModeActive,
			ClaimsEnabled:            true,
			ReconcileInterval:        time.Hour,
			ReapInterval:             time.Hour,
			ClaimLeaseTTL:            time.Minute,
			HeartbeatInterval:        20 * time.Second,
			ExpiredClaimLimit:        10,
			ExpiredClaimRequeueDelay: 5 * time.Second,
			CollectorInstances: []workflow.DesiredCollectorInstance{{
				InstanceID:    "collector-aws",
				CollectorKind: scope.CollectorAWS,
				Mode:          workflow.CollectorModeContinuous,
				Enabled:       true,
				ClaimsEnabled: true,
				Configuration: testServiceAWSConfiguration(),
			}},
		},
		Store:                store,
		AWSFreshnessTriggers: freshnessStore,
		AWSFreshnessPlanner:  freshness.WorkPlanner{},
		AWSFreshnessEvents:   counter,
		Clock:                func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got, want := len(store.createdRuns), 0; got != want {
		t.Fatalf("created runs = %d, want %d", got, want)
	}
	if got, want := len(store.enqueuedItems), 1; got != want {
		t.Fatalf("enqueued items = %d, want original open item only", got)
	}
	if got, want := len(freshnessStore.handedOffIDs), 1; got != want {
		t.Fatalf("handed off ids = %d, want %d", got, want)
	}
	if got, want := len(freshnessStore.failedIDs), 0; got != want {
		t.Fatalf("failed ids = %d, want %d", got, want)
	}
	if got, want := counter.events, 2; got != want {
		t.Fatalf("AWS freshness metric events = %d, want %d", got, want)
	}
}

func TestRunAWSFreshnessHandoffUsesDurableInstancesBetweenReconciles(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 15, 18, 30, 0, 0, time.UTC)
	trigger, err := awsfreshness.NewStoredTrigger(awsfreshness.Trigger{
		EventID:     "event-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "lambda",
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("NewStoredTrigger() error = %v", err)
	}
	freshnessStore := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{trigger}}
	store := &fakeStore{
		instances: []workflow.CollectorInstance{testServiceAWSInstance(now)},
	}
	service := Service{
		Config: Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
		},
		Store:                store,
		AWSFreshnessTriggers: freshnessStore,
		AWSFreshnessPlanner:  freshness.WorkPlanner{},
		Clock:                func() time.Time { return now },
	}

	if err := service.runAWSFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runAWSFreshnessHandoff() error = %v, want nil", err)
	}
	if freshnessStore.claimCalls != 1 {
		t.Fatalf("claim calls = %d, want 1", freshnessStore.claimCalls)
	}
	if got, want := len(store.createdRuns), 1; got != want {
		t.Fatalf("created runs = %d, want %d", got, want)
	}
	if got, want := len(store.enqueuedItems), 1; got != want {
		t.Fatalf("enqueued items = %d, want %d", got, want)
	}
	if got, want := len(freshnessStore.handedOffIDs), 1; got != want {
		t.Fatalf("handed off ids = %d, want %d", got, want)
	}
}

func TestScheduleAWSFreshnessWorkRequiresPlannerBeforeClaim(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 15, 18, 30, 0, 0, time.UTC)
	trigger, err := awsfreshness.NewStoredTrigger(awsfreshness.Trigger{
		EventID:     "event-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "lambda",
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("NewStoredTrigger() error = %v", err)
	}
	freshnessStore := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{trigger}}
	service := Service{
		Config: Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
		},
		AWSFreshnessTriggers: freshnessStore,
	}

	err = service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{
		testServiceAWSInstance(now),
	})

	if err == nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = nil, want planner error")
	}
	if freshnessStore.claimCalls != 0 {
		t.Fatalf("claim calls = %d, want 0", freshnessStore.claimCalls)
	}
}

func testServiceAWSInstance(observedAt time.Time) workflow.CollectorInstance {
	return workflow.CollectorInstance{
		InstanceID:     "collector-aws",
		CollectorKind:  scope.CollectorAWS,
		Mode:           workflow.CollectorModeContinuous,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  testServiceAWSConfiguration(),
		LastObservedAt: observedAt,
		CreatedAt:      observedAt,
		UpdatedAt:      observedAt,
	}
}

func testServiceAWSConfiguration() string {
	return `{
		"target_scopes": [{
			"account_id": "123456789012",
			"allowed_regions": ["us-east-1"],
			"allowed_services": ["lambda"]
		}]
	}`
}

// TestMarkAWSFreshnessFailedLogsWhenMarkErrors proves the best-effort
// MarkTriggersFailed call is observable: when persisting the failure-marking
// itself errors, the operator gets a WARN rather than a silent drop (#3793).
func TestMarkAWSFreshnessFailedLogsWhenMarkErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 31, 18, 30, 0, 0, time.UTC)
	var logs bytes.Buffer
	triggerStore := &fakeAWSFreshnessTriggerStore{markFailedErr: errors.New("postgres write failed")}
	service := Service{
		AWSFreshnessTriggers: triggerStore,
		Logger:               slog.New(slog.NewTextHandler(&logs, nil)),
	}

	service.markAWSFreshnessFailed(
		context.Background(),
		[]awsfreshness.StoredTrigger{{TriggerID: "aws-trigger-1"}},
		now,
		"aws_freshness_handoff_error",
		"boom",
	)

	out := logs.String()
	if !strings.Contains(out, "did not persist") {
		t.Fatalf("expected a WARN that the failure marking did not persist, got: %q", out)
	}
	if !strings.Contains(out, "postgres write failed") {
		t.Fatalf("expected the underlying error in the log, got: %q", out)
	}
}
