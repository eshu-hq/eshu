// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import "time"

// Closed anchor-kind enum members for CloudTrailActivitySummary.AnchorKind.
// The JSON Schema and the decode seam constrain the field to these two values.
const (
	// CloudTrailAnchorKindAccessKeyID anchors the CloudTrail LookupEvents
	// window to an AWS public access key ID from a GuardDuty finding actor.
	CloudTrailAnchorKindAccessKeyID = "access_key_id"
	// CloudTrailAnchorKindPrincipalARN anchors the CloudTrail LookupEvents
	// window to an AWS IAM or STS principal ARN from a GuardDuty finding actor.
	CloudTrailAnchorKindPrincipalARN = "principal_arn"
)

// Hard bounds enforced by DecodeAWSCloudTrailActivitySummary (not via JSON
// Schema maxItems/maxLength keywords, which collector/conformance rejects).
const (
	// CloudTrailActivityMaxEvents caps the redacted event tuples carried per
	// finding-anchored summary.
	CloudTrailActivityMaxEvents = 50
	// CloudTrailActivityMaxUserAgentRunes caps each event's UserAgent string
	// length in Unicode runes.
	CloudTrailActivityMaxUserAgentRunes = 256
	// CloudTrailActivityMaxResourceARNs caps the ResourceARNs slice on each
	// redacted event tuple.
	CloudTrailActivityMaxResourceARNs = 10
	// CloudTrailActivityMaxWindow caps the inclusive lookup window span
	// (WindowEnd - WindowStart) per Arbiter Ruling 4 (#12858).
	CloudTrailActivityMaxWindow = 24 * time.Hour
)

// CloudTrailActivitySummary is the schema-version-1 typed payload for the
// "aws_cloudtrail_activity_summary" fact kind: a bounded, finding-anchored
// summary of redacted AWS CloudTrail LookupEvents tuples collected around a
// GuardDuty finding actor.
//
// Raw CloudTrailEvent JSON and its sensitive sub-objects (requestParameters,
// responseElements, additionalEventData, errorMessage) are excluded by
// construction and have no struct fields or Attributes pass-through here.
//
// Retention: source_ip_address, user_agent, and assumed-role session names in
// principal identity fields are personal data; summaries are generation-scoped
// and retained for the active generation only, with no history.
type CloudTrailActivitySummary struct {
	// AccountID is the AWS account the lookup ran against. Required.
	AccountID string `json:"account_id"`

	// Region is the AWS region the lookup ran against. Required.
	Region string `json:"region"`

	// AnchorFindingUID identifies the GuardDuty finding that anchored this
	// bounded lookup. Required.
	AnchorFindingUID string `json:"anchor_finding_uid"`

	// AnchorFindingUpdatedAt records the anchor finding's updated-at timestamp
	// or version marker so unchanged findings are not re-queried. Required.
	AnchorFindingUpdatedAt string `json:"anchor_finding_updated_at"`

	// AnchorKind identifies which actor attribute anchored the lookup:
	// "access_key_id" or "principal_arn". Required.
	AnchorKind string `json:"anchor_kind" jsonschema:"enum=access_key_id,enum=principal_arn"`

	// AnchorValue is the public access key ID or principal ARN value queried.
	// Required.
	AnchorValue string `json:"anchor_value"`

	// WindowStart is the inclusive RFC3339 start timestamp of the lookup window.
	// Required.
	WindowStart string `json:"window_start" jsonschema:"format=date-time"`

	// WindowEnd is the inclusive RFC3339 end timestamp of the lookup window.
	// Required.
	WindowEnd string `json:"window_end" jsonschema:"format=date-time"`

	// Events holds the bounded list of redacted CloudTrail event tuples
	// (at most CloudTrailActivityMaxEvents). Required; empty results encode as
	// [] rather than null.
	Events []CloudTrailActivityEvent `json:"events"`

	// Truncated is true when LookupEvents hit the CloudTrailActivityMaxEvents
	// cap and additional events exist in the window. Required.
	Truncated bool `json:"truncated"`

	// CollectorInstanceID identifies the collector instance that ran the
	// lookup. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// SourceService identifies the originating finding service (for example
	// "guardduty"). Optional.
	SourceService *string `json:"source_service,omitempty"`
}

// CloudTrailActivityEvent is one strictly redacted CloudTrail LookupEvents
// tuple inside CloudTrailActivitySummary.Events.
//
// It intentionally carries no CloudTrailEvent raw JSON, requestParameters,
// responseElements, additionalEventData, or errorMessage fields.
type CloudTrailActivityEvent struct {
	// EventID is the CloudTrail event identifier. Required.
	EventID string `json:"event_id"`

	// EventTime is the RFC3339 event timestamp reported by CloudTrail. Required.
	EventTime string `json:"event_time" jsonschema:"format=date-time"`

	// EventSource is the AWS service DNS name (for example "s3.amazonaws.com").
	// Required.
	EventSource string `json:"event_source"`

	// EventName is the AWS API operation name (for example "GetObject").
	// Required.
	EventName string `json:"event_name"`

	// AWSRegion is the AWS region reported on the event. Required.
	AWSRegion string `json:"aws_region"`

	// SourceIPAddress is the caller IP address or AWS service hostname reported
	// by CloudTrail. Optional.
	SourceIPAddress *string `json:"source_ip_address,omitempty"`

	// UserAgent is the caller user agent, bounded to
	// CloudTrailActivityMaxUserAgentRunes runes. Optional.
	UserAgent *string `json:"user_agent,omitempty"`

	// ErrorCode is the machine-readable AWS error code when the API call failed
	// (never free-text errorMessage). Optional.
	ErrorCode *string `json:"error_code,omitempty"`

	// ReadOnly reports whether CloudTrail classified the operation as read-only.
	// Optional.
	ReadOnly *bool `json:"read_only,omitempty"`

	// UserIdentityType is the CloudTrail userIdentity.type value (for example
	// "AssumedRole" or "IAMUser"). Optional.
	UserIdentityType *string `json:"user_identity_type,omitempty"`

	// UserIdentityARN is the CloudTrail userIdentity.arn value. Optional.
	UserIdentityARN *string `json:"user_identity_arn,omitempty"`

	// PrincipalID is the CloudTrail userIdentity.principalId value. Optional.
	PrincipalID *string `json:"principal_id,omitempty"`

	// AccessKeyID is the public AWS access key identifier (never the secret
	// access key). Optional.
	AccessKeyID *string `json:"access_key_id,omitempty"`

	// ResourceARNs holds up to CloudTrailActivityMaxResourceARNs ARN-shaped
	// target resource identifiers observed on the event. Optional.
	ResourceARNs []string `json:"resource_arns,omitempty"`
}
