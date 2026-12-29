// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package webhook

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Validate checks that an incident freshness trigger is scoped to one
// configured source collector target.
func (t IncidentFreshnessTrigger) Validate() error {
	t = t.normalized()
	switch t.Provider {
	case ProviderPagerDuty, ProviderJira:
	default:
		return fmt.Errorf("unsupported incident freshness provider %q", t.Provider)
	}
	if t.EventKind == "" {
		return fmt.Errorf("incident freshness event_kind is required")
	}
	if t.EventID == "" {
		return fmt.Errorf("incident freshness event_id is required")
	}
	if t.ScopeID == "" {
		return fmt.Errorf("incident freshness scope_id is required")
	}
	if t.ObservedAt.IsZero() {
		return fmt.Errorf("incident freshness observed_at must not be zero")
	}
	return nil
}

// NewStoredIncidentFreshnessTrigger builds durable keys for a validated
// incident source refresh trigger.
func NewStoredIncidentFreshnessTrigger(
	trigger IncidentFreshnessTrigger,
	receivedAt time.Time,
) (StoredIncidentFreshnessTrigger, error) {
	if receivedAt.IsZero() {
		return StoredIncidentFreshnessTrigger{}, fmt.Errorf("received_at must not be zero")
	}
	trigger = trigger.normalized()
	if trigger.ObservedAt.IsZero() {
		trigger.ObservedAt = receivedAt.UTC()
	}
	if err := trigger.Validate(); err != nil {
		return StoredIncidentFreshnessTrigger{}, err
	}
	freshnessKey := trigger.FreshnessKey()
	return StoredIncidentFreshnessTrigger{
		IncidentFreshnessTrigger: trigger,
		TriggerID:                facts.StableID("IncidentFreshnessTrigger", map[string]any{"freshness_key": freshnessKey}),
		DeliveryKey:              trigger.DeliveryKey(),
		FreshnessKey:             freshnessKey,
		Status:                   TriggerStatusQueued,
		ReceivedAt:               receivedAt.UTC(),
		UpdatedAt:                receivedAt.UTC(),
	}, nil
}

// DeliveryKey returns the duplicate-delivery identity for this webhook event.
func (t IncidentFreshnessTrigger) DeliveryKey() string {
	t = t.normalized()
	return strings.Join([]string{string(t.Provider), t.EventID}, ":")
}

// FreshnessKey returns the coalescing identity for targeted incident refresh.
func (t IncidentFreshnessTrigger) FreshnessKey() string {
	t = t.normalized()
	return strings.Join([]string{string(t.Provider), t.ScopeID}, ":")
}

func (t IncidentFreshnessTrigger) normalized() IncidentFreshnessTrigger {
	t.Provider = Provider(strings.TrimSpace(string(t.Provider)))
	t.EventKind = strings.TrimSpace(t.EventKind)
	t.EventID = strings.TrimSpace(t.EventID)
	t.ScopeID = strings.TrimSpace(t.ScopeID)
	t.ResourceID = strings.TrimSpace(t.ResourceID)
	t.ObservedAt = t.ObservedAt.UTC()
	return t
}
