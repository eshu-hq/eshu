// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed Status members for CloudTrustedAdvisorCheck.Status and
// CloudTrustedAdvisorResource.Status.
const (
	TrustedAdvisorStatusError   = "ERROR"
	TrustedAdvisorStatusWarning = "WARNING"
	TrustedAdvisorStatusOK      = "OK"
)

// Closed Source members for CloudTrustedAdvisorCheck.Source and optional
// CloudTrustedAdvisorResource.Source.
const (
	TrustedAdvisorSourceTACheck             = "ta_check"
	TrustedAdvisorSourceSecurityHub         = "security_hub"
	TrustedAdvisorSourceRDS                 = "rds"
	TrustedAdvisorSourceWellArchitected     = "well_architected"
	TrustedAdvisorSourceComputeOptimizer    = "compute_optimizer"
	TrustedAdvisorSourceCostOptimizationHub = "cost_optimization_hub"
	TrustedAdvisorSourceOther               = "other"
)

// CloudTrustedAdvisorCheck is the schema-version-1 typed payload for the
// "cloud_trusted_advisor_check" fact kind (Contract System v1 §3.1). It
// captures check- or recommendation-level posture status and resource counts
// from AWS Trusted Advisor and integrated advisor sources.
type CloudTrustedAdvisorCheck struct {
	// Provider identifies the cloud provider (for example "aws"). Required and
	// non-empty.
	Provider string `json:"provider"`

	// AccountID identifies the cloud account where the check was evaluated.
	// Required and non-empty.
	AccountID string `json:"account_id"`

	// CheckID is the provider check or recommendation identifier. Required and
	// non-empty.
	CheckID string `json:"check_id"`

	// DedupKey is the canonical deduplication key across Trusted Advisor APIs
	// and integrated recommendation feeds. Required and non-empty.
	DedupKey string `json:"dedup_key"`

	// Name is the human-readable check or recommendation name. Required and
	// non-empty.
	Name string `json:"name"`

	// Status is the closed check evaluation status: "ERROR", "WARNING", or
	// "OK". Required.
	Status string `json:"status" jsonschema:"enum=ERROR,enum=WARNING,enum=OK"`

	// Source is the closed upstream recommendation source: "ta_check",
	// "security_hub", "rds", "well_architected", "compute_optimizer",
	// "cost_optimization_hub", or "other". Required.
	Source string `json:"source" jsonschema:"enum=ta_check,enum=security_hub,enum=rds,enum=well_architected,enum=compute_optimizer,enum=cost_optimization_hub,enum=other"`

	// ErrorCount is the non-negative count of resources in ERROR state.
	// Required.
	ErrorCount int64 `json:"error_count"`

	// WarningCount is the non-negative count of resources in WARNING state.
	// Required.
	WarningCount int64 `json:"warning_count"`

	// OKCount is the non-negative count of resources in OK state. Required.
	OKCount int64 `json:"ok_count"`

	// SuppressedCount is the non-negative count of excluded or suppressed
	// resources. Required.
	SuppressedCount int64 `json:"suppressed_count"`

	// CollectorInstanceID is the collector runtime instance that observed this
	// check summary. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// Region identifies the cloud region when the check is regional. Optional.
	Region *string `json:"region,omitempty"`

	// RecommendationARN is the Trusted Advisor recommendation ARN when
	// available. Optional.
	RecommendationARN *string `json:"recommendation_arn,omitempty"`

	// AWSService identifies the primary AWS service evaluated by the check.
	// Optional.
	AWSService *string `json:"aws_service,omitempty"`

	// Category is the advisor check category (for example "security",
	// "fault_tolerance", "cost_optimizing"). Optional.
	Category *string `json:"category,omitempty"`

	// Pillars lists the Well-Architected or advisor pillars covered by the
	// check. Optional.
	Pillars []string `json:"pillars,omitempty"`

	// Description is the sanitized summary description of the check. Optional.
	Description *string `json:"description,omitempty"`

	// RecommendedAction is the sanitized remediation guidance for the check.
	// Optional.
	RecommendedAction *string `json:"recommended_action,omitempty"`

	// LastUpdatedAt is the RFC3339 timestamp when the check summary was last
	// updated. Optional.
	LastUpdatedAt *string `json:"last_updated_at,omitempty" jsonschema:"format=date-time"`

	// ConsoleURL is the deep link to the check in the cloud console, when
	// available. Optional.
	ConsoleURL *string `json:"console_url,omitempty"`
}

// CloudTrustedAdvisorResource is the schema-version-1 typed payload for the
// "cloud_trusted_advisor_resource" fact kind (Contract System v1 §3.1). It
// captures one flagged or evaluated resource under a Trusted Advisor check.
type CloudTrustedAdvisorResource struct {
	// Provider identifies the cloud provider (for example "aws"). Required and
	// non-empty.
	Provider string `json:"provider"`

	// AccountID identifies the cloud account where the resource was evaluated.
	// Required and non-empty.
	AccountID string `json:"account_id"`

	// CheckID is the parent check or recommendation identifier. Required and
	// non-empty.
	CheckID string `json:"check_id"`

	// ResourceID is the advisor evaluation resource identifier. Required and
	// non-empty.
	ResourceID string `json:"resource_id"`

	// DedupKey is the canonical deduplication key for this check/resource pair.
	// Required and non-empty.
	DedupKey string `json:"dedup_key"`

	// Status is the closed resource evaluation status: "ERROR", "WARNING", or
	// "OK". Required.
	Status string `json:"status" jsonschema:"enum=ERROR,enum=WARNING,enum=OK"`

	// CollectorInstanceID is the collector runtime instance that observed this
	// resource evaluation. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// Region identifies the cloud region where the resource resides. Optional.
	Region *string `json:"region,omitempty"`

	// RecommendationARN is the parent Trusted Advisor recommendation ARN when
	// available. Optional.
	RecommendationARN *string `json:"recommendation_arn,omitempty"`

	// Source is the optional closed upstream recommendation source matching
	// CloudTrustedAdvisorCheck.Source. Optional.
	Source *string `json:"source,omitempty" jsonschema:"enum=ta_check,enum=security_hub,enum=rds,enum=well_architected,enum=compute_optimizer,enum=cost_optimization_hub,enum=other"`

	// AWSService identifies the primary AWS service of the evaluated resource.
	// Optional.
	AWSService *string `json:"aws_service,omitempty"`

	// ResourceType is the normalized or provider resource type token. Optional.
	ResourceType *string `json:"resource_type,omitempty"`

	// ResourceARN is the provider resource ARN when available. Optional.
	ResourceARN *string `json:"resource_arn,omitempty"`

	// TargetResourceID is the underlying cloud resource ID when distinct from
	// the Trusted Advisor resource record ID. Optional.
	TargetResourceID *string `json:"target_resource_id,omitempty"`

	// ExclusionStatus records the provider exclusion state token when known.
	// Optional.
	ExclusionStatus *string `json:"exclusion_status,omitempty"`

	// IsExcluded reports whether the resource is excluded/suppressed from the
	// check when known. Optional.
	IsExcluded *bool `json:"is_excluded,omitempty"`

	// CorrelationAnchors lists durable non-empty identity anchors for graph
	// correlation. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`

	// Metadata carries sanitized flat string key-value attributes emitted by
	// the check for this resource (never secrets or credentials). Optional.
	Metadata map[string]string `json:"metadata,omitempty"`

	// LastUpdatedAt is the RFC3339 timestamp when this resource evaluation was
	// last updated. Optional.
	LastUpdatedAt *string `json:"last_updated_at,omitempty" jsonschema:"format=date-time"`
}
