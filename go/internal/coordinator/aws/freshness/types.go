// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// EventKind identifies the normalized AWS provider signal family.
type EventKind string

const (
	// EventKindConfigChange represents an AWS Config resource change signal.
	EventKindConfigChange EventKind = "config_change"
	// EventKindCloudTrailAPI represents an EventBridge CloudTrail API signal.
	EventKindCloudTrailAPI EventKind = "cloudtrail_api"
)

// TriggerStatus describes durable AWS freshness trigger handoff state.
type TriggerStatus string

const (
	// TriggerStatusQueued means the trigger is waiting for workflow handoff.
	TriggerStatusQueued TriggerStatus = "queued"
	// TriggerStatusClaimed means a handoff actor owns the trigger row.
	TriggerStatusClaimed TriggerStatus = "claimed"
	// TriggerStatusHandedOff means workflow work items were created.
	TriggerStatusHandedOff TriggerStatus = "handed_off"
	// TriggerStatusFailed means handoff failed and needs operator attention.
	TriggerStatusFailed TriggerStatus = "failed"
)

const (
	// MaxResourceARNBytes bounds Trigger.ResourceARN and ResourceDeltaHint.ResourceARN.
	MaxResourceARNBytes = 512
	// MaxChangeMarkerBytes bounds Trigger.ChangeMarker and ResourceDeltaHint.ChangeMarker.
	MaxChangeMarkerBytes = 256
)

// DeltaAction classifies the conservative resource mutation direction carried
// by a freshness trigger.
type DeltaAction string

const (
	// DeltaActionUpsert indicates a resource was created or updated.
	DeltaActionUpsert DeltaAction = "upsert"
	// DeltaActionDelete indicates a resource was deleted.
	DeltaActionDelete DeltaAction = "delete"
	// DeltaActionUnknown indicates the mutation direction could not be
	// classified conservatively, so callers must fall back to a full slice scan.
	DeltaActionUnknown DeltaAction = "unknown"
)

// ReconciliationMode identifies whether a coalesced batch can be satisfied via
// bounded per-resource delta hints or requires an authoritative full slice scan.
type ReconciliationMode string

const (
	// ReconciliationModeResourceDelta applies bounded per-resource upsert/delete hints.
	ReconciliationModeResourceDelta ReconciliationMode = "resource_delta"
	// ReconciliationModeFullBackstop performs an authoritative full slice scan.
	ReconciliationModeFullBackstop ReconciliationMode = "full_backstop"
)

// Trigger is one normalized AWS freshness event targeted at a scan tuple.
// Raw AWS Config configuration bodies are never retained on Trigger.
type Trigger struct {
	EventID      string
	Kind         EventKind
	AccountID    string
	Region       string
	ServiceKind  string
	ResourceType string
	ResourceID   string
	ObservedAt   time.Time
	DeltaAction  DeltaAction
	ResourceARN  string
	ChangeMarker string
}

// StoredTrigger is the durable coalesced form of a Trigger.
type StoredTrigger struct {
	Trigger
	TriggerID      string
	DeliveryKey    string
	FreshnessKey   string
	Status         TriggerStatus
	DuplicateCount int
	ReceivedAt     time.Time
	UpdatedAt      time.Time
	// ClaimFencingToken is the value ClaimQueuedTriggers stamped for the
	// current claim holder (#4576). It is the fencing token a caller must
	// present back to MarkTriggersHandedOff/MarkTriggersFailed: the store
	// only completes a trigger whose row still carries this exact token,
	// so a stale claimant whose lease expired and was reaped by
	// ReapExpiredTriggerClaims — and whose trigger was then re-claimed by
	// a different owner, bumping the token again — can never complete the
	// newer claim it no longer holds.
	ClaimFencingToken int64
}

// Target is the existing AWS collector claim target derived from a trigger.
type Target struct {
	AccountID   string
	Region      string
	ServiceKind string
}

// Validate checks that a trigger is bounded to a supported AWS scan tuple.
func (t Trigger) Validate() error {
	t = t.normalized()
	if t.EventID == "" {
		return fmt.Errorf("aws freshness trigger requires event_id")
	}
	switch t.Kind {
	case EventKindConfigChange, EventKindCloudTrailAPI:
	default:
		return fmt.Errorf("unsupported aws freshness event kind %q", t.Kind)
	}
	if !isAWSAccountID(t.AccountID) {
		return fmt.Errorf("account_id must be a 12-digit AWS account ID")
	}
	if t.Region == "" {
		return fmt.Errorf("region is required")
	}
	if strings.Contains(t.Region, "*") {
		return fmt.Errorf("region must not contain wildcard")
	}
	if t.ServiceKind == "" {
		return fmt.Errorf("service_kind is required")
	}
	if strings.Contains(t.ServiceKind, "*") {
		return fmt.Errorf("service_kind must not contain wildcard")
	}
	if !SupportsServiceKind(t.ServiceKind) {
		return fmt.Errorf("unsupported service_kind %q", t.ServiceKind)
	}
	if t.ObservedAt.IsZero() {
		return fmt.Errorf("observed_at must not be zero")
	}
	switch t.DeltaAction {
	case "", DeltaActionUpsert, DeltaActionDelete, DeltaActionUnknown:
	default:
		return fmt.Errorf("unsupported delta_action %q", t.DeltaAction)
	}
	if len(t.ResourceARN) > MaxResourceARNBytes {
		return fmt.Errorf("resource_arn exceeds %d bytes", MaxResourceARNBytes)
	}
	if containsDisallowedControlByte(t.ResourceARN) {
		return fmt.Errorf("resource_arn must not contain CR, LF, or NUL bytes")
	}
	if len(t.ChangeMarker) > MaxChangeMarkerBytes {
		return fmt.Errorf("change_marker exceeds %d bytes", MaxChangeMarkerBytes)
	}
	if containsDisallowedControlByte(t.ChangeMarker) {
		return fmt.Errorf("change_marker must not contain CR, LF, or NUL bytes")
	}
	return nil
}

// Target returns the AWS collector claim target for this trigger.
func (t Trigger) Target() Target {
	t = t.normalized()
	return Target{
		AccountID:   t.AccountID,
		Region:      t.Region,
		ServiceKind: t.ServiceKind,
	}
}

// NewStoredTrigger builds durable keys for a validated freshness trigger.
func NewStoredTrigger(trigger Trigger, receivedAt time.Time) (StoredTrigger, error) {
	if receivedAt.IsZero() {
		return StoredTrigger{}, fmt.Errorf("received_at must not be zero")
	}
	trigger = trigger.normalized()
	if err := trigger.Validate(); err != nil {
		return StoredTrigger{}, err
	}
	deliveryKey := trigger.deliveryKey()
	freshnessKey := trigger.Target().FreshnessKey()
	return StoredTrigger{
		Trigger:      trigger,
		TriggerID:    facts.StableID("AWSFreshnessTrigger", map[string]any{"freshness_key": freshnessKey}),
		DeliveryKey:  deliveryKey,
		FreshnessKey: freshnessKey,
		Status:       TriggerStatusQueued,
		ReceivedAt:   receivedAt.UTC(),
		UpdatedAt:    receivedAt.UTC(),
	}, nil
}

// FreshnessKey returns the coalescing identity for targeted AWS refresh.
func (t Target) FreshnessKey() string {
	return strings.Join([]string{
		strings.TrimSpace(t.AccountID),
		strings.TrimSpace(t.Region),
		strings.TrimSpace(t.ServiceKind),
	}, ":")
}

// ScopeID returns the AWS collector scope for the target tuple.
func (t Target) ScopeID() string {
	return "aws:" + t.FreshnessKey()
}

// AcceptanceUnitID returns the JSON payload consumed by the AWS claim runtime.
func (t Target) AcceptanceUnitID() (string, error) {
	payload := struct {
		AccountID   string `json:"account_id"`
		Region      string `json:"region"`
		ServiceKind string `json:"service_kind"`
	}{
		AccountID:   strings.TrimSpace(t.AccountID),
		Region:      strings.TrimSpace(t.Region),
		ServiceKind: strings.TrimSpace(t.ServiceKind),
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode AWS freshness acceptance unit: %w", err)
	}
	return string(encoded), nil
}

func (t Trigger) normalized() Trigger {
	t.EventID = strings.TrimSpace(t.EventID)
	t.Kind = EventKind(strings.TrimSpace(string(t.Kind)))
	t.AccountID = strings.TrimSpace(t.AccountID)
	t.Region = strings.TrimSpace(t.Region)
	t.ServiceKind = strings.TrimSpace(t.ServiceKind)
	t.ResourceType = strings.TrimSpace(t.ResourceType)
	t.ResourceID = strings.TrimSpace(t.ResourceID)
	t.ObservedAt = t.ObservedAt.UTC()
	t.DeltaAction = DeltaAction(strings.TrimSpace(string(t.DeltaAction)))
	t.ResourceARN = strings.TrimSpace(t.ResourceARN)
	t.ChangeMarker = strings.TrimSpace(t.ChangeMarker)
	return t
}

func containsDisallowedControlByte(value string) bool {
	return strings.IndexAny(value, "\x00\r\n") >= 0
}

func (t Trigger) deliveryKey() string {
	return strings.Join([]string{
		string(t.Kind),
		t.EventID,
		t.AccountID,
		t.Region,
	}, ":")
}

func isAWSAccountID(value string) bool {
	if len(value) != 12 {
		return false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}
