// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import "github.com/eshu-hq/eshu/go/internal/query/pagination"

const (
	// DefaultLimit is the default page size for GET /api/v0/security/toxic-combinations.
	DefaultLimit = 25
	// MaxLimit is the maximum allowed page size for toxic-combinations reads.
	MaxLimit = 100
	// DefaultFindingsLimit is the default page size for GET /api/v0/security/findings.
	DefaultFindingsLimit = 50
	// MaxFindingsLimit is the maximum allowed page size for cloud security findings reads.
	MaxFindingsLimit = 200
	// MinFactorsMin is the inclusive lower bound for min_factors.
	MinFactorsMin = 1
	// MinFactorsMax is the inclusive upper bound for min_factors.
	MinFactorsMax = 20
	// MaxResponseBytes is the strict serialized envelope ceiling (256 KiB).
	MaxResponseBytes = 256 * 1024

	routeToxicCombinations              = "/api/v0/security/toxic-combinations"
	routeSecurityFindings               = "/api/v0/security/findings"
	routeSecurityFindingsSummary        = "/api/v0/security/findings/summary"
	routeSecurityFindingsCoverage       = "/api/v0/security/findings/coverage"
	routeSecurityCVECorrelation         = "/api/v0/security/cve/{cve_id}/correlation"
	routeSecurityRemediationResources   = "/api/v0/security/remediation/resources"
	routeSecurityGroups                 = "/api/v0/security/network/security-groups"
	routeSecurityEdgeCloudflare         = "/api/v0/security/edge/cloudflare"
	suggestedRollupToolSecurityFindings = "count_security_findings"
	maxFilterValueLength                = 128
	maxFindingTypeFilterLength          = 256
	maxResourceFilterLength             = 512
	maxOffset                           = 100000
	maxFactorsPerFinding                = 16
	maxEvidenceIDsShown                 = 24
	maxSummaryBytes                     = 240
)

// Filters holds the validated query filters and pagination bounds.
type Filters struct {
	Account     string `json:"account,omitempty"`
	Environment string `json:"environment,omitempty"`
	MinFactors  *int   `json:"min_factors,omitempty"`
	Severity    string `json:"severity,omitempty"`
	GroupByHost bool   `json:"group_by_host,omitempty"`
}

// HostSummary identifies the EC2 host described by a toxic finding.
type HostSummary struct {
	UID             string `json:"uid"`
	ARN             string `json:"arn,omitempty"`
	ResourceID      string `json:"resource_id,omitempty"`
	Name            string `json:"name,omitempty"`
	AccountID       string `json:"account_id,omitempty"`
	AccountName     string `json:"account_name,omitempty"`
	Region          string `json:"region,omitempty"`
	Environment     string `json:"environment,omitempty"`
	InstanceProfile string `json:"instance_profile,omitempty"`
}

// ToxicFactor represents one active risk factor inside a toxic combination finding.
type ToxicFactor struct {
	FactorID    string   `json:"factor_id"`
	Category    string   `json:"category,omitempty"`
	Weight      int      `json:"weight"`
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidence_ids"`
	Provenance  string   `json:"provenance,omitempty"`
}

// Finding represents one pre-computed :ToxicCombinationFinding graph node (or
// merged host rollup when group_by_host=true).
type Finding struct {
	UID               string        `json:"uid"`
	RuleID            string        `json:"rule_id"`
	RuleIDs           []string      `json:"rule_ids,omitempty"`
	MatchedRuleCount  int           `json:"matched_rule_count,omitempty"`
	Title             string        `json:"title"`
	Severity          string        `json:"severity"`
	RiskScore         int           `json:"risk_score"`
	FactorCount       int           `json:"factor_count"`
	Factors           []ToxicFactor `json:"factors"`
	EvidenceIDs       []string      `json:"evidence_ids"`
	OmittedCollectors []string      `json:"omitted_collectors"`
	Host              HostSummary   `json:"host"`
}

// ListResponse is the response payload returned under data for
// GET /api/v0/security/toxic-combinations.
type ListResponse struct {
	Findings   []Finding           `json:"findings"`
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	Truncated  bool                `json:"truncated"`
	Pagination pagination.Metadata `json:"pagination"`
	Filters    Filters             `json:"filters"`
	Scoped     bool                `json:"scoped,omitempty"`
}

// SecurityFindingsFilters echoes validated query parameters for GET /api/v0/security/findings
// and GET /api/v0/security/findings/summary.
type SecurityFindingsFilters struct {
	AccountID           string `json:"account_id,omitempty"`
	Region              string `json:"region,omitempty"`
	SourceService       string `json:"source_service,omitempty"`
	Category            string `json:"category,omitempty"`
	FindingType         string `json:"finding_type,omitempty"`
	Severity            string `json:"severity,omitempty"`
	Status              string `json:"status,omitempty"`
	Since               string `json:"since,omitempty"`
	Until               string `json:"until,omitempty"`
	FirstSeenSince      string `json:"first_seen_since,omitempty"`
	FirstSeenUntil      string `json:"first_seen_until,omitempty"`
	RemoteIP            string `json:"remote_ip,omitempty"`
	PrincipalARN        string `json:"principal_arn,omitempty"`
	AccessKeyID         string `json:"access_key_id,omitempty"`
	RoleSessionName     string `json:"role_session_name,omitempty"`
	Query               string `json:"q,omitempty"`
	Sort                string `json:"sort,omitempty"`
	View                string `json:"view,omitempty"`
	Resource            string `json:"resource,omitempty"`
	ExploitAvailable    *bool  `json:"exploit_available,omitempty"`
	FixAvailable        *bool  `json:"fix_available,omitempty"`
	DedupedOnly         *bool  `json:"deduped_only,omitempty"`
	DedupDelegatedAdmin *bool  `json:"dedup_delegated_admin,omitempty"`
	IncludeSamples      *bool  `json:"include_samples,omitempty"`
	// Paged, when set, keeps only findings an incident was triggered by
	// (true) or never paged (false), through TRIGGERED_BY_FINDING (#12857).
	// Sample exclusion still applies, so paged samples need
	// include_samples=true.
	Paged *bool `json:"paged,omitempty"`
}

// AffectedResourceRef describes one cloud resource linked to a :CloudSecurityFinding.
type AffectedResourceRef struct {
	ResourceUID  string `json:"resource_uid,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceARN  string `json:"resource_arn,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
}

// ActionSummary mirrors the sanitized action context on a cloud security finding.
type ActionSummary struct {
	ServiceName string `json:"service_name,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Direction   string `json:"direction,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	RemotePort  *int64 `json:"remote_port,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Blocked     *bool  `json:"blocked,omitempty"`
}

// ActorSummary mirrors the sanitized actor context on a cloud security finding.
type ActorSummary struct {
	PrincipalARN    string `json:"principal_arn,omitempty"`
	PrincipalType   string `json:"principal_type,omitempty"`
	PrincipalID     string `json:"principal_id,omitempty"`
	RoleSessionName string `json:"role_session_name,omitempty"`
	UserName        string `json:"user_name,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	RemoteIP        string `json:"remote_ip,omitempty"`
	RemoteASN       string `json:"remote_asn,omitempty"`
	RemoteCountry   string `json:"remote_country,omitempty"`
	UserAgent       string `json:"user_agent,omitempty"`
}

// CloudSecurityFindingItem represents one materialized :CloudSecurityFinding graph node.
type CloudSecurityFindingItem struct {
	UID               string                `json:"uid"`
	Provider          string                `json:"provider"`
	SourceService     string                `json:"source_service"`
	SourceServices    []string              `json:"source_services,omitempty"`
	AccountID         string                `json:"account_id"`
	AccountName       string                `json:"account_name,omitempty"`
	Region            string                `json:"region"`
	FindingID         string                `json:"finding_id"`
	DedupKey          string                `json:"dedup_key"`
	FindingType       string                `json:"finding_type"`
	SeverityLabel     string                `json:"severity_label"`
	SeverityRank      int                   `json:"severity_rank"`
	RecordState       string                `json:"record_state"`
	ProductName       string                `json:"product_name,omitempty"`
	FindingARN        string                `json:"finding_arn,omitempty"`
	DetectorID        string                `json:"detector_id,omitempty"`
	Category          string                `json:"category,omitempty"`
	Title             string                `json:"title,omitempty"`
	SeverityScore     *float64              `json:"severity_score,omitempty"`
	WorkflowStatus    string                `json:"workflow_status,omitempty"`
	FirstSeenAt       string                `json:"first_seen_at,omitempty"`
	LastSeenAt        string                `json:"last_seen_at,omitempty"`
	EventCount        *int64                `json:"event_count,omitempty"`
	ActionType        string                `json:"action_type,omitempty"`
	ActionSummary     *ActionSummary        `json:"action_summary,omitempty"`
	ActorSummary      *ActorSummary         `json:"actor_summary,omitempty"`
	AffectedResources []AffectedResourceRef `json:"affected_resources"`
	ConsoleURL        string                `json:"console_url,omitempty"`
	CVEID             string                `json:"cve_id,omitempty"`
	ExploitAvailable  *bool                 `json:"exploit_available,omitempty"`
	FixAvailable      *bool                 `json:"fix_available,omitempty"`
	// IsSample marks a provider-generated synthetic sample finding when
	// the source reported it; nil means the source did not say. Samples
	// stay excluded unless include_samples=true (#12855).
	IsSample *bool `json:"is_sample,omitempty"`
	// Paged reports whether any PagerDuty incident was triggered by this
	// finding; IncidentCount is the full linked count and LinkedIncidents
	// carries at most five compact refs (#12857).
	Paged           bool                `json:"paged"`
	IncidentCount   int                 `json:"incident_count"`
	LinkedIncidents []LinkedIncidentRef `json:"linked_incidents,omitempty"`
}

// SecurityFindingsResponse is the response payload returned under data for
// GET /api/v0/security/findings.
type SecurityFindingsResponse struct {
	Findings   []CloudSecurityFindingItem `json:"findings"`
	Count      int                        `json:"count"`
	Limit      int                        `json:"limit"`
	Offset     int                        `json:"offset"`
	Truncated  bool                       `json:"truncated"`
	Pagination pagination.Metadata        `json:"pagination"`
	Filters    SecurityFindingsFilters    `json:"filters"`
	Scoped     bool                       `json:"scoped,omitempty"`
}

// SecurityFindingsSummaryGroup is one grouped count row returned by
// GET /api/v0/security/findings/summary.
type SecurityFindingsSummaryGroup struct {
	Key                   string         `json:"key"`
	AccountName           string         `json:"account_name,omitempty"`
	Count                 int            `json:"count"`
	BySeverity            map[string]int `json:"by_severity"`
	ExploitAvailableCount int            `json:"exploit_available_count"`
	FixAvailableCount     int            `json:"fix_available_count"`
	CrossToolDedupedCount int            `json:"cross_tool_deduped_count"`
}

// SecurityFindingsSummaryTotals carries top-level exploit, fix, and dedup rollups
// for GET /api/v0/security/findings/summary.
type SecurityFindingsSummaryTotals struct {
	ExploitAvailable int `json:"exploit_available"`
	FixAvailable     int `json:"fix_available"`
	CrossToolDeduped int `json:"cross_tool_deduped"`
}

// SecurityFindingsSummaryResponse is the data payload returned by
// GET /api/v0/security/findings/summary.
type SecurityFindingsSummaryResponse struct {
	GroupBy       string                         `json:"group_by"`
	TotalFindings int                            `json:"total_findings"`
	Groups        []SecurityFindingsSummaryGroup `json:"groups"`
	Count         int                            `json:"count"`
	Limit         int                            `json:"limit"`
	Offset        int                            `json:"offset"`
	NextOffset    *int                           `json:"next_offset"`
	Totals        SecurityFindingsSummaryTotals  `json:"totals"`
	Truncated     bool                           `json:"truncated"`
	Pagination    pagination.Metadata            `json:"pagination"`
	Filters       SecurityFindingsFilters        `json:"filters"`
	Scoped        bool                           `json:"scoped,omitempty"`
}

func nextSecurityOffset(offset, returned int, hasMore bool, maxOff int) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	if maxOff > 0 && next > maxOff {
		return nil
	}
	return &next
}

// VulnerabilitySummary summarizes advisory metadata (NVD/OSV/GHSA/KEV/EPSS) for a CVE.
type VulnerabilitySummary struct {
	CVEID           string   `json:"cve_id"`
	CanonicalIDs    []string `json:"canonical_ids,omitempty"`
	GHSAIDs         []string `json:"ghsa_ids,omitempty"`
	OSVIDs          []string `json:"osv_ids,omitempty"`
	SeverityLabel   string   `json:"severity_label,omitempty"`
	CVSSScore       float64  `json:"cvss_score,omitempty"`
	CVSSVector      string   `json:"cvss_vector,omitempty"`
	EPSSProbability string   `json:"epss_probability,omitempty"`
	EPSSPercentile  string   `json:"epss_percentile,omitempty"`
	KnownExploited  bool     `json:"known_exploited"`
	KEVDateAdded    string   `json:"kev_date_added,omitempty"`
	KEVDueDate      string   `json:"kev_due_date,omitempty"`
	Sources         []string `json:"sources,omitempty"`
	FixedVersions   []string `json:"fixed_versions,omitempty"`
}

// CVECodeImpactItem summarizes one affected repository/package finding for a CVE.
type CVECodeImpactItem struct {
	FindingID           string   `json:"finding_id"`
	RepositoryID        string   `json:"repository_id,omitempty"`
	RepositoryName      string   `json:"repository_name,omitempty"`
	PackageID           string   `json:"package_id,omitempty"`
	PackageName         string   `json:"package_name,omitempty"`
	Ecosystem           string   `json:"ecosystem,omitempty"`
	ObservedVersion     string   `json:"observed_version,omitempty"`
	FixedVersion        string   `json:"fixed_version,omitempty"`
	ImpactStatus        string   `json:"impact_status"`
	PriorityBucket      string   `json:"priority_bucket,omitempty"`
	PriorityScore       int      `json:"priority_score,omitempty"`
	KnownExploited      bool     `json:"known_exploited"`
	RuntimeReachability string   `json:"runtime_reachability,omitempty"`
	SubjectDigest       string   `json:"subject_digest,omitempty"`
	ImageRef            string   `json:"image_ref,omitempty"`
	WorkloadIDs         []string `json:"workload_ids,omitempty"`
	Environments        []string `json:"environments,omitempty"`
}

// CVESecurityAlertItem summarizes one provider alert reconciled for a CVE.
type CVESecurityAlertItem struct {
	ReconciliationID     string `json:"reconciliation_id"`
	Provider             string `json:"provider,omitempty"`
	ProviderAlertID      string `json:"provider_alert_id,omitempty"`
	ProviderState        string `json:"provider_state,omitempty"`
	RepositoryID         string `json:"repository_id,omitempty"`
	RepositoryName       string `json:"repository_name,omitempty"`
	PackageName          string `json:"package_name,omitempty"`
	ManifestPath         string `json:"manifest_path,omitempty"`
	Severity             string `json:"severity,omitempty"`
	ReconciliationStatus string `json:"reconciliation_status,omitempty"`
	SourceURL            string `json:"source_url,omitempty"`
}

// CVEContainerImageItem summarizes one container image identity linked to a CVE.
type CVEContainerImageItem struct {
	IdentityID               string   `json:"identity_id,omitempty"`
	Digest                   string   `json:"digest"`
	ImageRef                 string   `json:"image_ref,omitempty"`
	RepositoryID             string   `json:"repository_id,omitempty"`
	SourceRepositoryIDs      []string `json:"source_repository_ids,omitempty"`
	SourceRevision           string   `json:"source_revision,omitempty"`
	SourceRevisionProvenance string   `json:"source_revision_provenance,omitempty"`
	WorkloadIDs              []string `json:"workload_ids,omitempty"`
	Outcome                  string   `json:"outcome,omitempty"`
}

// CVESBOMAttachmentItem summarizes one SBOM or attestation attachment linked to a CVE.
type CVESBOMAttachmentItem struct {
	AttachmentID       string `json:"attachment_id"`
	SubjectDigest      string `json:"subject_digest,omitempty"`
	DocumentID         string `json:"document_id,omitempty"`
	AttachmentStatus   string `json:"attachment_status,omitempty"`
	VerificationStatus string `json:"verification_status,omitempty"`
	ArtifactKind       string `json:"artifact_kind,omitempty"`
	Format             string `json:"format,omitempty"`
	ComponentCount     int    `json:"component_count,omitempty"`
}

// CVEContainersAndSBOMs groups OCI/ECR container images and SBOM attachments.
type CVEContainersAndSBOMs struct {
	ContainerImages []CVEContainerImageItem `json:"container_images"`
	SBOMAttachments []CVESBOMAttachmentItem `json:"sbom_attachments"`
}

// CVEBlastRadiusHost summarizes an overlapping :ToxicCombinationFinding host.
type CVEBlastRadiusHost struct {
	FindingUID  string `json:"finding_uid"`
	RuleID      string `json:"rule_id"`
	Title       string `json:"title"`
	Severity    string `json:"severity"`
	RiskScore   int    `json:"risk_score"`
	FactorCount int    `json:"factor_count"`
	HostUID     string `json:"host_uid"`
	HostARN     string `json:"host_arn,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Region      string `json:"region,omitempty"`
}

// MissingBridge explicitly documents an absent correlation bridge without fabrication.
type MissingBridge struct {
	Stage  string `json:"stage"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// CVECorrelationSummary is the compact cross-domain rollup for a CVE.
type CVECorrelationSummary struct {
	CodeReposCount         int      `json:"code_repos_count"`
	AlertsCount            int      `json:"alerts_count"`
	ContainerImagesCount   int      `json:"container_images_count"`
	SBOMAttachmentsCount   int      `json:"sbom_attachments_count"`
	CloudFindingsCount     int      `json:"cloud_findings_count"`
	CloudAccounts          []string `json:"cloud_accounts"`
	ToxicHostsCount        int      `json:"toxic_hosts_count"`
	CorrelatesCodeAndCloud bool     `json:"correlates_code_and_cloud"`
}

// CVECorrelationResponse is the data payload returned by
// GET /api/v0/security/cve/{cve_id}/correlation.
type CVECorrelationResponse struct {
	CVEID              string                     `json:"cve_id"`
	Vulnerability      *VulnerabilitySummary      `json:"vulnerability,omitempty"`
	CodeImpact         []CVECodeImpactItem        `json:"code_impact"`
	SecurityAlerts     []CVESecurityAlertItem     `json:"security_alerts"`
	ContainersAndSBOMs CVEContainersAndSBOMs      `json:"containers_and_sboms"`
	CloudRuntime       []CloudSecurityFindingItem `json:"cloud_runtime"`
	BlastRadius        []CVEBlastRadiusHost       `json:"blast_radius"`
	MissingBridges     []MissingBridge            `json:"missing_bridges"`
	Summary            CVECorrelationSummary      `json:"summary"`
	Scoped             bool                       `json:"scoped,omitempty"`
}
