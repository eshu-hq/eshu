// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packet

import "strings"

// Supply-chain impact read vocabulary, moved from
// go/internal/query/supply/chain/impact so the packet composers and eshu-cli
// read them without importing the handler package. These are the JSON wire
// shapes of the impact explanation API: moving them changes no tag, no
// value, and no method. The store, decode, and readiness-classifier logic
// stays in the impact package and now spells these names with the packet
// qualifier.

// ExplanationFilter is the bounded input accepted by the
// vulnerability impact explanation route.
type ExplanationFilter struct {
	FindingID     string `json:"finding_id,omitempty"`
	AdvisoryID    string `json:"advisory_id,omitempty"`
	CVEID         string `json:"cve_id,omitempty"`
	PackageID     string `json:"package_id,omitempty"`
	RepositoryID  string `json:"repository_id,omitempty"`
	SubjectDigest string `json:"subject_digest,omitempty"`
	ImageRef      string `json:"image_ref,omitempty"`
	WorkloadID    string `json:"workload_id,omitempty"`
	ServiceID     string `json:"service_id,omitempty"`
	// AllowedRepositoryIDs and AllowedScopeIDs carry scoped-token repository
	// and ingestion-scope grants (#5167 W5). When both are empty the read is
	// unrestricted (shared token, all-scope admin, or local dev mode). When
	// either is populated the query intersects the matched finding's
	// repository_id/scope_id with the granted set before a finding is ever
	// returned, so a scoped caller can never explain an out-of-grant finding
	// even when the request anchors on a non-repository selector such as
	// finding_id, CVE, advisory, package, image, service, workload, or
	// subject digest. These are excluded from JSON marshaling (Input echoes
	// filter back to the caller) since they are an authorization concern, not
	// caller-supplied input.
	AllowedRepositoryIDs []string `json:"-"`
	AllowedScopeIDs      []string `json:"-"`
}

// ExplanationResult is the public API and MCP data payload for
// explaining one vulnerability finding or a bounded no-evidence scope.
type ExplanationResult struct {
	Outcome              string                `json:"outcome"`
	EvidencePacketHandle string                `json:"evidence_packet_handle,omitempty"`
	Input                ExplanationFilter     `json:"input"`
	Finding              *FindingResult        `json:"finding,omitempty"`
	Advisory             AdvisoryExplanation   `json:"advisory"`
	Component            ComponentExplanation  `json:"component"`
	Version              VersionExplanation    `json:"version"`
	DependencyChain      *DependencyChain      `json:"dependency_chain,omitempty"`
	Anchors              ExplanationAnchors    `json:"anchors"`
	Path                 []PathHop             `json:"impact_path,omitempty"`
	Evidence             []EvidenceFactSummary `json:"evidence"`
	Readiness            ReadinessEnvelope     `json:"readiness"`
	MissingEvidence      []string              `json:"missing_evidence,omitempty"`
	Freshness            ExplanationFreshness  `json:"freshness"`
	// Remediation is the reducer-owned advisory-only safe-upgrade
	// recommendation enriched with vulnerable-range evidence from the
	// referenced advisory facts (issue #595). Nil when the finding is too
	// old to carry remediation metadata.
	Remediation *Remediation `json:"remediation,omitempty"`
	// Truncated is true when the finding references more evidence than one
	// bounded explanation carries: the evidence fact read stopped at the cap, or
	// at least one evidence-derived list (evidence, advisory sources and
	// references, anchors, dependency path, impact path, missing evidence,
	// remediation lists) was cut to its cap. Omitted when nothing was cut.
	Truncated bool `json:"truncated,omitempty"`
}

// AdvisoryExplanation summarizes advisory evidence selected
// for a finding and the source-reported vulnerable range when available.
type AdvisoryExplanation struct {
	CVEID                      string           `json:"cve_id,omitempty"`
	AdvisoryID                 string           `json:"advisory_id,omitempty"`
	VulnerableRange            string           `json:"vulnerable_range,omitempty"`
	RangeSource                string           `json:"range_source,omitempty"`
	SelectedSeveritySource     string           `json:"selected_severity_source,omitempty"`
	SelectedFixedVersionSource string           `json:"selected_fixed_version_source,omitempty"`
	Sources                    []AdvisorySource `json:"sources,omitempty"`
	References                 []string         `json:"references,omitempty"`
}

// ComponentExplanation identifies the package or component
// version matched by reducer-owned impact evidence.
type ComponentExplanation struct {
	PackageID       string `json:"package_id,omitempty"`
	Ecosystem       string `json:"ecosystem,omitempty"`
	PackageName     string `json:"package_name,omitempty"`
	PURL            string `json:"purl,omitempty"`
	ProductCriteria string `json:"product_criteria,omitempty"`
	MatchCriteriaID string `json:"match_criteria_id,omitempty"`
	ObservedVersion string `json:"observed_version,omitempty"`
	ManifestRange   string `json:"manifest_range,omitempty"`
}

// VersionExplanation keeps version observations separate from
// advisory range and remediation metadata.
type VersionExplanation struct {
	ObservedVersion string `json:"observed_version,omitempty"`
	ManifestRange   string `json:"manifest_range,omitempty"`
	VulnerableRange string `json:"vulnerable_range,omitempty"`
	FixedVersion    string `json:"fixed_version,omitempty"`
	VersionEvidence string `json:"version_evidence"`
}

// DependencyChain explains direct versus transitive package
// evidence when a manifest, lockfile, or SBOM source provided it.
type DependencyChain struct {
	Path             []string `json:"path,omitempty"`
	Depth            int      `json:"depth,omitempty"`
	DirectDependency *bool    `json:"direct_dependency,omitempty"`
}

// ExplanationAnchors lists scoped evidence anchors. Empty
// anchor families remain omitted rather than inferred from names or tags.
type ExplanationAnchors struct {
	RepositoryID    string                `json:"repository_id,omitempty"`
	SubjectDigest   string                `json:"subject_digest,omitempty"`
	ManifestPaths   []string              `json:"manifest_paths,omitempty"`
	LockfilePaths   []string              `json:"lockfile_paths,omitempty"`
	SBOMDocuments   []string              `json:"sbom_documents,omitempty"`
	ImageDigests    []string              `json:"image_digests,omitempty"`
	ImageRefs       []string              `json:"image_refs,omitempty"`
	Workloads       []string              `json:"workloads,omitempty"`
	Deployments     []string              `json:"deployments,omitempty"`
	Services        []string              `json:"services,omitempty"`
	Environments    []string              `json:"environments,omitempty"`
	CatalogEntities []string              `json:"catalog_entities,omitempty"`
	CatalogOwners   []string              `json:"catalog_owners,omitempty"`
	ProviderAlerts  []ProviderAlertAnchor `json:"provider_alerts,omitempty"`
	EvidenceFactIDs []string              `json:"evidence_fact_ids,omitempty"`
}

// PathHop reports one present or missing hop in the
// reducer-owned vulnerability impact path.
type PathHop struct {
	Hop             string   `json:"hop"`
	Status          string   `json:"status"`
	EvidenceFactIDs []string `json:"evidence_fact_ids,omitempty"`
	MissingEvidence []string `json:"missing_evidence,omitempty"`
}

// ProviderAlertAnchor preserves provider alert evidence without
// promoting it into owned package, image, workload, or deployment truth.
type ProviderAlertAnchor struct {
	Provider     string `json:"provider,omitempty"`
	AlertID      string `json:"alert_id,omitempty"`
	State        string `json:"state,omitempty"`
	ManifestPath string `json:"manifest_path,omitempty"`
}

// EvidenceFactSummary is a compact source/reducer fact preview
// for one evidence id referenced by the finding.
type EvidenceFactSummary struct {
	FactID           string `json:"fact_id"`
	FactKind         string `json:"fact_kind"`
	SourceSystem     string `json:"source_system,omitempty"`
	SourceConfidence string `json:"source_confidence,omitempty"`
	ObservedAt       string `json:"observed_at,omitempty"`
}

// ExplanationFreshness exposes evidence observation freshness
// for the explanation payload itself.
type ExplanationFreshness struct {
	State             string `json:"state"`
	LatestObservedAt  string `json:"latest_observed_at,omitempty"`
	EvidenceFactCount int    `json:"evidence_fact_count"`
}

// HasBoundedScope reports whether the filter anchors on a finding ID or pairs
// a CVE or advisory selector with at least one concrete target scope.
func (f ExplanationFilter) HasBoundedScope() bool {
	if strings.TrimSpace(f.FindingID) != "" {
		return true
	}
	if strings.TrimSpace(f.CVEID) != "" {
		return f.hasTargetScope()
	}
	if strings.TrimSpace(f.AdvisoryID) == "" {
		return false
	}
	return f.hasTargetScope()
}

func (f ExplanationFilter) hasTargetScope() bool {
	return strings.TrimSpace(f.PackageID) != "" ||
		strings.TrimSpace(f.RepositoryID) != "" ||
		strings.TrimSpace(f.SubjectDigest) != "" ||
		strings.TrimSpace(f.ImageRef) != "" ||
		strings.TrimSpace(f.WorkloadID) != "" ||
		strings.TrimSpace(f.ServiceID) != ""
}

// ReadinessScope projects the filter's advisory and target selectors into a
// TargetScope for readiness classification.
func (f ExplanationFilter) ReadinessScope() TargetScope {
	return TargetScope{
		CVEID:         f.CVEID,
		AdvisoryID:    f.AdvisoryID,
		PackageID:     f.PackageID,
		RepositoryID:  f.RepositoryID,
		SubjectDigest: f.SubjectDigest,
		ImageRef:      f.ImageRef,
		WorkloadID:    f.WorkloadID,
		ServiceID:     f.ServiceID,
	}
}

const (
	// ServiceCatalogCorrelationMissingReason is the reason
	// BuildFindingResult records when no service-catalog correlation
	// evidence was found at all for a finding.
	ServiceCatalogCorrelationMissingReason = "service catalog correlation evidence missing"
	// ServiceCatalogAnchorMissingReason is the reason BuildFindingResult
	// records when correlation evidence exists but does not resolve to a
	// known service/workload catalog anchor.
	ServiceCatalogAnchorMissingReason = "service/workload catalog anchor missing"
)

// FindingResult is one reducer-owned vulnerability impact row
// returned by the public API.
//
// Priority fields are reducer-owned triage metadata. They explain urgency but
// never change impact_status, missing_evidence, or readiness truth.
type FindingResult struct {
	FindingID             string                 `json:"finding_id"`
	CVEID                 string                 `json:"cve_id,omitempty"`
	AdvisoryID            string                 `json:"advisory_id,omitempty"`
	PackageID             string                 `json:"package_id,omitempty"`
	Ecosystem             string                 `json:"ecosystem,omitempty"`
	PackageName           string                 `json:"package_name,omitempty"`
	PURL                  string                 `json:"purl,omitempty"`
	ProductCriteria       string                 `json:"product_criteria,omitempty"`
	MatchCriteriaID       string                 `json:"match_criteria_id,omitempty"`
	ObservedVersion       string                 `json:"observed_version,omitempty"`
	RequestedRange        string                 `json:"requested_range,omitempty"`
	FixedVersion          string                 `json:"fixed_version,omitempty"`
	VulnerableRange       string                 `json:"vulnerable_range,omitempty"`
	MatchReason           string                 `json:"match_reason,omitempty"`
	Status                string                 `json:"impact_status"`
	Confidence            string                 `json:"confidence,omitempty"`
	CVSSScore             float64                `json:"cvss_score,omitempty"`
	AdvisoryPublishedAt   string                 `json:"advisory_published_at,omitempty"`
	AdvisoryUpdatedAt     string                 `json:"advisory_updated_at,omitempty"`
	EPSSProbability       string                 `json:"epss_probability,omitempty"`
	EPSSPercentile        string                 `json:"epss_percentile,omitempty"`
	KnownExploited        bool                   `json:"known_exploited"`
	PriorityReason        string                 `json:"priority_reason,omitempty"`
	PriorityScore         int                    `json:"priority_score,omitempty"`
	PriorityBucket        string                 `json:"priority_bucket,omitempty"`
	PriorityReasonCodes   []string               `json:"priority_reason_codes,omitempty"`
	PriorityContributions []PriorityContribution `json:"priority_contributions,omitempty"`
	// ExploitedTier is the additive #9882 item-4.5 exploited rank (kev,
	// ssvc_active, epss, none). Omitted for rows written before the tier
	// existed. Like the score and bucket, it is triage metadata and never
	// changes impact_status, missing_evidence, or readiness truth.
	ExploitedTier       string              `json:"exploited_tier,omitempty"`
	RuntimeReachability string              `json:"runtime_reachability,omitempty"`
	Reachability        *ReachabilityResult `json:"reachability,omitempty"`
	RepositoryID        string              `json:"repository_id,omitempty"`
	RepositoryName      string              `json:"repository_name,omitempty"`
	SubjectDigest       string              `json:"subject_digest,omitempty"`
	ImageRef            string              `json:"image_ref,omitempty"`
	DependencyScope     string              `json:"dependency_scope,omitempty"`
	WorkloadIDs         []string            `json:"workload_ids,omitempty"`
	DeploymentIDs       []string            `json:"deployment_ids,omitempty"`
	ServiceIDs          []string            `json:"service_ids,omitempty"`
	Environments        []string            `json:"environments,omitempty"`
	// EnvironmentEvidence records, per environment name in Environments,
	// whether the strongest deployment evidence for that environment was
	// "deploy_event" or "declared" (issue #5426). Omitted when empty.
	EnvironmentEvidence map[string]string `json:"environment_evidence,omitempty"`
	// CIDeclaredArtifactDigest and CIDeclaredImageRef carry the matched
	// cicd_run_correlation deployment's OWN declared artifact identity
	// (issue #5469), persisted only when that deployment matched through a
	// strong artifact-identity branch (digest or image-ref equality), never
	// the weak repository+environment+operational-anchor branch. This is
	// the evidence version_resolution_corroboration's provenance_ci_declared
	// entry (when present) discloses as digest_or_version. Omitted when no
	// strong-branch CI/CD deployment evidence exists.
	CIDeclaredArtifactDigest string `json:"ci_declared_artifact_digest,omitempty"`
	CIDeclaredImageRef       string `json:"ci_declared_image_ref,omitempty"`
	// CloudRuntimeResourceRefs names the observed cloud compute resources
	// (running ECS task / image-package Lambda ARNs) whose running image digest
	// matches this finding's subject digest — runtime-observed deployment
	// evidence that drives the runtime_confirmed deployment_truth_tier, distinct
	// from the CI-declared deployment anchors (#5452).
	CloudRuntimeResourceRefs []string `json:"cloud_runtime_resource_refs,omitempty"`
	// KubernetesRuntimeWorkloadRefs carries exact digest-bound current workload
	// evidence. It is not the repository-level runtime_context workload list.
	KubernetesRuntimeWorkloadRefs []KubernetesRuntimeWorkloadRef `json:"kubernetes_runtime_workload_refs,omitempty"`
	// KubernetesRuntimeProbe reports the per-digest candidate cap and bounded
	// completeness state for the Kubernetes runtime graph probe.
	KubernetesRuntimeProbe *KubernetesRuntimeProbeMetadata `json:"kubernetes_runtime_probe,omitempty"`
	// RuntimeContext carries the read-time-resolved runtime context
	// (workloads, services, deployments, environments, catalog refs) resolved
	// from this finding's repository_id at query time (issue #5746). It is
	// labeled with truth_basis "read_time_resolved" so callers cannot mistake
	// it for baked workload_ids/service_ids/environments. The matching filters
	// resolve the same current repository mappings independently (#5747)
	// without mutating this reducer-owned payload.
	RuntimeContext    *RuntimeContextResult `json:"runtime_context,omitempty"`
	CatalogEntityRefs []string              `json:"catalog_entity_refs,omitempty"`
	CatalogOwnerRefs  []string              `json:"catalog_owner_refs,omitempty"`
	DependencyPath    []string              `json:"dependency_path,omitempty"`
	DependencyDepth   int                   `json:"dependency_depth,omitempty"`
	DirectDependency  *bool                 `json:"direct_dependency,omitempty"`
	MissingEvidence   []string              `json:"missing_evidence,omitempty"`
	EvidencePath      []string              `json:"evidence_path,omitempty"`
	EvidenceFactIDs   []string              `json:"evidence_fact_ids,omitempty"`
	SourceFreshness   string                `json:"source_freshness,omitempty"`
	SourceConfidence  string                `json:"source_confidence,omitempty"`
	Provenance        *Provenance           `json:"provenance,omitempty"`
	// Suppression carries the reducer VEX/operator-policy decision attached
	// to this finding. The reducer always populates a decision (state=active
	// when nothing matched) so callers can audit suppression provenance even
	// when the finding is hidden from the default view.
	Suppression *SuppressionDecisionRow `json:"suppression,omitempty"`
	// DetectionProfile names whether the row meets the precise exact-version
	// bar or only the broader comprehensive owned-anchor profile.
	DetectionProfile string `json:"detection_profile,omitempty"`
	// Remediation is the reducer-owned advisory-only safe-upgrade
	// recommendation for this finding (issue #595). Older rows that predate
	// remediation computation omit this block.
	Remediation *Remediation `json:"remediation,omitempty"`
	// DeploymentTruthTier classifies the strongest deployment evidence
	// available for this finding's repository or workload context, using the
	// shared truth.DeploymentTruthTier vocabulary (#5471). Omitted when the
	// finding has no deployment anchor at all.
	DeploymentTruthTier string `json:"deployment_truth_tier,omitempty"`
	// VersionResolutionTier discloses which deployment-truth tier the
	// judged version/digest for this finding was resolved from (#5469),
	// reusing the shared truth.DeploymentTruthTier vocabulary verbatim. It
	// can differ from DeploymentTruthTier: DeploymentTruthTier reports the
	// strongest tier with ANY deployment evidence, while
	// VersionResolutionTier requires that tier's evidence to also carry a
	// concrete version/digest claim. Omitted when the finding has no
	// version/digest evidence at all.
	VersionResolutionTier string `json:"version_resolution_tier,omitempty"`
	// VersionResolutionCorroboration lists every other deployment-truth tier
	// that also makes a version/digest claim for this finding -- including a
	// tier whose claim was ineligible to win (for example a CI-declared
	// digest that contradicts the finding's own subject_digest, review
	// finding R1) or whose claim disagrees with VersionResolutionTier's
	// judged value. Each entry's agreement field is a closed three-state
	// vocabulary (agrees/disagrees/not_comparable): a cross-axis comparison,
	// such as a config-materialized version against a digest-based winner,
	// is reported not_comparable rather than a misleading "disagrees"
	// (review finding R6). Omitted when no other tier makes a claim.
	VersionResolutionCorroboration []VersionResolutionCorroboration `json:"version_resolution_corroboration,omitempty"`
	SubjectKind                    string                           `json:"subject_kind,omitempty"`
	SubjectID                      string                           `json:"subject_id,omitempty"`
	HostInstanceID                 string                           `json:"host_instance_id,omitempty"`
	EOLRisk                        *EOLRisk                         `json:"eol_risk,omitempty"`
}

// EOLRisk carries reducer/eol lifecycle risk metadata attached to a finding or
// declared runtime row.
type EOLRisk struct {
	Status            string `json:"status"`
	Cycle             string `json:"cycle,omitempty"`
	EOLDate           string `json:"eol_date,omitempty"`
	SupportDate       string `json:"support_date,omitempty"`
	MaintenanceStatus string `json:"maintenance_status,omitempty"`
	Product           string `json:"product,omitempty"`
	Vendor            string `json:"vendor,omitempty"`
	Reason            string `json:"reason,omitempty"`
	SnapshotDate      string `json:"snapshot_date,omitempty"`
	SnapshotAgeDays   int    `json:"snapshot_age_days,omitempty"`
	Stale             bool   `json:"stale,omitempty"`
}

// PriorityContribution explains one reducer priority input.
type PriorityContribution struct {
	ReasonCode   string `json:"reason_code"`
	Input        string `json:"input"`
	Value        string `json:"value,omitempty"`
	Contribution int    `json:"contribution"`
}

// ReachabilityResult is the stable reachability enrichment envelope
// attached to one vulnerability finding. It is separate from impact_status and
// confidence so callers cannot treat reachability absence as a clean result.
type ReachabilityResult struct {
	State            string   `json:"state"`
	Confidence       string   `json:"confidence,omitempty"`
	Source           string   `json:"source,omitempty"`
	Evidence         string   `json:"evidence,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	LanguageMaturity string   `json:"language_maturity,omitempty"`
	MissingEvidence  []string `json:"missing_evidence,omitempty"`
	// ScanLevel, ScanMode, ScannerVersion, and TraceCount carry the
	// govulncheck scan provenance behind a Go verdict (#10028). They are
	// present only when the scan reported them; other ecosystems and
	// pre-provenance facts leave them empty.
	ScanLevel      string `json:"scan_level,omitempty"`
	ScanMode       string `json:"scan_mode,omitempty"`
	ScannerVersion string `json:"scanner_version,omitempty"`
	TraceCount     *int   `json:"trace_count,omitempty"`
}

// SuppressionDecisionRow is the API-shaped suppression decision
// attached to one impact finding. The reducer produces an "active" row when
// no suppression matched.
type SuppressionDecisionRow struct {
	State          string `json:"state"`
	SuppressionID  string `json:"suppression_id,omitempty"`
	Source         string `json:"source,omitempty"`
	Justification  string `json:"justification,omitempty"`
	Author         string `json:"author,omitempty"`
	AuthoredAt     string `json:"authored_at,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
	Reason         string `json:"reason,omitempty"`
	EvidenceRef    string `json:"evidence_ref,omitempty"`
	VEXDocumentID  string `json:"vex_document_id,omitempty"`
	VEXStatementID string `json:"vex_statement_id,omitempty"`
	// MatchedID is the finding-side identity the winning suppression named
	// (#10409): an advisory-group member id, or the finding's own cve or
	// advisory id. MatchedField is the scope field that supplied it and
	// MatchedVia is "direct" or "group_member". Empty when no identity
	// field named the finding.
	MatchedID    string `json:"matched_id,omitempty"`
	MatchedField string `json:"matched_field,omitempty"`
	MatchedVia   string `json:"matched_via,omitempty"`
}
