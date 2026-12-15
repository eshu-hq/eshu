// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsruntime

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/checkpoint"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	// CredentialModeCentralAssumeRole acquires target-account credentials with
	// STS AssumeRole from a central collector deployment.
	CredentialModeCentralAssumeRole CredentialMode = "central_assume_role"
	// CredentialModeLocalWorkloadIdentity uses the collector pod or process
	// identity in the same account boundary as the claimed target.
	CredentialModeLocalWorkloadIdentity CredentialMode = "local_workload_identity"

	// WarningAssumeRoleFailed is emitted when claim-scoped credential
	// acquisition fails before a service scan can start.
	WarningAssumeRoleFailed = awscloud.WarningAssumeRoleFailed
	// WarningBudgetExhausted is emitted when a service scan yields after
	// exhausting its configured API budget.
	WarningBudgetExhausted = awscloud.WarningBudgetExhausted
	// WarningThrottleSustained is emitted when a service scan omits optional
	// metadata after an AWS API stays throttled past the SDK retry budget.
	WarningThrottleSustained = awscloud.WarningThrottleSustained
	// WarningNetworkTimeout is emitted when a service scan omits inventory
	// after a control-plane call times out past the SDK retry budget.
	WarningNetworkTimeout = awscloud.WarningNetworkTimeout
	// WarningOrganizationsOrgAccessSkipped is emitted when Organizations
	// credentials are not management or delegated-admin credentials.
	WarningOrganizationsOrgAccessSkipped = awscloud.WarningOrganizationsOrgAccessSkipped
)

// CredentialMode identifies how the runtime obtains AWS credentials for one
// claimed target.
type CredentialMode string

// Config carries the AWS runtime claim and target authorization contract.
type Config struct {
	CollectorInstanceID string
	Targets             []TargetScope
	// AllowEmptySuccessor is the explicit operator attestation that an
	// empty or sharply shrunken successor generation is legitimate for
	// every target of this collector instance (for example an emptied
	// estate). The source stamps it onto the generation as
	// TrustedDeletion, which bypasses the ingestion store's
	// successor-emptiness backstop. It defaults to false: without it the
	// store refuses to replace a content-bearing active generation with
	// an empty or sharply shrunken one. Prefer the per-scope key when
	// only some scopes may legitimately empty.
	AllowEmptySuccessor bool
	// CloudTrailLookupEnabled mirrors ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED
	// (default false). Both this global gate and per-target
	// TargetScope.CloudTrailLookup.Enabled must be true before bounded
	// finding-anchored CloudTrail LookupEvents enrichment runs (#12858).
	CloudTrailLookupEnabled bool
}

// CloudTrailLookupConfig holds the per-target opt-in setting for bounded
// finding-anchored CloudTrail LookupEvents enrichment (Arbiter Ruling 4,
// eshu-hq/eshu#12858). Defaults to false.
type CloudTrailLookupConfig struct {
	Enabled bool `json:"enabled"`
}

// TargetScope defines which AWS claims this collector instance may process.
type TargetScope struct {
	AccountID       string
	AllowedRegions  []string
	AllowedServices []string
	// AllowEmptySuccessor is the explicit operator attestation that an
	// empty or sharply shrunken successor generation is legitimate for
	// this scope (for example emptied accounts or regions). The source
	// stamps it onto the generation as TrustedDeletion, which bypasses
	// the ingestion store's successor-emptiness backstop. It defaults to
	// false: without it the store refuses to replace a content-bearing
	// active generation with an empty or sharply shrunken one.
	AllowEmptySuccessor bool
	CloudTrailLookup    CloudTrailLookupConfig
	MaxConcurrentClaims int
	Credentials         CredentialConfig
}

// CredentialConfig carries non-secret credential routing data for one target
// scope. RoleARN and ExternalID are configuration, not credential material.
type CredentialConfig struct {
	Mode       CredentialMode
	RoleARN    string
	ExternalID string
}

// Target is one authorized `(account, region, service_kind)` claim.
type Target struct {
	AccountID   string
	Region      string
	ServiceKind string
	Credentials CredentialConfig
	// AllowEmptySuccessor carries the matched scope's operator
	// attestation through to the generation stamp. It defaults to false.
	AllowEmptySuccessor bool
	// CloudTrailLookup carries the matched scope's opt-in configuration for
	// bounded finding-anchored CloudTrail LookupEvents enrichment. Defaults
	// to false.
	CloudTrailLookup CloudTrailLookupConfig
}

// CredentialProvider acquires claim-scoped credentials for an authorized AWS
// target. Implementations must avoid static credentials and release temporary
// material when the returned lease is released.
type CredentialProvider interface {
	Acquire(context.Context, Target, time.Time) (CredentialLease, error)
}

// CredentialLease releases claim-scoped credential state after a scan.
type CredentialLease interface {
	Release() error
}

// AWSConfigLease exposes the AWS SDK configuration that backs a credential
// lease. Scanner factories use it to build service-specific AWS SDK clients.
type AWSConfigLease interface {
	CredentialLease
	AWSConfig() aws.Config
}

// ScannerFactory builds a service scanner for one authorized target and
// credential lease.
type ScannerFactory interface {
	Scanner(context.Context, Target, awscloud.Boundary, CredentialLease) (ServiceScanner, error)
}

// ServiceScanner scans one AWS service claim into durable fact envelopes.
type ServiceScanner interface {
	Scan(context.Context, awscloud.Boundary) ([]facts.Envelope, error)
}

// CloudTrailActivityEnricher runs optional, dual-opt-in bounded
// finding-anchored CloudTrail LookupEvents enrichment against GuardDuty
// findings emitted during the same claim's scan (#12858).
type CloudTrailActivityEnricher interface {
	EnrichClaim(
		ctx context.Context,
		target Target,
		boundary awscloud.Boundary,
		lease CredentialLease,
		scanEnvelopes []facts.Envelope,
	) ([]facts.Envelope, error)
}

// CheckpointStore persists AWS pagination progress for long service scans.
type CheckpointStore = checkpoint.Store

// ScanStatusStore persists per-claim AWS scan status for admin reports.
type ScanStatusStore interface {
	StartAWSScan(context.Context, awscloud.ScanStatusStart) error
	ObserveAWSScan(context.Context, awscloud.ScanStatusObservation) error
}
