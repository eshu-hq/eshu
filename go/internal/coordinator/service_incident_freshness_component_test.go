// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/jira"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/pagerduty"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// incidentComponentActivationInstance builds a PagerDuty/Jira satellite
// collector activation row the way registry readback stores it: an
// eshu.component.instance.v1 document whose host claim names the incident
// scope the activation serves.
func incidentComponentActivationInstance(
	t *testing.T,
	instanceID string,
	kind scope.CollectorKind,
	componentID string,
	hostScopeID string,
	now time.Time,
) workflow.CollectorInstance {
	t.Helper()
	cfg := activation.Config{
		SchemaVersion:    activation.ConfigSchema,
		ComponentID:      componentID,
		ComponentVersion: "0.1.0",
		Publisher:        "eshu-hq",
		ManifestDigest:   "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		ConfigHandle:     "handle-" + instanceID,
		Host: &component.ActivationHostClaimMetadata{
			SourceSystem: string(kind),
			Scope:        component.ActivationHostClaimScope{ID: hostScopeID, Kind: string(kind)},
		},
		Runtime: activation.RuntimeConfig{
			SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
			Adapter:     component.RuntimeAdapterProcess,
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	return workflow.CollectorInstance{
		InstanceID:     instanceID,
		CollectorKind:  kind,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(raw),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

// TestServiceRunActiveModeHandsIncidentFreshnessToPagerDutyActivation proves
// the #12977 fix: a PagerDuty webhook trigger for a scope no in-tree instance
// authorizes is handed to the matching dev.eshu.collector.pagerduty component
// activation via ComponentExtensionPlanner instead of failing with
// unauthorized_target.
func TestServiceRunActiveModeHandsIncidentFreshnessToPagerDutyActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstance(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-component", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
		},
	}
	store := &fakeStore{instances: []workflow.CollectorInstance{activation}}
	extensionPlanner := &recordingExtensionPlanner{}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: broadExtensionEgressPolicy(),
		},
		Store:                     store,
		PagerDutyPlanner:          pagerduty.WorkPlanner{},
		JiraPlanner:               jira.WorkPlanner{},
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(extensionPlanner.instanceIDs, []string{"pagerduty-component"}) {
		t.Fatalf("extension planner instances = %#v, want [pagerduty-component]", extensionPlanner.instanceIDs)
	}
	if got := len(store.enqueuedItems); got != 1 {
		t.Fatalf("enqueued items = %d, want 1", got)
	}
	if got := store.enqueuedItems[0].CollectorInstanceID; got != "pagerduty-component" {
		t.Fatalf("enqueued instance = %q, want pagerduty-component", got)
	}
	if !reflect.DeepEqual(triggerStore.handedOff, []string{"trigger-pd-component"}) {
		t.Fatalf("handedOff = %#v, want [trigger-pd-component]", triggerStore.handedOff)
	}
	if len(triggerStore.failed) != 0 {
		t.Fatalf("failed = %#v, want none", triggerStore.failed)
	}
	for _, run := range store.createdRuns {
		if run.TriggerKind != workflow.TriggerKindWebhook {
			t.Fatalf("created run %#v has TriggerKind %q, want webhook", run.RunID, run.TriggerKind)
		}
	}
}

// TestServiceRunActiveModeHandsIncidentFreshnessToJiraActivation proves the
// Jira half of the #12977 component handoff.
func TestServiceRunActiveModeHandsIncidentFreshnessToJiraActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstance(t,
		"jira-component", scope.CollectorJira, "dev.eshu.collector.jira",
		"jira:site:ops", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-jira-component", webhook.ProviderJira, "jira:site:ops", now),
		},
	}
	store := &fakeStore{instances: []workflow.CollectorInstance{activation}}
	extensionPlanner := &recordingExtensionPlanner{}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: broadExtensionEgressPolicy(),
		},
		Store:                     store,
		PagerDutyPlanner:          pagerduty.WorkPlanner{},
		JiraPlanner:               jira.WorkPlanner{},
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(extensionPlanner.instanceIDs, []string{"jira-component"}) {
		t.Fatalf("extension planner instances = %#v, want [jira-component]", extensionPlanner.instanceIDs)
	}
	if !reflect.DeepEqual(triggerStore.handedOff, []string{"trigger-jira-component"}) {
		t.Fatalf("handedOff = %#v, want [trigger-jira-component]", triggerStore.handedOff)
	}
	if len(triggerStore.failed) != 0 {
		t.Fatalf("failed = %#v, want none", triggerStore.failed)
	}
}

// TestServiceIncidentFreshnessPrefersInTreeOverActivation proves backward
// compatibility: when an in-tree instance authorizes the trigger scope, the
// in-tree planner (not the component route) receives the trigger.
func TestServiceIncidentFreshnessPrefersInTreeOverActivation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	inTree := testServicePagerDutyInstance(now)
	activation := incidentComponentActivationInstance(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:account:example", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-intree", webhook.ProviderPagerDuty, "pagerduty:account:example", now),
		},
	}
	store := &fakeStore{instances: []workflow.CollectorInstance{inTree, activation}}
	inTreePlanner := &fakePagerDutyPlanner{run: workflow.Run{
		RunID:              "pagerduty-intree-freshness",
		TriggerKind:        workflow.TriggerKindWebhook,
		Status:             workflow.RunStatusCollectionPending,
		RequestedScopeSet:  "{}",
		RequestedCollector: string(scope.CollectorPagerDuty),
		CreatedAt:          now,
		UpdatedAt:          now,
	}}
	extensionPlanner := &recordingExtensionPlanner{}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: broadExtensionEgressPolicy(),
		},
		Store:                     store,
		PagerDutyPlanner:          inTreePlanner,
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if len(inTreePlanner.requests) != 1 {
		t.Fatalf("in-tree planner requests = %d, want 1", len(inTreePlanner.requests))
	}
	if len(extensionPlanner.instanceIDs) != 0 {
		t.Fatalf("extension planner instances = %#v, want none (in-tree wins)", extensionPlanner.instanceIDs)
	}
	if !reflect.DeepEqual(triggerStore.handedOff, []string{"trigger-pd-intree"}) {
		t.Fatalf("handedOff = %#v, want [trigger-pd-intree]", triggerStore.handedOff)
	}
}

// TestServiceIncidentFreshnessActivationScopeMismatchFails proves a component
// activation serving a different scope does not authorize the trigger: with
// no matching in-tree or component route the trigger still fails
// unauthorized_target.
func TestServiceIncidentFreshnessActivationScopeMismatchFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstance(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:other", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-mismatch", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
		},
	}
	extensionPlanner := &recordingExtensionPlanner{}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: broadExtensionEgressPolicy(),
		},
		Store:                     &fakeStore{instances: []workflow.CollectorInstance{activation}},
		PagerDutyPlanner:          pagerduty.WorkPlanner{},
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if len(extensionPlanner.instanceIDs) != 0 {
		t.Fatalf("extension planner instances = %#v, want none", extensionPlanner.instanceIDs)
	}
	if got := triggerStore.failedCall("unauthorized_target"); !reflect.DeepEqual(got, []string{"trigger-pd-mismatch"}) {
		t.Fatalf("failed unauthorized_target = %#v, want [trigger-pd-mismatch]", got)
	}
	if len(triggerStore.handedOff) != 0 {
		t.Fatalf("handedOff = %#v, want none", triggerStore.handedOff)
	}
}

// TestServiceIncidentFreshnessComponentEgressDenied proves the hosted
// extension egress policy gates the component route: a denied activation
// fails its triggers egress_denied without planning work.
func TestServiceIncidentFreshnessComponentEgressDenied(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstance(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-denied", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
		},
	}
	extensionPlanner := &recordingExtensionPlanner{}
	service := Service{
		Config: Config{
			DeploymentMode:    deploymentModeActive,
			ClaimsEnabled:     true,
			ReconcileInterval: time.Hour,
			// Zero ExtensionEgressPolicy denies every component route.
		},
		Store:                     &fakeStore{instances: []workflow.CollectorInstance{activation}},
		PagerDutyPlanner:          pagerduty.WorkPlanner{},
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if len(extensionPlanner.instanceIDs) != 0 {
		t.Fatalf("extension planner instances = %#v, want none (egress denied)", extensionPlanner.instanceIDs)
	}
	if got := triggerStore.failedCall("egress_denied"); !reflect.DeepEqual(got, []string{"trigger-pd-denied"}) {
		t.Fatalf("failed egress_denied = %#v, want [trigger-pd-denied]", got)
	}
}
