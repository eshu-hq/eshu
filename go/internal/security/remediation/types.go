// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"context"
	"errors"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	// DefaultScanFreshnessWindow is the maximum age of a resource's last scan
	// before missing findings are treated as scan-lapsed rather than patched.
	DefaultScanFreshnessWindow = 48 * time.Hour

	// DefaultStallThreshold is the default inactivity window after which an
	// assigned open Jira ticket with remaining findings is classified
	// STALLED_IN_PROGRESS.
	DefaultStallThreshold = 14 * 24 * time.Hour

	// DefaultMaxDeltas caps returned finding delta entries when unset.
	DefaultMaxDeltas = 200

	// DefaultMaxTickets caps returned ticket verification entries when unset.
	DefaultMaxTickets = 200

	// DefaultMaxScanLapseWarnings caps returned scan-lapse warnings when unset.
	DefaultMaxScanLapseWarnings = 200

	// DefaultMaxAccounts caps returned per-account diff rollups when unset.
	DefaultMaxAccounts = 200

	// MaxResultLimit is the hard upper bound on bounded result slices.
	MaxResultLimit = 1000

	// DefaultMaxFetchPages bounds paginated store reads per table per request.
	DefaultMaxFetchPages = 10
)

var (
	// ErrInvalidConfig reports missing or invalid ProgressService dependencies.
	ErrInvalidConfig = errors.New("remediation: invalid service configuration")

	// ErrInvalidRequest reports invalid ProgressRequest parameters.
	ErrInvalidRequest = errors.New("remediation: invalid progress request")

	// ErrStoreRead reports a read failure from an injected read-model store.
	ErrStoreRead = errors.New("remediation: read store failure")
)

// DeltaClassification is the mutually exclusive longitudinal diff bucket for a
// vulnerability finding delta.
type DeltaClassification string

const (
	// DeltaPatchedOnActive marks a baseline finding absent in current state on
	// an actively observed resource with fresh, non-truncated ACTIVE coverage.
	DeltaPatchedOnActive DeltaClassification = "patched_on_active_resource"

	// DeltaClosedReplacedOrRetired marks a baseline finding absent in current
	// state because the resource left active inventory while sibling resources
	// in the same account, region, and resource type remain actively scanned.
	DeltaClosedReplacedOrRetired DeltaClassification = "closed_resource_replaced_or_retired"

	// DeltaClosedScanStopped marks a baseline finding absent in current state
	// when scan coverage is inactive, unsupported, suspended, truncated, stale,
	// or absent. Never counted as remediated.
	DeltaClosedScanStopped DeltaClassification = "closed_scan_stopped_unverified"

	// DeltaNewlyIntroduced marks a finding absent from baseline and active now.
	DeltaNewlyIntroduced DeltaClassification = "newly_introduced"
)

// MatchStatus describes the deterministic outcome of correlating a Jira
// WorkItem to cloud targets.
type MatchStatus string

const (
	// MatchMatched means the ticket resolved deterministically to one or more
	// unambiguous cloud target anchors.
	MatchMatched MatchStatus = "matched"

	// MatchAmbiguous means a label, alias, repository, or fleet matched
	// multiple distinct cloud accounts or resources without a disambiguating ID.
	MatchAmbiguous MatchStatus = "ambiguous"

	// MatchUnlinked means the ticket contained no recognized cloud target anchor.
	MatchUnlinked MatchStatus = "unlinked"
)

// TicketVerdict is the automated verification verdict for a correlated Jira
// work item or an unticketed high/critical exposure.
type TicketVerdict string

const (
	// VerdictVerifiedDone means the ticket is Done/Closed/Resolved, 0 open
	// findings remain in scope, and scan coverage is active and non-lapsed.
	VerdictVerifiedDone TicketVerdict = "VERIFIED_DONE"

	// VerdictScanLapsedUnverified means the ticket is Done/Closed/Resolved with
	// 0 observed open findings, but scan coverage in target scope lapsed.
	VerdictScanLapsedUnverified TicketVerdict = "SCAN_LAPSED_UNVERIFIED"

	// VerdictDoneWithRemainingCriticals means the ticket is Done/Closed/Resolved
	// while live verified findings still show open CRITICAL or targeted CVE /
	// Trusted Advisor findings on the matched target.
	VerdictDoneWithRemainingCriticals TicketVerdict = "DONE_WITH_REMAINING_CRITICALS"

	// VerdictDoneWithRemainingFindings means the ticket is Done/Closed/Resolved
	// with zero criticals but non-critical open findings still active in scope.
	VerdictDoneWithRemainingFindings TicketVerdict = "DONE_WITH_REMAINING_FINDINGS"

	// VerdictRegressedByIaC means an active IaC Launch Template AMI patch
	// regression reverted the matched fleet/account onto an older/more-vulnerable AMI.
	VerdictRegressedByIaC TicketVerdict = "REGRESSED_BY_IAC"

	// VerdictStalledInProgress means the ticket is open with an assignee,
	// unchanged beyond the stall threshold, and open findings remain.
	VerdictStalledInProgress TicketVerdict = "STALLED_IN_PROGRESS"

	// VerdictUnassigned means the ticket is open with no assignee while open
	// findings remain (or a high/critical cloud target has no assigned ticket).
	VerdictUnassigned TicketVerdict = "UNASSIGNED"

	// VerdictInProgressActive means the ticket is open and within the stall
	// window (or awaiting closure after findings cleared).
	VerdictInProgressActive TicketVerdict = "IN_PROGRESS_ACTIVE"

	// VerdictAmbiguousTarget means correlation was ambiguous and cannot be
	// verified against a single cloud target.
	VerdictAmbiguousTarget TicketVerdict = "AMBIGUOUS_TARGET"
)

// SnapshotReader reads immutable daily vulnerability snapshots.
// *cloudposture.SnapshotStore satisfies this interface directly.
type SnapshotReader interface {
	ListByDate(ctx context.Context, filter cloudposture.SnapshotFilter) ([]cloudposture.SnapshotRow, error)
	ListDates(ctx context.Context, scopeIDs []string, accountID string, limit int) ([]time.Time, error)
}

// PostureReader reads current per-resource vulnerability posture and scan coverage.
// *cloudposture.PostureStore satisfies this interface directly.
type PostureReader interface {
	List(ctx context.Context, filter cloudposture.PostureFilter) ([]cloudposture.PostureRow, error)
}

// FindingReader reads current detailed vulnerability findings.
// *cloudposture.FindingStore satisfies this interface directly.
type FindingReader interface {
	List(ctx context.Context, filter cloudposture.FindingFilter) ([]cloudposture.FindingRow, error)
}

// AccountMetadataReader reads indexed cloud account metadata (IDs, aliases, tags).
// *cloudposture.AccountMetadataStore satisfies this interface directly.
type AccountMetadataReader interface {
	List(ctx context.Context, filter cloudposture.AccountMetadataFilter) ([]cloudposture.AccountMetadataRow, error)
}

// TrustedAdvisorReader reads current Trusted Advisor check rows.
// *cloudposture.TrustedAdvisorStore satisfies this interface directly.
type TrustedAdvisorReader interface {
	ListChecks(ctx context.Context, filter cloudposture.TrustedAdvisorCheckFilter) ([]cloudposture.TrustedAdvisorCheckRow, error)
}

// WorkItemFilter bounds reads of ingested Jira work items.
type WorkItemFilter struct {
	ScopeIDs   []string
	ProjectKey string
	Limit      int
	Offset     int
}

// WorkItemReader reads ingested Jira work items for correlation and verification.
type WorkItemReader interface {
	ListWorkItems(ctx context.Context, filter WorkItemFilter) ([]WorkItem, error)
}

// RegressionFilter bounds reads of active IaC Launch Template AMI regressions.
type RegressionFilter struct {
	ScopeIDs  []string
	AccountID string
	Region    string
	Limit     int
}

// RegressionReader reads active IaC Launch Template AMI patch regression signals.
type RegressionReader interface {
	ListAMIRegressions(ctx context.Context, filter RegressionFilter) ([]AMIRegressionSignal, error)
}

var (
	_ SnapshotReader        = (*cloudposture.SnapshotStore)(nil)
	_ PostureReader         = (*cloudposture.PostureStore)(nil)
	_ FindingReader         = (*cloudposture.FindingStore)(nil)
	_ AccountMetadataReader = (*cloudposture.AccountMetadataStore)(nil)
	_ TrustedAdvisorReader  = (*cloudposture.TrustedAdvisorStore)(nil)
)

// FindingIdentity is the deterministic 9-tuple key used to compare baseline
// and current vulnerability findings.
type FindingIdentity struct {
	Provider      string `json:"provider"`
	SourceService string `json:"source_service"`
	AccountID     string `json:"account_id"`
	Region        string `json:"region"`
	ResourceType  string `json:"resource_type"`
	ResourceID    string `json:"resource_id"`
	CVEID         string `json:"cve_id"`
	PackageName   string `json:"package_name"`
	FindingKey    string `json:"finding_key"`
}

// FindingDelta describes one classified baseline-vs-current finding change.
type FindingDelta struct {
	Identity       FindingIdentity     `json:"identity"`
	Classification DeltaClassification `json:"classification"`
	Severity       string              `json:"severity"`
	ScanStatus     string              `json:"scan_status,omitempty"`
	Reason         string              `json:"reason,omitempty"`
	LastScannedAt  *time.Time          `json:"last_scanned_at,omitempty"`
}

// DiffCounts summarizes mutually exclusive longitudinal diff outcomes and the
// scan-lapse-safe verified remediation rate (percentage 0..100).
type DiffCounts struct {
	BaselineCount                    int     `json:"baseline_count"`
	CurrentCount                     int     `json:"current_count"`
	RemediatedCount                  int     `json:"remediated_count"`
	PatchedOnActiveCount             int     `json:"patched_on_active_count"`
	ClosedReplacedOrRetiredCount     int     `json:"closed_replaced_or_retired_count"`
	ClosedScanStoppedUnverifiedCount int     `json:"closed_scan_stopped_unverified_count"`
	NewlyIntroducedCount             int     `json:"newly_introduced_count"`
	UnchangedCount                   int     `json:"unchanged_count"`
	VerifiedRemediationRate          float64 `json:"verified_remediation_rate"`
}

// AccountRollup aggregates diff counts for one cloud account.
type AccountRollup struct {
	AccountID    string     `json:"account_id"`
	AccountAlias string     `json:"account_alias,omitempty"`
	Environment  string     `json:"environment,omitempty"`
	ScanLapsed   bool       `json:"scan_lapsed"`
	Counts       DiffCounts `json:"counts"`
}

// ResourceTypeRollup aggregates diff counts for one cloud resource type.
type ResourceTypeRollup struct {
	ResourceType string     `json:"resource_type"`
	Counts       DiffCounts `json:"counts"`
}

// SeverityRollup aggregates diff counts for one normalized severity level.
type SeverityRollup struct {
	Severity string     `json:"severity"`
	Counts   DiffCounts `json:"counts"`
}

// ScanLapseWarning surfaces an unverified scan gap on an account or resource.
type ScanLapseWarning struct {
	AccountID             string     `json:"account_id"`
	Region                string     `json:"region,omitempty"`
	ResourceID            string     `json:"resource_id,omitempty"`
	Scope                 string     `json:"scope"`
	ScanStatus            string     `json:"scan_status,omitempty"`
	Reason                string     `json:"reason"`
	LastScannedAt         *time.Time `json:"last_scanned_at,omitempty"`
	AffectedFindingsCount int        `json:"affected_findings_count"`
}

// WorkItem represents an ingested Jira work item aligned with work_item.record
// plus optional correlation metadata (labels, components, summary, description,
// and external links).
type WorkItem struct {
	Provider            string     `json:"provider,omitempty"`
	ProviderWorkItemID  string     `json:"provider_work_item_id,omitempty"`
	WorkItemKey         string     `json:"work_item_key"`
	ProjectKey          string     `json:"project_key,omitempty"`
	IssueType           string     `json:"issue_type,omitempty"`
	Title               string     `json:"title,omitempty"`
	Summary             string     `json:"summary,omitempty"`
	Status              string     `json:"status,omitempty"`
	StatusCategory      string     `json:"status_category,omitempty"`
	Assignee            string     `json:"assignee,omitempty"`
	AssigneePresent     *bool      `json:"assignee_present,omitempty"`
	Labels              []string   `json:"labels,omitempty"`
	Components          []string   `json:"components,omitempty"`
	Description         string     `json:"description,omitempty"`
	ExternalLinks       []string   `json:"external_links,omitempty"`
	LinkedRepositoryIDs []string   `json:"linked_repository_ids,omitempty"`
	EvidenceState       string     `json:"evidence_state,omitempty"`
	CreatedAt           *time.Time `json:"created_at,omitempty"`
	UpdatedAt           *time.Time `json:"updated_at,omitempty"`
	ResolvedAt          *time.Time `json:"resolved_at,omitempty"`
}

// AMIRegressionSignal describes an active IaC Launch Template AMI regression
// reverting a fleet/account onto an older or more-vulnerable AMI.
type AMIRegressionSignal struct {
	AccountID          string     `json:"account_id"`
	Region             string     `json:"region,omitempty"`
	LaunchTemplateID   string     `json:"launch_template_id,omitempty"`
	LaunchTemplateName string     `json:"launch_template_name,omitempty"`
	AutoScalingGroup   string     `json:"auto_scaling_group,omitempty"`
	ResourceID         string     `json:"resource_id,omitempty"`
	RepositoryID       string     `json:"repository_id,omitempty"`
	PreviousAMIID      string     `json:"previous_ami_id,omitempty"`
	RegressedAMIID     string     `json:"regressed_ami_id,omitempty"`
	RegressedAt        *time.Time `json:"regressed_at,omitempty"`
	ReintroducedCVEs   []string   `json:"reintroduced_cves,omitempty"`
	Reason             string     `json:"reason,omitempty"`
}

// TicketCorrelation records the deterministic cloud-target correlation for one
// Jira work item.
type TicketCorrelation struct {
	WorkItemKey            string      `json:"work_item_key"`
	MatchStatus            MatchStatus `json:"match_status"`
	MatchReasons           []string    `json:"match_reasons,omitempty"`
	AccountIDs             []string    `json:"account_ids,omitempty"`
	InstanceIDs            []string    `json:"instance_ids,omitempty"`
	ECRRepositories        []string    `json:"ecr_repositories,omitempty"`
	Fleets                 []string    `json:"fleets,omitempty"`
	LaunchTemplateIDs      []string    `json:"launch_template_ids,omitempty"`
	CVEIDs                 []string    `json:"cve_ids,omitempty"`
	TrustedAdvisorCheckIDs []string    `json:"trusted_advisor_check_ids,omitempty"`
	CandidateAccountIDs    []string    `json:"candidate_account_ids,omitempty"`
	CandidateResourceIDs   []string    `json:"candidate_resource_ids,omitempty"`
	AmbiguityReasons       []string    `json:"ambiguity_reasons,omitempty"`
}

// TicketVerification pairs one correlated Jira work item with its live
// posture/finding/regression verification verdict.
type TicketVerification struct {
	WorkItemKey          string            `json:"work_item_key"`
	ProjectKey           string            `json:"project_key,omitempty"`
	Title                string            `json:"title,omitempty"`
	Status               string            `json:"status,omitempty"`
	StatusCategory       string            `json:"status_category,omitempty"`
	Assignee             string            `json:"assignee,omitempty"`
	Assigned             bool              `json:"assigned"`
	UpdatedAt            *time.Time        `json:"updated_at,omitempty"`
	ResolvedAt           *time.Time        `json:"resolved_at,omitempty"`
	Correlation          TicketCorrelation `json:"correlation"`
	Verdict              TicketVerdict     `json:"verdict"`
	VerdictReason        string            `json:"verdict_reason"`
	OpenFindingsCount    int               `json:"open_findings_count"`
	OpenCriticalCount    int               `json:"open_critical_count"`
	ScanLapsed           bool              `json:"scan_lapsed"`
	ScanLapseReasons     []string          `json:"scan_lapse_reasons,omitempty"`
	MatchedRegressionIDs []string          `json:"matched_regression_ids,omitempty"`
	StalledDurationDays  int               `json:"stalled_duration_days,omitempty"`
}

// UnticketedExposure reports a cloud resource/account with open HIGH or
// CRITICAL posture that has no assigned Jira work item covering it.
type UnticketedExposure struct {
	AccountID     string        `json:"account_id"`
	AccountAlias  string        `json:"account_alias,omitempty"`
	Region        string        `json:"region"`
	ResourceType  string        `json:"resource_type"`
	ResourceID    string        `json:"resource_id"`
	CriticalCount int64         `json:"critical_count"`
	HighCount     int64         `json:"high_count"`
	Verdict       TicketVerdict `json:"verdict"`
	Reason        string        `json:"reason"`
}

// CorrelationSummary counts Jira correlation outcomes across evaluated tickets.
type CorrelationSummary struct {
	TotalWorkItems     int `json:"total_work_items"`
	MatchedWorkItems   int `json:"matched_work_items"`
	AmbiguousWorkItems int `json:"ambiguous_work_items"`
	UnlinkedWorkItems  int `json:"unlinked_work_items"`
}

// VerdictSummary counts automated ticket verification outcomes.
type VerdictSummary struct {
	VerifiedDone               int `json:"verified_done"`
	ScanLapsedUnverified       int `json:"scan_lapsed_unverified"`
	DoneWithRemainingCriticals int `json:"done_with_remaining_criticals"`
	DoneWithRemainingFindings  int `json:"done_with_remaining_findings"`
	RegressedByIaC             int `json:"regressed_by_iac"`
	StalledInProgress          int `json:"stalled_in_progress"`
	UnassignedTickets          int `json:"unassigned_tickets"`
	UnticketedExposures        int `json:"unticketed_exposures"`
	InProgressActive           int `json:"in_progress_active"`
	AmbiguousTargets           int `json:"ambiguous_targets"`
}

// TruthMetadata describes evidence completeness and source availability for
// Wave 3 HTTP/MCP response envelopes.
type TruthMetadata struct {
	BaselineAvailable       bool      `json:"baseline_available"`
	CurrentMode             string    `json:"current_mode"`
	WorkItemsEvaluated      bool      `json:"work_items_evaluated"`
	RegressionsEvaluated    bool      `json:"regressions_evaluated"`
	TrustedAdvisorEvaluated bool      `json:"trusted_advisor_evaluated"`
	ScanLapseDetected       bool      `json:"scan_lapse_detected"`
	PartialOrTruncated      bool      `json:"partial_or_truncated"`
	TruncationReasons       []string  `json:"truncation_reasons,omitempty"`
	EvaluatedAt             time.Time `json:"evaluated_at"`
}
