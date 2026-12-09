// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// IncidentAlert is the schema-version-1 typed payload for the "incident.alert"
// fact kind: one credential-redacted summary of an alert grouped under a
// PagerDuty incident (/incidents/{id}/alerts).
//
// Redaction by construction: carries only sanitized summary metadata, status,
// severity, service/rule/integration names, and a sanitized source URL. Never
// carries raw alert bodies, credentials, webhook secrets, or routing keys.
//
// Provider, AlertID, and IncidentID are required; every other field is
// optional.
type IncidentAlert struct {
	// Provider is the incident provider token (for example "pagerduty").
	// Required.
	Provider string `json:"provider"`

	// AlertID is the provider-assigned alert identifier. Required.
	AlertID string `json:"alert_id"`

	// IncidentID is the parent provider incident identifier. Required.
	IncidentID string `json:"incident_id"`

	// ServiceID is the affected service's provider identifier. Optional.
	ServiceID *string `json:"service_id,omitempty"`

	// ServiceName is the plaintext affected service name. Optional.
	ServiceName *string `json:"service_name,omitempty"`

	// Status is the alert status ("triggered" or "resolved"). Optional.
	Status *string `json:"status,omitempty"`

	// Severity is the normalized alert severity. Optional.
	Severity *string `json:"severity,omitempty"`

	// Summary is the sanitized alert summary text. Optional.
	Summary *string `json:"summary,omitempty"`

	// AlertKey is the alert deduplication key, sanitized/redacted if
	// credential-like. Optional.
	AlertKey *string `json:"alert_key,omitempty"`

	// Source is the originating alert source token. Optional.
	Source *string `json:"source,omitempty"`

	// IntegrationName is the plaintext PagerDuty integration name that
	// received the alert. Optional.
	IntegrationName *string `json:"integration_name,omitempty"`

	// RuleName is the plaintext alerting rule name extracted from the alert
	// metadata when available. Optional.
	RuleName *string `json:"rule_name,omitempty"`

	// SanitizedSourceURL is the sanitized non-credential source URL for the
	// alert. Optional.
	SanitizedSourceURL *string `json:"sanitized_source_url,omitempty"`

	// CreatedAt is the alert creation timestamp (RFC 3339). Optional.
	CreatedAt *string `json:"created_at,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
