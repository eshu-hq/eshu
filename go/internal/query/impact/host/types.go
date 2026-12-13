// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// Capability is the registered query capability for POST /api/v0/impact/host-blast-radius.
	Capability = "platform_impact.host_blast_radius"
	// Route is the closed HTTP route pattern used in spans and ownership metrics.
	Route = "POST /api/v0/impact/host-blast-radius"
	// RoutePath is the URL path mounted on the HTTP mux.
	RoutePath = "/api/v0/impact/host-blast-radius"

	// DefaultLimit bounds each section's list size when limit is omitted.
	DefaultLimit = 25
	// MaxLimit is the inclusive upper bound on per-section list size.
	MaxLimit = 50
	// MaxResponseBytes enforces a strict < 256 KiB serialized envelope budget.
	MaxResponseBytes = 256 * 1024

	statusObserved    = "observed"
	statusNotObserved = "NOT_OBSERVED"

	withheldLateralAndCodePeers    = ownership.WithheldPathsThroughUngrantedNodes
	withheldUnownedHostSignals     = "ungranted_lateral_and_code_ownership"
	withheldToxicCombinations      = "toxic_combinations"
	withheldActiveSecurityFindings = "active_security_findings"

	maxSelectorLen        = 512
	candidateLimit        = 25
	scopedCandidateLimit  = 250
	scopedSectionFetchCap = 250
	maxPerImageCVELimit   = 10
	maxSummaryLength      = 240
)

// Dependencies provides graph-only runtime collaborators for host blast radius.
type Dependencies struct {
	Neo4j       querycontract.GraphQuery
	Profile     querycontract.QueryProfile
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// Request is the strict-decoded JSON body for POST /api/v0/impact/host-blast-radius.
type Request struct {
	InstanceID string `json:"instance_id,omitempty"`
	ARN        string `json:"arn,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	UID        string `json:"uid,omitempty"`
	Limit      *int   `json:"limit,omitempty"`
	Offset     *int   `json:"offset,omitempty"`
}

// QueryEcho echoes the validated lookup selectors, resolved limit, and offset.
type QueryEcho struct {
	InstanceID string `json:"instance_id,omitempty"`
	ARN        string `json:"arn,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	UID        string `json:"uid,omitempty"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

// HostIdentity describes the resolved target CloudResource host.
type HostIdentity struct {
	UID                string `json:"uid"`
	ARN                string `json:"arn,omitempty"`
	ResourceID         string `json:"resource_id,omitempty"`
	Name               string `json:"name,omitempty"`
	ResourceType       string `json:"resource_type,omitempty"`
	State              string `json:"state,omitempty"`
	AccountID          string `json:"account_id,omitempty"`
	Region             string `json:"region,omitempty"`
	Environment        string `json:"environment,omitempty"`
	InstanceProfileARN string `json:"instance_profile_arn,omitempty"`
}

// IngressEdgeSection summarizes public and indirect exposure for the host.
type IngressEdgeSection struct {
	Status                string       `json:"status"`
	PublicIPAssociated    bool         `json:"public_ip_associated"`
	IndirectlyExposed     bool         `json:"indirectly_exposed"`
	IndirectExposureState string       `json:"indirect_exposure_state,omitempty"`
	WAFPosture            string       `json:"waf_posture,omitempty"`
	OriginBypassRisk      bool         `json:"origin_bypass_risk"`
	EntryPoints           []EntryPoint `json:"entry_points"`
}

// EntryPoint represents one EXPOSED_VIA target CloudResource.
type EntryPoint struct {
	UID              string   `json:"uid"`
	ARN              string   `json:"arn,omitempty"`
	ResourceID       string   `json:"resource_id,omitempty"`
	Name             string   `json:"name,omitempty"`
	ResourceType     string   `json:"resource_type,omitempty"`
	ExposureMode     string   `json:"exposure_mode,omitempty"`
	WAFPosture       string   `json:"waf_posture,omitempty"`
	OriginBypassRisk bool     `json:"origin_bypass_risk"`
	ViaUIDs          []string `json:"via_uids"`
	HopCount         int      `json:"hop_count"`
	Port             *int     `json:"port,omitempty"`
	Protocol         string   `json:"protocol,omitempty"`
	ResolutionMode   string   `json:"resolution_mode,omitempty"`
	SourceFactIDs    []string `json:"source_fact_ids"`
}

// HostPostureSection captures IMDS configuration, SSM platform/apps, EOL
// evaluations, advisories, running container images and image CVEs, and
// pre-computed toxic combinations.
type HostPostureSection struct {
	Status                 string                  `json:"status"`
	IMDSv2Required         *bool                   `json:"imds_v2_required,omitempty"`
	IMDSHTTPEndpoint       string                  `json:"imds_http_endpoint,omitempty"`
	IMDSPutHopLimit        *int                    `json:"imds_http_put_hop_limit,omitempty"`
	InstanceProfileARN     string                  `json:"instance_profile_arn,omitempty"`
	Platform               *SSMPlatform            `json:"platform,omitempty"`
	Applications           []SSMApplication        `json:"applications"`
	EOLFindings            []EOLFinding            `json:"eol_findings"`
	Advisories             []AdvisoryFinding       `json:"advisories"`
	RunningContainerImages []RunningContainerImage `json:"running_container_images"`
	ToxicCombinations      []ToxicFindingRef       `json:"toxic_combinations"`
}

// RunningContainerImage describes one container image running on the host via
// ECS Task -[:RUNS_ON]-> EC2 Instance and ECS Task -[:RUNS_IMAGE]-> ContainerImage,
// along with active image CVEs correlated via :AFFECTS.
type RunningContainerImage struct {
	TaskUID       string              `json:"task_uid"`
	TaskARN       string              `json:"task_arn,omitempty"`
	TaskID        string              `json:"task_id,omitempty"`
	TaskName      string              `json:"task_name,omitempty"`
	ImageUID      string              `json:"image_uid"`
	ImageDigest   string              `json:"image_digest,omitempty"`
	ImageRef      string              `json:"image_ref,omitempty"`
	Repository    string              `json:"repository,omitempty"`
	CVECount      int                 `json:"cve_count"`
	CriticalCount int                 `json:"critical_count"`
	HighCount     int                 `json:"high_count"`
	CVEs          []ContainerImageCVE `json:"cves"`
}

// ContainerImageCVE describes one active :CloudSecurityFinding CVE affecting a
// running :ContainerImage on the host via :AFFECTS.
type ContainerImageCVE struct {
	UID              string   `json:"uid"`
	CVEID            string   `json:"cve_id,omitempty"`
	SourceService    string   `json:"source_service,omitempty"`
	FindingID        string   `json:"finding_id,omitempty"`
	FindingType      string   `json:"finding_type,omitempty"`
	SeverityLabel    string   `json:"severity_label"`
	SeverityRank     int      `json:"severity_rank"`
	Title            string   `json:"title,omitempty"`
	PackageName      string   `json:"package_name,omitempty"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	FixedVersion     string   `json:"fixed_version,omitempty"`
	FixAvailable     *bool    `json:"fix_available,omitempty"`
	ExploitAvailable *bool    `json:"exploit_available,omitempty"`
	EPSSScore        *float64 `json:"epss_score,omitempty"`
	LastSeenAt       string   `json:"last_seen_at,omitempty"`
}

// SSMPlatform describes the host OS from SSMHostPlatform.
type SSMPlatform struct {
	PlatformType    string `json:"platform_type,omitempty"`
	PlatformName    string `json:"platform_name,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	SourceFactID    string `json:"source_fact_id,omitempty"`
}

// SSMApplication describes an installed host package from SSMHostApplication.
type SSMApplication struct {
	Name         string `json:"name"`
	Version      string `json:"version,omitempty"`
	Release      string `json:"release,omitempty"`
	Architecture string `json:"architecture,omitempty"`
	SourceFactID string `json:"source_fact_id,omitempty"`
}

// EOLFinding captures one deterministic end-of-life evaluation from go/internal/eol.
type EOLFinding struct {
	Subject           string `json:"subject"`
	Source            string `json:"source"`
	Product           string `json:"product,omitempty"`
	Cycle             string `json:"cycle,omitempty"`
	Status            string `json:"status"`
	EOLDate           string `json:"eol_date,omitempty"`
	SupportDate       string `json:"support_date,omitempty"`
	MaintenanceStatus string `json:"maintenance_status,omitempty"`
	RepoID            string `json:"repo_id,omitempty"`
}

// AdvisoryFinding captures a linked repository CVE/GHSA AdvisoryGroup.
type AdvisoryFinding struct {
	RepoID          string   `json:"repo_id"`
	AdvisoryGroupID string   `json:"advisory_group_id"`
	CVEIDs          []string `json:"cve_ids"`
	AdvisoryIDs     []string `json:"advisory_ids"`
	Ecosystem       string   `json:"ecosystem,omitempty"`
	PURL            string   `json:"purl,omitempty"`
}

// ToxicFindingRef summarizes a pre-materialized ToxicCombinationFinding linked to the host.
type ToxicFindingRef struct {
	UID               string   `json:"uid"`
	RuleID            string   `json:"rule_id"`
	Title             string   `json:"title"`
	Severity          string   `json:"severity"`
	RiskScore         int      `json:"risk_score"`
	FactorCount       int      `json:"factor_count"`
	OmittedCollectors []string `json:"omitted_collectors"`
}

// IAMBlastRadiusSection summarizes IAM profile, roles, trust assumptions,
// escalation primitives, wildcard grants, and concrete permissions.
type IAMBlastRadiusSection struct {
	Status               string                `json:"status"`
	InstanceProfile      *ResourceRef          `json:"instance_profile,omitempty"`
	Roles                []ResourceRef         `json:"roles"`
	AssumableRoles       []ResourceRef         `json:"assumable_roles"`
	EscalationTargets    []EscalationTarget    `json:"escalation_targets"`
	BroadWildcardGrants  []WildcardGrant       `json:"broad_wildcard_grants"`
	EffectivePermissions []EffectivePermission `json:"effective_permissions"`
}

// ResourceRef identifies a linked CloudResource node.
type ResourceRef struct {
	UID          string `json:"uid"`
	ARN          string `json:"arn,omitempty"`
	Name         string `json:"name,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
}

// EscalationTarget represents one CAN_ESCALATE_TO privilege escalation edge.
type EscalationTarget struct {
	Target         ResourceRef `json:"target"`
	Primitives     []string    `json:"primitives"`
	PrimitiveCount int         `json:"primitive_count"`
}

// WildcardGrant represents one CAN_PERFORM_BROAD -> :IAMWildcardScope edge.
type WildcardGrant struct {
	RoleUID         string   `json:"role_uid"`
	WildcardTier    string   `json:"wildcard_tier,omitempty"`
	ScopeKind       string   `json:"scope_kind,omitempty"`
	Service         string   `json:"service,omitempty"`
	Actions         []string `json:"actions"`
	Conditioned     bool     `json:"conditioned"`
	ResourcePattern string   `json:"resource_pattern,omitempty"`
}

// EffectivePermission represents one CAN_PERFORM edge on a target resource.
type EffectivePermission struct {
	RoleUID         string      `json:"role_uid"`
	Target          ResourceRef `json:"target"`
	Actions         []string    `json:"actions"`
	ActionCount     int         `json:"action_count"`
	EvaluationScope string      `json:"evaluation_scope,omitempty"`
	GrantSources    []string    `json:"grant_sources"`
}

// VPCLateralReachabilitySection captures lateral peer paths and internet egress rules.
type VPCLateralReachabilitySection struct {
	Status                  string                   `json:"status"`
	LateralPeers            []LateralPeer            `json:"lateral_peers"`
	UnrestrictedEgressRules []UnrestrictedEgressRule `json:"unrestricted_egress_rules"`
}

// LateralPeer represents one CAN_REACH_LATERALLY target CloudResource.
type LateralPeer struct {
	Peer              ResourceRef `json:"peer"`
	Protocols         []string    `json:"protocols"`
	PortRanges        []string    `json:"port_ranges"`
	ReachabilityScope string      `json:"reachability_scope,omitempty"`
	ConfidenceTier    string      `json:"confidence_tier,omitempty"`
	TargetAuthPosture string      `json:"target_auth_posture,omitempty"`
}

// UnrestrictedEgressRule captures an ALLOWS_EGRESS rule targeting internet CIDR blocks.
type UnrestrictedEgressRule struct {
	ENIUID   string `json:"eni_uid"`
	SGUID    string `json:"sg_uid"`
	SGName   string `json:"sg_name,omitempty"`
	RuleUID  string `json:"rule_uid"`
	Protocol string `json:"protocol,omitempty"`
	FromPort *int   `json:"from_port,omitempty"`
	ToPort   *int   `json:"to_port,omitempty"`
	CIDR     string `json:"cidr,omitempty"`
}

// OwningRepository identifies the primary owning repository for the host.
type OwningRepository struct {
	RepoID    string `json:"repo_id"`
	RepoSlug  string `json:"repo_slug,omitempty"`
	RemoteURL string `json:"remote_url,omitempty"`
}

// TerraformHCLHandle locates a Terraform HCL declaration backing the host.
type TerraformHCLHandle struct {
	RepoID       string `json:"repo_id,omitempty"`
	FilePath     string `json:"file_path,omitempty"`
	Address      string `json:"address,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	LineNumber   *int   `json:"line_number,omitempty"`
}

// DeploymentPipelineRef identifies a CI/CD or GitOps pipeline linked to the
// host's owning repository.
type DeploymentPipelineRef struct {
	RepoID       string `json:"repo_id,omitempty"`
	PipelineKind string `json:"pipeline_kind"`
	Name         string `json:"name,omitempty"`
	Path         string `json:"path,omitempty"`
	SourceRepo   string `json:"source_repo,omitempty"`
}

// CodeAndIaCOwnershipSection keeps authoritative ownership strictly separated
// from low-confidence heuristic tag candidates.
type CodeAndIaCOwnershipSection struct {
	Status                 string                   `json:"status"`
	OwningRepo             *OwningRepository        `json:"owning_repo,omitempty"`
	EffectiveOwner         string                   `json:"effective_owner,omitempty"`
	TerraformHCLHandles    []TerraformHCLHandle     `json:"terraform_hcl_handles"`
	DeploymentPipelines    []DeploymentPipelineRef  `json:"deployment_pipelines"`
	Authoritative          AuthoritativeOwnership   `json:"authoritative"`
	HeuristicTagCandidates []TagCorrelatedCandidate `json:"heuristic_tag_candidates"`
}

// AuthoritativeOwnership contains high-confidence graph-linked workloads,
// Terraform state resources, and repositories.
type AuthoritativeOwnership struct {
	Workloads      []WorkloadOwnership       `json:"workloads"`
	TerraformState []TerraformStateOwnership `json:"terraform_state"`
	Repositories   []RepositoryOwnership     `json:"repositories"`
}

// WorkloadOwnership describes a WorkloadInstance -> USES -> host link.
type WorkloadOwnership struct {
	InstanceID   string `json:"instance_id"`
	InstanceUID  string `json:"instance_uid,omitempty"`
	WorkloadID   string `json:"workload_id,omitempty"`
	WorkloadName string `json:"workload_name,omitempty"`
	Environment  string `json:"environment,omitempty"`
	RepoID       string `json:"repo_id,omitempty"`
}

// TerraformStateOwnership describes a TerraformStateResource -> APPLIED_AS -> host link.
type TerraformStateOwnership struct {
	UID          string `json:"uid"`
	Address      string `json:"address,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ModuleUID    string `json:"module_uid,omitempty"`
	ModuleSource string `json:"module_source,omitempty"`
	RepoID       string `json:"repo_id,omitempty"`
	FilePath     string `json:"file_path,omitempty"`
}

// RepositoryOwnership summarizes a repository owning the host through workloads or IaC.
type RepositoryOwnership struct {
	RepoID     string `json:"repo_id"`
	Name       string `json:"name,omitempty"`
	LinkSource string `json:"link_source"`
}

// TagCorrelatedCandidate represents a heuristic TAG_CORRELATED_WITH match.
type TagCorrelatedCandidate struct {
	TerraformStateUID      string   `json:"terraform_state_uid"`
	Address                string   `json:"address,omitempty"`
	ResourceType           string   `json:"resource_type,omitempty"`
	ProvenanceTier         string   `json:"provenance_tier"`
	Confidence             float64  `json:"confidence"`
	MatchedTagKeys         []string `json:"matched_tag_keys"`
	NormalizedTagSignature string   `json:"normalized_tag_signature,omitempty"`
	ResolutionMode         string   `json:"resolution_mode,omitempty"`
}

// ForensicLogLocationsSection lists LOGS_TO targets for the host, its network
// attachments, and its exposure entry points.
type ForensicLogLocationsSection struct {
	Status string    `json:"status"`
	Sinks  []LogSink `json:"sinks"`
}

// LogSink describes one resolved logging destination.
type LogSink struct {
	SourceUID         string   `json:"source_uid,omitempty"`
	LogSourceType     string   `json:"log_source_type,omitempty"`
	LogSourceTypes    []string `json:"log_source_types,omitempty"`
	TargetServiceType string   `json:"target_service_type,omitempty"`
	TargetUID         string   `json:"target_uid"`
	TargetARN         string   `json:"target_arn,omitempty"`
	TargetName        string   `json:"target_name,omitempty"`
	ResolutionMode    string   `json:"resolution_mode,omitempty"`
}

// ActiveSecurityFindingsSection summarizes normalized active :CloudSecurityFinding
// nodes affecting the host or its attached IAM roles/instance profile via :AFFECTS.
type ActiveSecurityFindingsSection struct {
	Status   string                `json:"status"`
	Findings []HostSecurityFinding `json:"findings"`
}

// HostSecurityFinding describes one active :CloudSecurityFinding linked to the
// host or an attached IAM identity resource.
type HostSecurityFinding struct {
	UID                 string   `json:"uid"`
	SourceService       string   `json:"source_service"`
	SourceServices      []string `json:"source_services,omitempty"`
	FindingID           string   `json:"finding_id"`
	FindingType         string   `json:"finding_type"`
	SeverityLabel       string   `json:"severity_label"`
	SeverityRank        int      `json:"severity_rank"`
	RecordState         string   `json:"record_state"`
	Category            string   `json:"category,omitempty"`
	Title               string   `json:"title,omitempty"`
	SeverityScore       *float64 `json:"severity_score,omitempty"`
	LastSeenAt          string   `json:"last_seen_at,omitempty"`
	ConsoleURL          string   `json:"console_url,omitempty"`
	MatchedResourceUID  string   `json:"matched_resource_uid,omitempty"`
	MatchedResourceARN  string   `json:"matched_resource_arn,omitempty"`
	MatchedResourceID   string   `json:"matched_resource_id,omitempty"`
	MatchedResourceType string   `json:"matched_resource_type,omitempty"`
}

// Response is the data payload returned by POST /api/v0/impact/host-blast-radius.
type Response struct {
	Found                  bool                          `json:"found"`
	Query                  QueryEcho                     `json:"query"`
	Host                   *HostIdentity                 `json:"host,omitempty"`
	Scoped                 bool                          `json:"scoped,omitempty"`
	WithheldSections       []string                      `json:"withheld_sections,omitempty"`
	IngressEdge            IngressEdgeSection            `json:"ingress_edge"`
	HostPostureAndCVEs     HostPostureSection            `json:"host_posture_and_cves"`
	IAMBlastRadius         IAMBlastRadiusSection         `json:"iam_blast_radius"`
	VPCLateralReachability VPCLateralReachabilitySection `json:"vpc_lateral_reachability"`
	CodeAndIaCOwnership    CodeAndIaCOwnershipSection    `json:"code_and_iac_ownership"`
	ForensicLogLocations   ForensicLogLocationsSection   `json:"forensic_log_locations"`
	ActiveSecurityFindings ActiveSecurityFindingsSection `json:"active_security_findings"`
	// NextOffset is the next page's offset when any section has more rows.
	NextOffset *int `json:"next_offset"`
	// Pagination is the canonical offset-mode continuation block (#12741).
	Pagination pagination.Metadata `json:"pagination"`
}
