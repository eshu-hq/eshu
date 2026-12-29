// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package webhook

import (
	"testing"
	"time"
)

func TestNewStoredJiraIncidentFreshnessUsesProviderDeliveryAndScopeKeys(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 31, 18, 0, 0, 0, time.UTC)
	stored, err := NewStoredIncidentFreshnessTrigger(IncidentFreshnessTrigger{
		Provider:   ProviderJira,
		EventKind:  "jira:issue_updated",
		EventID:    "delivery-jira-1",
		ScopeID:    "jira:site:example",
		ResourceID: "OPS-123",
		ObservedAt: observedAt,
	}, observedAt)
	if err != nil {
		t.Fatalf("NewStoredIncidentFreshnessTrigger() error = %v, want nil", err)
	}
	if got, want := stored.DeliveryKey, "jira_cloud:delivery-jira-1"; got != want {
		t.Fatalf("DeliveryKey = %q, want %q", got, want)
	}
	if got, want := stored.FreshnessKey, "jira_cloud:jira:site:example"; got != want {
		t.Fatalf("FreshnessKey = %q, want %q", got, want)
	}
}

func TestIncidentFreshnessTriggerValidateRejectsIncompleteTriggers(t *testing.T) {
	t.Parallel()

	valid := IncidentFreshnessTrigger{
		Provider:   ProviderPagerDuty,
		EventKind:  "incident.created",
		EventID:    "delivery-1",
		ScopeID:    "pagerduty:svc:example",
		ObservedAt: time.Date(2026, time.May, 31, 18, 0, 0, 0, time.UTC),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	for name, mutate := range map[string]func(*IncidentFreshnessTrigger){
		"provider":    func(tr *IncidentFreshnessTrigger) { tr.Provider = ProviderGitHub },
		"event kind":  func(tr *IncidentFreshnessTrigger) { tr.EventKind = "" },
		"event id":    func(tr *IncidentFreshnessTrigger) { tr.EventID = "" },
		"scope id":    func(tr *IncidentFreshnessTrigger) { tr.ScopeID = "" },
		"observed at": func(tr *IncidentFreshnessTrigger) { tr.ObservedAt = time.Time{} },
	} {
		trigger := valid
		mutate(&trigger)
		if err := trigger.Validate(); err == nil {
			t.Fatalf("Validate() with missing %s error = nil, want rejection", name)
		}
	}
}

func TestNewStoredIncidentFreshnessTriggerRejectsZeroReceivedAtAndDefaultsObservedAt(t *testing.T) {
	t.Parallel()

	trigger := IncidentFreshnessTrigger{
		Provider:  ProviderPagerDuty,
		EventKind: "incident.created",
		EventID:   "delivery-1",
		ScopeID:   "pagerduty:svc:example",
	}
	if _, err := NewStoredIncidentFreshnessTrigger(trigger, time.Time{}); err == nil {
		t.Fatal("NewStoredIncidentFreshnessTrigger() with zero received_at error = nil, want rejection")
	}
	receivedAt := time.Date(2026, time.May, 31, 18, 0, 0, 0, time.UTC)
	stored, err := NewStoredIncidentFreshnessTrigger(trigger, receivedAt)
	if err != nil {
		t.Fatalf("NewStoredIncidentFreshnessTrigger() error = %v, want nil", err)
	}
	if !stored.ObservedAt.Equal(receivedAt) {
		t.Fatalf("ObservedAt = %s, want default to received_at %s", stored.ObservedAt, receivedAt)
	}
	trigger.Provider = ProviderGitHub
	if _, err := NewStoredIncidentFreshnessTrigger(trigger, receivedAt); err == nil {
		t.Fatal("NewStoredIncidentFreshnessTrigger() with unsupported provider error = nil, want rejection")
	}
}
