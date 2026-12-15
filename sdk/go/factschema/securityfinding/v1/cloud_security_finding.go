// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed SeverityLabel members for CloudSecurityFinding.SeverityLabel.
const (
	SeverityLabelCritical      = "CRITICAL"
	SeverityLabelHigh          = "HIGH"
	SeverityLabelMedium        = "MEDIUM"
	SeverityLabelLow           = "LOW"
	SeverityLabelInformational = "INFORMATIONAL"
)

// Closed RecordState members for CloudSecurityFinding.RecordState.
const (
	RecordStateActive   = "ACTIVE"
	RecordStateArchived = "ARCHIVED"
)

// Closed Category members for CloudSecurityFinding.Category when present.
const (
	CategoryThreat        = "threat"
	CategoryPosture       = "posture"
	CategoryVulnerability = "vulnerability"
	CategoryHealth        = "health"
)

// Closed WorkflowStatus members for CloudSecurityFinding.WorkflowStatus when present.
const (
	WorkflowStatusNew        = "NEW"
	WorkflowStatusNotified   = "NOTIFIED"
	WorkflowStatusSuppressed = "SUPPRESSED"
	WorkflowStatusResolved   = "RESOLVED"
)

// CloudSecurityFinding is the schema-version-1 typed payload for the
// provider-neutral "cloud_security_finding" fact kind (Contract System v1
// §3.1).
type CloudSecurityFinding struct {
	// Provider identifies the cloud provider (for example "aws", "gcp", "azure").
	// Required and non-empty.
	Provider string `json:"provider"`

	// SourceService identifies the upstream finding service (for example
	// "guardduty", "securityhub", "inspector2"). Required and non-empty.
	SourceService string `json:"source_service"`

	// AccountID identifies the cloud account or subscription where the finding
	// was observed. Required and non-empty.
	AccountID string `json:"account_id"`

	// Region identifies the cloud region where the finding was observed.
	// Required and non-empty.
	Region string `json:"region"`

	// FindingID is the source-service finding identifier. Required and
	// non-empty.
	FindingID string `json:"finding_id"`

	// DedupKey is the canonical cross-service deduplication key (for example a
	// GuardDuty finding ARN so GuardDuty direct and Security Hub ASFF merge
	// cleanly). Required and non-empty.
	DedupKey string `json:"dedup_key"`

	// FindingType is the provider finding classification string (for example
	// "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS").
	// Required and non-empty.
	FindingType string `json:"finding_type"`

	// SeverityLabel is the normalized severity classification: "CRITICAL",
	// "HIGH", "MEDIUM", "LOW", or "INFORMATIONAL". Required.
	SeverityLabel string `json:"severity_label" jsonschema:"enum=CRITICAL,enum=HIGH,enum=MEDIUM,enum=LOW,enum=INFORMATIONAL"`

	// RecordState is the finding lifecycle state: "ACTIVE" or "ARCHIVED".
	// Required.
	RecordState string `json:"record_state" jsonschema:"enum=ACTIVE,enum=ARCHIVED"`

	// CollectorInstanceID is the collector runtime instance that observed this
	// finding. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`

	// ProductName is the source product display name (for example "GuardDuty",
	// "Security Hub", "Inspector", "Config", "Health"). Optional.
	ProductName *string `json:"product_name,omitempty"`

	// FindingARN is the provider resource ARN of the finding, when applicable.
	// Optional.
	FindingARN *string `json:"finding_arn,omitempty"`

	// DetectorID is the provider detector or analyzer identifier, when
	// applicable. Optional.
	DetectorID *string `json:"detector_id,omitempty"`

	// Category is the normalized finding category when present: "threat",
	// "posture", "vulnerability", or "health". Optional.
	Category *string `json:"category,omitempty" jsonschema:"enum=threat,enum=posture,enum=vulnerability,enum=health"`

	// Title is the short sanitized finding title. Optional.
	Title *string `json:"title,omitempty"`

	// SeverityScore is the normalized numeric severity score in [0, 100] when
	// present. Optional.
	SeverityScore *float64 `json:"severity_score,omitempty"`

	// WorkflowStatus is the triage workflow status when present: "NEW",
	// "NOTIFIED", "SUPPRESSED", or "RESOLVED". Optional.
	WorkflowStatus *string `json:"workflow_status,omitempty" jsonschema:"enum=NEW,enum=NOTIFIED,enum=SUPPRESSED,enum=RESOLVED"`

	// FirstSeenAt is the RFC3339 timestamp when the finding was first
	// observed. Optional.
	FirstSeenAt *string `json:"first_seen_at,omitempty" jsonschema:"format=date-time"`

	// LastSeenAt is the RFC3339 timestamp when the finding was most recently
	// observed. Optional.
	LastSeenAt *string `json:"last_seen_at,omitempty" jsonschema:"format=date-time"`

	// EventCount is the observed non-negative occurrence count when present.
	// Optional.
	EventCount *int64 `json:"event_count,omitempty"`

	// ActionType identifies the summarized triggering action (for example
	// "AWS_API_CALL", "NETWORK_CONNECTION", "DNS_REQUEST",
	// "KUBERNETES_API_CALL"). Optional.
	ActionType *string `json:"action_type,omitempty"`

	// ActionSummary holds sanitized operation or network attributes of the
	// triggering action. Optional.
	ActionSummary *ActionSummary `json:"action_summary,omitempty"`

	// ActorSummary holds sanitized identity and network attributes of the
	// triggering actor (never secret keys or raw request payloads). Optional.
	ActorSummary *ActorSummary `json:"actor_summary,omitempty"`

	// AffectedResources lists the cloud resources impacted by this finding.
	// Optional.
	AffectedResources []AffectedResource `json:"affected_resources,omitempty"`

	// ConsoleURL is the deep link to the finding in the cloud console, when
	// available. Optional.
	ConsoleURL *string `json:"console_url,omitempty"`

	// FixAvailable reports whether a remediation fix is available for the
	// underlying vulnerability or finding when known. Optional.
	FixAvailable *bool `json:"fix_available,omitempty"`

	// ExploitAvailable reports whether a known exploit is available for the
	// underlying vulnerability when known. Optional.
	ExploitAvailable *bool `json:"exploit_available,omitempty"`

	// EPSSScore is the Exploit Prediction Scoring System probability in [0, 1]
	// when present. Optional.
	EPSSScore *float64 `json:"epss_score,omitempty"`

	// CVEID is the associated CVE identifier (for example "CVE-2026-12345")
	// when the finding tracks a vulnerability. Optional.
	CVEID *string `json:"cve_id,omitempty"`

	// PackageName is the affected software package name when the finding tracks
	// a package vulnerability. Optional.
	PackageName *string `json:"package_name,omitempty"`

	// InstalledVersion is the observed vulnerable package version when known.
	// Optional.
	InstalledVersion *string `json:"installed_version,omitempty"`

	// FixedVersion is the version that remediates the vulnerability when known.
	// Optional.
	FixedVersion *string `json:"fixed_version,omitempty"`

	// RemediationAction is the concise recommended remediation step when
	// supplied by the source service. Optional.
	RemediationAction *string `json:"remediation_action,omitempty"`

	// ArchivedCount is the observed non-negative archived occurrence count when
	// present (for example GuardDuty archived counts). Optional.
	ArchivedCount *int64 `json:"archived_count,omitempty"`

	// IsSample reports whether the provider generated this finding as a
	// synthetic sample (for example GuardDuty CreateSampleFindings) rather than
	// from real activity. Nil means the source did not report it; false means
	// it explicitly reported a non-sample finding. Optional.
	IsSample *bool `json:"is_sample,omitempty"`
}

// ActionSummary carries sanitized action metadata associated with a cloud
// security finding. Every field is optional so partial provider observations
// keep absent distinct from observed zero or false.
type ActionSummary struct {
	// ServiceName is the invoked cloud service name (for example "sts", "s3").
	ServiceName *string `json:"service_name,omitempty"`
	// Operation is the API operation or action name (for example "AssumeRole").
	Operation *string `json:"operation,omitempty"`
	// Direction is the network flow direction (for example "INBOUND",
	// "OUTBOUND").
	Direction *string `json:"direction,omitempty"`
	// Protocol is the network protocol name (for example "TCP", "UDP").
	Protocol *string `json:"protocol,omitempty"`
	// RemotePort is the remote TCP/UDP port number when observed.
	RemotePort *int64 `json:"remote_port,omitempty"`
	// Domain is the queried DNS domain name when observed.
	Domain *string `json:"domain,omitempty"`
	// Blocked reports whether the action was blocked by a control when known.
	Blocked *bool `json:"blocked,omitempty"`
}

// ActorSummary carries sanitized actor metadata associated with a cloud
// security finding. It must never include secret keys, session tokens, or raw
// request payloads. Every field is optional.
type ActorSummary struct {
	// PrincipalARN is the ARN of the acting IAM or cloud principal.
	PrincipalARN *string `json:"principal_arn,omitempty"`
	// PrincipalType is the principal category (for example "AssumedRole",
	// "IAMUser", "Root").
	PrincipalType *string `json:"principal_type,omitempty"`
	// PrincipalID is the raw provider principal identifier (for example
	// "AROAEXAMPLE:alice@example.com" for an assumed-role session or
	// "AIDAEXAMPLE" for an IAM user).
	PrincipalID *string `json:"principal_id,omitempty"`
	// RoleSessionName is the session name parsed from AssumedRole, SSO, or
	// federated sessions (for example "alice@example.com").
	RoleSessionName *string `json:"role_session_name,omitempty"`
	// UserName is the provider user or role display name (for example the
	// GuardDuty AccessKeyDetails.UserName value).
	UserName *string `json:"user_name,omitempty"`
	// AccessKeyID is the public access key identifier (never the secret key).
	AccessKeyID *string `json:"access_key_id,omitempty"`
	// RemoteIP is the remote client IP address observed for the actor.
	RemoteIP *string `json:"remote_ip,omitempty"`
	// RemoteASN is the autonomous system number observed for RemoteIP.
	RemoteASN *string `json:"remote_asn,omitempty"`
	// RemoteCountry is the country name or code observed for RemoteIP.
	RemoteCountry *string `json:"remote_country,omitempty"`
	// UserAgent is the sanitized HTTP user-agent string when observed.
	UserAgent *string `json:"user_agent,omitempty"`
}

// AffectedResource identifies one cloud resource impacted by a
// CloudSecurityFinding. Every field is optional because different finding
// sources supply different combinations of type, ID, ARN, and correlation
// anchors.
type AffectedResource struct {
	// ResourceType is the normalized or provider resource type token.
	ResourceType *string `json:"resource_type,omitempty"`
	// ResourceID is the provider resource identifier.
	ResourceID *string `json:"resource_id,omitempty"`
	// ResourceARN is the provider ARN when the resource has one.
	ResourceARN *string `json:"resource_arn,omitempty"`
	// CorrelationAnchors lists durable non-empty identity anchors for graph
	// correlation.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
	// Platform identifies the runtime OS or architecture platform when known
	// (for example "LINUX_AMD64"). Optional.
	Platform *string `json:"platform,omitempty"`
	// ImageDigest is the OCI container image digest (for example "sha256:...")
	// when the affected resource is a container image. Optional.
	ImageDigest *string `json:"image_digest,omitempty"`
	// ImageTags lists container image tags associated with the resource when
	// known. Optional.
	ImageTags []string `json:"image_tags,omitempty"`
	// RepositoryName is the container or package repository name when the
	// affected resource belongs to one. Optional.
	RepositoryName *string `json:"repository_name,omitempty"`
}
