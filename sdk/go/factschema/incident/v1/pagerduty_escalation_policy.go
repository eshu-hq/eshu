// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ObservedPagerDutyEscalationPolicy is the schema-version-1 typed payload for
// the "incident_routing.observed_pagerduty_escalation_policy" fact kind: one
// live PagerDuty escalation policy observed from the PagerDuty REST API.
//
// Redaction by construction: carries only policy, team, service, schedule, and
// user IDs and display names. Never carries user phone, SMS, private email,
// credentials, or routing keys.
//
// Provider and PolicyID are required; every other field is optional.
type ObservedPagerDutyEscalationPolicy struct {
	// Provider is the incident provider token (for example "pagerduty").
	// Required.
	Provider string `json:"provider"`

	// PolicyID is the provider-assigned escalation policy identifier. Required.
	PolicyID string `json:"policy_id"`

	// Name is the plaintext escalation policy name. Optional.
	Name *string `json:"name,omitempty"`

	// Description is the plaintext escalation policy description. Optional.
	Description *string `json:"description,omitempty"`

	// NumLoops is the number of times the escalation policy repeats if
	// unacknowledged. Optional.
	NumLoops *int `json:"num_loops,omitempty"`

	// TeamIDs are the identifiers of teams associated with this policy.
	// Optional.
	TeamIDs []string `json:"team_ids,omitempty"`

	// TeamNames are the plaintext names of teams associated with this policy.
	// Optional.
	TeamNames []string `json:"team_names,omitempty"`

	// ServiceIDs are the identifiers of services using this escalation policy.
	// Optional.
	ServiceIDs []string `json:"service_ids,omitempty"`

	// ServiceNames are the plaintext names of services using this escalation
	// policy. Optional.
	ServiceNames []string `json:"service_names,omitempty"`

	// Rules are the ordered escalation tiers in this policy. Optional.
	Rules []EscalationRule `json:"rules,omitempty"`

	// SanitizedHTMLURL is the sanitized PagerDuty web HTML URL for the
	// escalation policy. Optional.
	SanitizedHTMLURL *string `json:"sanitized_html_url,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}

// EscalationRule represents one escalation tier inside an
// ObservedPagerDutyEscalationPolicy.
type EscalationRule struct {
	// RuleID is the provider-assigned escalation rule identifier. Optional.
	RuleID *string `json:"rule_id,omitempty"`

	// EscalationDelayInMinutes is the wait interval before advancing to the
	// next escalation tier. Optional.
	EscalationDelayInMinutes *int `json:"escalation_delay_in_minutes,omitempty"`

	// Targets are the schedules or users notified at this escalation tier.
	// Optional.
	Targets []EscalationTarget `json:"targets,omitempty"`
}

// EscalationTarget identifies one schedule or user referenced by an
// EscalationRule using display names and IDs only — never phone, SMS, or
// email contact methods.
type EscalationTarget struct {
	// TargetID is the provider-assigned schedule or user identifier. Optional.
	TargetID *string `json:"target_id,omitempty"`

	// TargetType is the PagerDuty target reference type (for example
	// "schedule_reference" or "user_reference"). Optional.
	TargetType *string `json:"target_type,omitempty"`

	// TargetName is the plaintext display name of the schedule or user.
	// Optional.
	TargetName *string `json:"target_name,omitempty"`
}
