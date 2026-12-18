// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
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

// TestServiceIncidentFreshnessDisabledActivationFailsUnauthorized proves a
// disabled or claims-disabled activation never routes a trigger: with no
// matching in-tree or component route the trigger fails unauthorized_target.
func TestServiceIncidentFreshnessDisabledActivationFailsUnauthorized(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	for _, tt := range []struct {
		name          string
		enabled       bool
		claimsEnabled bool
	}{
		{name: "disabled", enabled: false, claimsEnabled: true},
		{name: "claims disabled", enabled: true, claimsEnabled: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			activation := incidentComponentActivationInstance(t,
				"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
				"pagerduty:service:checkout", now)
			activation.Enabled = tt.enabled
			activation.ClaimsEnabled = tt.claimsEnabled
			triggerStore := &fakeIncidentFreshnessTriggerStore{
				claimed: []webhook.StoredIncidentFreshnessTrigger{
					incidentFreshnessStoredTrigger("trigger-pd-inactive", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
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
			if got := triggerStore.failedCall("unauthorized_target"); !reflect.DeepEqual(got, []string{"trigger-pd-inactive"}) {
				t.Fatalf("failed unauthorized_target = %#v, want [trigger-pd-inactive]", got)
			}
		})
	}
}

// TestServiceIncidentFreshnessDuplicateActivationsPickSmallestInstanceID proves
// duplicate matching activations resolve deterministically: the smallest
// instance id wins the trigger, and the multi-candidate WARN log lists
// candidates sorted so operator replays are stable.
func TestServiceIncidentFreshnessDuplicateActivationsPickSmallestInstanceID(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	// Listed largest-first so an unsorted log would read b,a while the
	// deterministic log reads a,b.
	second := incidentComponentActivationInstance(t,
		"b-activation", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", now)
	first := incidentComponentActivationInstance(t,
		"a-activation", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-duplicate", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
		},
	}
	var logs bytes.Buffer
	store := &fakeStore{instances: []workflow.CollectorInstance{second, first}}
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
		ComponentExtensionPlanner: extensionPlanner,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
		Logger:                    slog.New(slog.NewTextHandler(&logs, nil)),
	}

	if err := service.runIncidentFreshnessHandoff(context.Background()); err != nil {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(extensionPlanner.instanceIDs, []string{"a-activation"}) {
		t.Fatalf("extension planner instances = %#v, want [a-activation]", extensionPlanner.instanceIDs)
	}
	if !reflect.DeepEqual(triggerStore.handedOff, []string{"trigger-pd-duplicate"}) {
		t.Fatalf("handedOff = %#v, want [trigger-pd-duplicate]", triggerStore.handedOff)
	}
	out := logs.String()
	if !strings.Contains(out, "a-activation,b-activation") {
		t.Fatalf("expected sorted candidates a-activation,b-activation in the log, got: %q", out)
	}
	if strings.Contains(out, "b-activation,a-activation") {
		t.Fatalf("candidates log is not sorted, got: %q", out)
	}
}

// TestServiceIncidentFreshnessComponentPlannerNilFailsPlanFailed proves a
// missing component extension planner fails the routed triggers plan_failed
// (instead of stranding them) and surfaces the configuration error.
func TestServiceIncidentFreshnessComponentPlannerNilFailsPlanFailed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstance(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-no-planner", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
		},
	}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: broadExtensionEgressPolicy(),
		},
		Store:                     &fakeStore{instances: []workflow.CollectorInstance{activation}},
		PagerDutyPlanner:          pagerduty.WorkPlanner{},
		ComponentExtensionPlanner: nil,
		IncidentFreshnessTriggers: triggerStore,
		Clock:                     func() time.Time { return now },
	}

	err := service.runIncidentFreshnessHandoff(context.Background())
	if err == nil {
		t.Fatal("runIncidentFreshnessHandoff() error = nil, want missing planner error")
	}
	if !strings.Contains(err.Error(), "component extension planner is required") {
		t.Fatalf("runIncidentFreshnessHandoff() error = %v, want missing planner error", err)
	}
	if got := triggerStore.failedCall("plan_failed"); !reflect.DeepEqual(got, []string{"trigger-pd-no-planner"}) {
		t.Fatalf("failed plan_failed = %#v, want [trigger-pd-no-planner]", got)
	}
}

// incidentComponentActivationInstanceWithHostSource rebuilds the activation
// document of incidentComponentActivationInstance with the host claim's
// source_system replaced, so tests can prove a misconfigured claim never
// routes.
func incidentComponentActivationInstanceWithHostSource(
	t *testing.T,
	instanceID string,
	kind scope.CollectorKind,
	componentID string,
	hostScopeID string,
	sourceSystem string,
	now time.Time,
) workflow.CollectorInstance {
	t.Helper()
	instance := incidentComponentActivationInstance(t, instanceID, kind, componentID, hostScopeID, now)
	var cfg activation.Config
	if err := json.Unmarshal([]byte(instance.Configuration), &cfg); err != nil {
		t.Fatalf("unmarshal activation config: %v", err)
	}
	if cfg.Host == nil {
		t.Fatal("activation config has no host claim to rewrite")
	}
	cfg.Host.SourceSystem = sourceSystem
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	instance.Configuration = string(raw)
	return instance
}

// TestServiceIncidentFreshnessMismatchedHostSourceSystemFails proves a host
// claim naming another source system never matches: a PagerDuty activation
// whose claim says jira authorizes nothing, so the trigger still fails
// unauthorized_target.
func TestServiceIncidentFreshnessMismatchedHostSourceSystemFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 18, 4, 30, 0, 0, time.UTC)
	activation := incidentComponentActivationInstanceWithHostSource(t,
		"pagerduty-component", scope.CollectorPagerDuty, "dev.eshu.collector.pagerduty",
		"pagerduty:service:checkout", string(scope.CollectorJira), now)
	triggerStore := &fakeIncidentFreshnessTriggerStore{
		claimed: []webhook.StoredIncidentFreshnessTrigger{
			incidentFreshnessStoredTrigger("trigger-pd-mismatched-host", webhook.ProviderPagerDuty, "pagerduty:service:checkout", now),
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
	if got := triggerStore.failedCall("unauthorized_target"); !reflect.DeepEqual(got, []string{"trigger-pd-mismatched-host"}) {
		t.Fatalf("failed unauthorized_target = %#v, want [trigger-pd-mismatched-host]", got)
	}
}
