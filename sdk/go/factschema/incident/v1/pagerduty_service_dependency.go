// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ObservedPagerDutyServiceDependency is the schema-version-1 typed payload for
// the "incident_routing.observed_pagerduty_service_dependency" fact kind: one
// business-to-technical or technical-to-technical service dependency observed
// from PagerDuty service dependencies.
//
// Provider, DependencyID, DependentServiceID, and SupportingServiceID are
// required; every other field is optional.
type ObservedPagerDutyServiceDependency struct {
	// Provider is the incident provider token (for example "pagerduty").
	// Required.
	Provider string `json:"provider"`

	// DependencyID is the provider-assigned service dependency relationship
	// identifier. Required.
	DependencyID string `json:"dependency_id"`

	// DependencyType classifies the dependency relationship (for example
	// "business_service_dependency" or "technical_service_dependency").
	// Optional.
	DependencyType *string `json:"dependency_type,omitempty"`

	// DependentServiceID is the provider identifier of the consuming/dependent
	// service. Required.
	DependentServiceID string `json:"dependent_service_id"`

	// DependentServiceType is the dependent service kind ("business_service"
	// or "service"). Optional.
	DependentServiceType *string `json:"dependent_service_type,omitempty"`

	// DependentServiceName is the plaintext name of the dependent service.
	// Optional.
	DependentServiceName *string `json:"dependent_service_name,omitempty"`

	// SupportingServiceID is the provider identifier of the underlying
	// supporting service. Required.
	SupportingServiceID string `json:"supporting_service_id"`

	// SupportingServiceType is the supporting service kind ("business_service"
	// or "service"). Optional.
	SupportingServiceType *string `json:"supporting_service_type,omitempty"`

	// SupportingServiceName is the plaintext name of the supporting service.
	// Optional.
	SupportingServiceName *string `json:"supporting_service_name,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
