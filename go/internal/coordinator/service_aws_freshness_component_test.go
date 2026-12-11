// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/component"
	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/egress"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// recordingAWSFreshnessCounter keeps the action label of every
// eshu_dp_aws_freshness_events_total increment.
type recordingAWSFreshnessCounter struct {
	actions []string
}

func (r *recordingAWSFreshnessCounter) Add(_ context.Context, _ int64, options ...metric.AddOption) {
	attrs := metric.NewAddConfig(options).Attributes()
	value, _ := attrs.Value(attribute.Key(telemetry.MetricDimensionAction))
	r.actions = append(r.actions, value.AsString())
}

func (r *recordingAWSFreshnessCounter) count(action string) int {
	total := 0
	for _, got := range r.actions {
		if got == action {
			total++
		}
	}
	return total
}

// awsComponentTargetScopes renders a component_config block with one
// target_scopes entry.
func awsComponentTargetScopes(account string, regions, services []string) json.RawMessage {
	block := map[string]any{
		"target_scopes": []map[string]any{{
			"account_id":       account,
			"allowed_regions":  regions,
			"allowed_services": services,
			"assume_role":      map[string]any{"mode": "central_assume_role"},
		}},
	}
	raw, _ := json.Marshal(block)
	return raw
}

// awsComponentActivationInstance builds a durable collector-aws-cloud
// activation row the way registry readback stores it.
func awsComponentActivationInstance(
	t *testing.T,
	instanceID string,
	hostScopeID string,
	componentConfig json.RawMessage,
	now time.Time,
) workflow.CollectorInstance {
	t.Helper()
	cfg := activation.Config{
		SchemaVersion:    activation.ConfigSchema,
		ComponentID:      "dev.eshu.collector.aws-cloud",
		ComponentVersion: "0.1.0",
		Publisher:        "eshu-hq",
		ManifestDigest:   "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ConfigHandle:     "handle-" + instanceID,
		Host: &component.ActivationHostClaimMetadata{
			SourceSystem: string(scope.CollectorAWS),
			Scope:        component.ActivationHostClaimScope{ID: hostScopeID, Kind: string(scope.CollectorAWS)},
		},
		Runtime: activation.RuntimeConfig{
			SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
			Adapter:     component.RuntimeAdapterProcess,
		},
		ComponentConfig: componentConfig,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	return workflow.CollectorInstance{
		InstanceID:     instanceID,
		CollectorKind:  scope.CollectorAWS,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(raw),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func awsComponentTrigger(t *testing.T, eventID, account, region, service string, now time.Time) awsfreshness.StoredTrigger {
	t.Helper()
	trigger, err := awsfreshness.NewStoredTrigger(awsfreshness.Trigger{
		EventID:     eventID,
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   account,
		Region:      region,
		ServiceKind: service,
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("NewStoredTrigger() error = %v", err)
	}
	return trigger
}

// awsComponentFreshnessService wires a Service for the component route with a
// store that can answer run lookups, the way the Postgres store does.
func awsComponentFreshnessService(
	store *fakeRunLookupStore,
	triggers *fakeAWSFreshnessTriggerStore,
	counter *recordingAWSFreshnessCounter,
	now time.Time,
) Service {
	return Service{
		Config: Config{
			DeploymentMode:          deploymentModeActive,
			ClaimsEnabled:           true,
			ReconcileInterval:       30 * time.Minute,
			AWSFreshnessMinInterval: time.Hour,
			ExtensionEgressPolicy:   broadExtensionEgressPolicy(),
		},
		Store:                     store,
		AWSFreshnessTriggers:      triggers,
		AWSFreshnessPlanner:       freshness.WorkPlanner{},
		ComponentExtensionPlanner: extension.WorkPlanner{},
		AWSFreshnessEvents:        counter,
		Clock:                     func() time.Time { return now },
	}
}

func broadExtensionEgressPolicy() egress.ExtensionPolicy {
	policy, err := egress.ParseExtensionPolicyJSON(`{"mode":"broad"}`)
	if err != nil {
		panic(err)
	}
	return policy
}

// fakeRunLookupStore adds the workflow run lookup the component route uses to
// classify a suppressed admission.
type fakeRunLookupStore struct {
	*fakeStore
}

func (f fakeRunLookupStore) GetRunRequestedScopeSet(_ context.Context, runID string) (string, error) {
	for _, run := range f.createdRuns {
		if run.RunID == runID {
			return run.RequestedScopeSet, nil
		}
	}
	return "", workflow.ErrRunNotFound
}

func TestAWSFreshnessRoutesTriggerToComponentActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := awsComponentActivationInstance(t, "aws-security-123456789012",
		"aws:123456789012:us-east-1:security",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty", "securityhub", "inspector2", "trustedadvisor"}), now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 1 || len(store.enqueuedItems) != 1 {
		t.Fatalf("runs/items = %d/%d, want 1/1", len(store.createdRuns), len(store.enqueuedItems))
	}
	run, item := store.createdRuns[0], store.enqueuedItems[0]
	if run.TriggerKind != workflow.TriggerKindWebhook {
		t.Fatalf("run TriggerKind = %q, want webhook", run.TriggerKind)
	}
	if item.CollectorInstanceID != instance.InstanceID {
		t.Fatalf("item instance = %q, want %q", item.CollectorInstanceID, instance.InstanceID)
	}
	if item.ScopeID != "aws:123456789012:us-east-1:security" || item.AcceptanceUnitID != item.ScopeID {
		t.Fatalf("item scope/acceptance = %q/%q, want the host scope id", item.ScopeID, item.AcceptanceUnitID)
	}
	phase := service.instanceSchedulePhase(instance, time.Hour)
	planKey := schedule.DerivedTargetPlanKeyWithPhase("freshness", now, time.Hour, phase, schedule.PlanningModeRotating)
	expected, _, err := extension.WorkPlanner{}.PlanComponentExtensionWork(context.Background(), extension.PlanRequest{
		Instance: instance, ObservedAt: now, PlanKey: planKey, TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil || expected.RunID != run.RunID {
		t.Fatalf("run id = %q, want %q planned under the min-interval bucket key %q (%v)", run.RunID, expected.RunID, planKey, err)
	}
	if len(triggers.handedOffIDs) != 1 || len(triggers.failedIDs) != 0 || len(triggers.deferredIDs) != 0 {
		t.Fatalf("handed off/failed/deferred = %v/%v/%v, want one handed off", triggers.handedOffIDs, triggers.failedIDs, triggers.deferredIDs)
	}
	if counter.count(awsFreshnessActionCreated) != 1 {
		t.Fatalf("actions = %v, want one %s", counter.actions, awsFreshnessActionCreated)
	}
}

func TestAWSFreshnessComponentRouteRefusesUnauthorizedTarget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	cases := map[string]awsfreshness.StoredTrigger{
		"other account":       awsComponentTrigger(t, "e-1", "210987654321", "us-east-1", "guardduty", now),
		"region not allowed":  awsComponentTrigger(t, "e-2", "123456789012", "eu-west-1", "guardduty", now),
		"service not allowed": awsComponentTrigger(t, "e-3", "123456789012", "us-east-1", "lambda", now),
	}
	for name, trigger := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			instance := awsComponentActivationInstance(t, "aws-security", "aws:123456789012:us-east-1:security",
				awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty"}), now)
			store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
			triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{trigger}}
			service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)

			if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
				t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
			}
			if len(store.createdRuns) != 0 {
				t.Fatalf("created runs = %d, want 0", len(store.createdRuns))
			}
			if len(triggers.failedIDs) != 1 || triggers.failureClass != "unauthorized_target" {
				t.Fatalf("failed = %v class %q, want one unauthorized_target", triggers.failedIDs, triggers.failureClass)
			}
		})
	}
}

// TestAWSFreshnessComponentRouteTieBreak is proof (g): the narrowest matching
// entry wins, then the smallest instance id, and more than one candidate is
// reported as ambiguous.
func TestAWSFreshnessComponentRouteTieBreak(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	wide := awsComponentActivationInstance(t, "aws-a-wide", "aws:123456789012:us-east-1:core",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty", "securityhub", "inspector2"}), now)
	narrowZ := awsComponentActivationInstance(t, "aws-z-narrow", "aws:123456789012:us-east-1:gd-z",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty"}), now)
	narrowM := awsComponentActivationInstance(t, "aws-m-narrow", "aws:123456789012:us-east-1:gd-m",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty"}), now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)

	instances := []workflow.CollectorInstance{wide, narrowZ, narrowM}
	if err := service.scheduleAWSFreshnessWork(context.Background(), now, instances); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.enqueuedItems) != 1 || store.enqueuedItems[0].CollectorInstanceID != "aws-m-narrow" {
		t.Fatalf("items = %#v, want one item for aws-m-narrow", store.enqueuedItems)
	}
	if counter.count(awsFreshnessActionRouteAmbiguous) != 1 {
		t.Fatalf("actions = %v, want one %s", counter.actions, awsFreshnessActionRouteAmbiguous)
	}
}

// TestAWSFreshnessComponentRouteAWSGlobalTrigger is proof (h): a global
// service trigger carries region aws-global, which no allowed_regions list
// names, and still routes on account and service.
func TestAWSFreshnessComponentRouteAWSGlobalTrigger(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := awsComponentActivationInstance(t, "aws-core", "aws:123456789012:us-east-1:core",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"iam", "lambda"}), now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "iam-1", "123456789012", awsfreshness.GlobalRegion, "iam", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.enqueuedItems) != 1 || store.enqueuedItems[0].ScopeID != "aws:123456789012:us-east-1:core" {
		t.Fatalf("items = %#v, want one item on the core host scope", store.enqueuedItems)
	}
	if len(triggers.handedOffIDs) != 1 {
		t.Fatalf("handed off = %v, want the global trigger", triggers.handedOffIDs)
	}
}

// TestAWSFreshnessComponentRouteSkipsUnroutableActivation proves a malformed
// target_scopes block is never guessed at: the activation is skipped with a
// counter, and a well-formed sibling still routes.
func TestAWSFreshnessComponentRouteSkipsUnroutableActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	broken := awsComponentActivationInstance(t, "aws-a-broken", "aws:123456789012:us-east-1:broken",
		json.RawMessage(`{"target_scopes":[{"account_id":123456789012,"allowed_regions":["us-east-1"],"allowed_services":["guardduty"]}]}`), now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)

	if err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{broken}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.createdRuns) != 0 || triggers.failureClass != "unauthorized_target" {
		t.Fatalf("runs = %d, failure class %q; want no run and unauthorized_target", len(store.createdRuns), triggers.failureClass)
	}
	if counter.count(awsFreshnessActionRouteUnroutable) != 1 {
		t.Fatalf("actions = %v, want one %s", counter.actions, awsFreshnessActionRouteUnroutable)
	}

	valid := awsComponentActivationInstance(t, "aws-b-valid", "aws:123456789012:us-east-1:valid",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"guardduty"}), now)
	triggers2 := &fakeAWSFreshnessTriggerStore{claimed: triggers.claimed}
	service2 := awsComponentFreshnessService(store, triggers2, &recordingAWSFreshnessCounter{}, now)
	if err := service2.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{broken, valid}); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.enqueuedItems) != 1 || store.enqueuedItems[0].CollectorInstanceID != "aws-b-valid" {
		t.Fatalf("items = %#v, want one item for aws-b-valid", store.enqueuedItems)
	}
}

// TestAWSFreshnessInTreeRouteStaysFirst proves the in-tree route is unchanged:
// when an in-tree instance authorizes the target, the component activation
// is never considered and the in-tree plan key bucket is used.
func TestAWSFreshnessInTreeRouteStaysFirst(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	activationInstance := awsComponentActivationInstance(t, "aws-a-component", "aws:123456789012:us-east-1:core",
		awsComponentTargetScopes("123456789012", []string{"us-east-1"}, []string{"lambda"}), now)
	store := &fakeRunLookupStore{fakeStore: &fakeStore{}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "l-1", "123456789012", "us-east-1", "lambda", now),
	}}
	service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)

	instances := []workflow.CollectorInstance{activationInstance, testServiceAWSInstance(now)}
	if err := service.scheduleAWSFreshnessWork(context.Background(), now, instances); err != nil {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want nil", err)
	}
	if len(store.enqueuedItems) != 1 || store.enqueuedItems[0].CollectorInstanceID != "collector-aws" {
		t.Fatalf("items = %#v, want the in-tree collector-aws item", store.enqueuedItems)
	}
	if want := "aws:collector-aws:webhook:" + service.awsFreshnessPlanKey(now); store.createdRuns[0].RunID != want {
		t.Fatalf("run id = %q, want in-tree %q", store.createdRuns[0].RunID, want)
	}
}
