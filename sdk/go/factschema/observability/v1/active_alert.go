// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ActiveAlert is the schema-version-1 typed payload for the
// "observability.active_alert" fact kind: one live firing, pending, alerting,
// or suppressed alert observed from Grafana, Prometheus/Mimir, or Loki.
//
// Redaction by construction: carries only allowlisted structural labels,
// allowlisted annotations (summary, runbook_url), a sanitized generator URL,
// and an optional short scalar summary value. Never carries raw log bodies,
// credentials, or PII.
//
// SourceInstanceID and AlertUID are required; every other field is optional.
type ActiveAlert struct {
	// SourceInstanceID is the collector-derived source instance identity.
	// Required on every observability fact kind.
	SourceInstanceID string `json:"source_instance_id"`

	// AlertUID is the provider-assigned alert identifier or stable alert
	// fingerprint key. Required.
	AlertUID string `json:"alert_uid"`

	// Provider is the observability provider token (for example "grafana",
	// "prometheus", "mimir", "loki"). Optional.
	Provider *string `json:"provider,omitempty"`

	// Fingerprint is the provider alert fingerprint when distinct from
	// AlertUID. Optional.
	Fingerprint *string `json:"fingerprint,omitempty"`

	// RuleUID is the parent alert rule identifier. Optional.
	RuleUID *string `json:"rule_uid,omitempty"`

	// RuleName is the plaintext parent alert rule name. Optional.
	RuleName *string `json:"rule_name,omitempty"`

	// GroupName is the plaintext rule group name. Optional.
	GroupName *string `json:"group_name,omitempty"`

	// State is the active alert state (for example "firing", "pending",
	// "alerting", "suppressed"). Optional.
	State *string `json:"state,omitempty"`

	// Severity is the normalized or label-derived alert severity. Optional.
	Severity *string `json:"severity,omitempty"`

	// Labels holds allowlisted structural alert labels. Optional.
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations holds allowlisted alert annotations (for example "summary",
	// "runbook_url"). Optional.
	Annotations map[string]string `json:"annotations,omitempty"`

	// ActiveAt is the timestamp when the alert became active (RFC 3339).
	// Optional.
	ActiveAt *string `json:"active_at,omitempty"`

	// UpdatedAt is the timestamp when the alert state was last updated
	// (RFC 3339). Optional.
	UpdatedAt *string `json:"updated_at,omitempty"`

	// SanitizedGeneratorURL is the sanitized non-credential provider URL for
	// the alert query. Optional.
	SanitizedGeneratorURL *string `json:"sanitized_generator_url,omitempty"`

	// Value is an optional short scalar summary of the evaluated alert value
	// (never PII). Optional.
	Value *string `json:"value,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`
}
