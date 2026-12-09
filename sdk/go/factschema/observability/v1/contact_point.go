// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ContactPoint is the schema-version-1 typed payload for the
// "observability.contact_point" fact kind: plaintext structural metadata for
// a Grafana notification contact point and routing policy matchers.
//
// Redaction by construction: carries only non-secret structural target
// identifiers (for example a PagerDuty service name/ID or Slack channel name).
// Never carries webhook URLs, tokens, routing keys, credentials, or private
// email addresses.
//
// SourceInstanceID and ContactPointUID are required; every other field is
// optional.
type ContactPoint struct {
	// SourceInstanceID is the collector-derived source instance identity.
	// Required on every observability fact kind.
	SourceInstanceID string `json:"source_instance_id"`

	// ContactPointUID is the provider-assigned contact point identifier.
	// Required.
	ContactPointUID string `json:"contact_point_uid"`

	// Provider is the observability provider token (for example "grafana").
	// Optional.
	Provider *string `json:"provider,omitempty"`

	// Name is the plaintext contact point display name. Optional.
	Name *string `json:"name,omitempty"`

	// IntegrationType is the notification receiver type (for example
	// "pagerduty", "slack", "email", "webhook", "opsgenie"). Optional.
	IntegrationType *string `json:"integration_type,omitempty"`

	// TargetIdentifier is a sanitized non-secret routing target (for example a
	// PagerDuty service name/ID or Slack channel name). Never carries webhook
	// URLs, tokens, routing keys, or private email addresses. Optional.
	TargetIdentifier *string `json:"target_identifier,omitempty"`

	// RouteMatchers holds allowlisted notification routing label matchers
	// associated with this contact point. Optional.
	RouteMatchers map[string]string `json:"route_matchers,omitempty"`

	// Routes holds structured notification routing policy entries targeting
	// this contact point (for example from Grafana /api/v1/provisioning/policies),
	// preserving multi-route trees and operator matchers. Optional.
	Routes []NotificationRoute `json:"routes,omitempty"`

	// IsDefault reports whether this contact point is the default notification
	// receiver. Optional.
	IsDefault *bool `json:"is_default,omitempty"`

	// DisableResolveMessage reports whether resolve notifications are disabled
	// for this contact point. Optional.
	DisableResolveMessage *bool `json:"disable_resolve_message,omitempty"`

	// UpdatedAt is the contact point last-update timestamp (RFC 3339).
	// Optional.
	UpdatedAt *string `json:"updated_at,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`
}

// NotificationRoute represents one notification routing policy entry
// associated with a ContactPoint, preserving multi-route trees and operator
// matchers (such as "=", "!=", "=~", "!~").
type NotificationRoute struct {
	// Matchers are the serialized label matcher expressions (for example
	// "severity=critical" or "service=~checkout.*"). Optional.
	Matchers []string `json:"matchers,omitempty"`

	// GroupBy are the label names used to group alert notifications on this
	// route. Optional.
	GroupBy []string `json:"group_by,omitempty"`

	// Continue reports whether alert matching continues to subsequent sibling
	// routes after matching this route. Optional.
	Continue *bool `json:"continue,omitempty"`

	// Receiver is the plaintext receiver or contact point name targeted by
	// this route. Optional.
	Receiver *string `json:"receiver,omitempty"`
}
