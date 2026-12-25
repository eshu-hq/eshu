// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packet

// Provenance preserves per-source advisory provenance for one
// supply-chain impact finding. Reducers select one severity and one
// fixed-version using documented ecosystem-aware priority while keeping every
// other source observation as an alternate so callers can explain selection
// and detect vendor/upstream disagreement.
type Provenance struct {
	SelectedSeveritySource string  `json:"selected_severity_source,omitempty"`
	SelectedSeverityScore  float64 `json:"selected_severity_score,omitempty"`
	// SelectedSeverityScoreSource is "derived_from_vector" when the reducer
	// computed SelectedSeverityScore from SelectedSeverityVector, and absent
	// when the source reported the score (#9693).
	SelectedSeverityScoreSource string               `json:"selected_severity_score_source,omitempty"`
	SelectedSeverityVector      string               `json:"selected_severity_vector,omitempty"`
	SelectedSeverityLabel       string               `json:"selected_severity_label,omitempty"`
	SelectedFixedVersionSource  string               `json:"selected_fixed_version_source,omitempty"`
	SelectedRangeSource         string               `json:"selected_range_source,omitempty"`
	SelectedEPSSScoreDate       string               `json:"selected_epss_score_date,omitempty"`
	SelectedEPSSModelVersion    string               `json:"selected_epss_model_version,omitempty"`
	AlternateSeverities         []AlternateSeverity  `json:"alternate_severities,omitempty"`
	FixedVersionBranches        []FixedVersionBranch `json:"fixed_version_branches,omitempty"`
	AdvisorySources             []AdvisorySource     `json:"advisory_sources,omitempty"`
	// AdvisoryRetraction explains an advisory_retracted finding (#9695).
	AdvisoryRetraction *AdvisoryRetraction `json:"advisory_retraction,omitempty"`
}

// IsEmpty reports whether the provenance carries no selection at all.
// It lives on the type (not with the payload decoders) so the finding
// decoders can test emptiness without importing the handler package.
func (p Provenance) IsEmpty() bool {
	return p.SelectedSeveritySource == "" &&
		p.SelectedSeverityScore == 0 &&
		p.SelectedSeverityScoreSource == "" &&
		p.SelectedSeverityVector == "" &&
		p.SelectedSeverityLabel == "" &&
		p.SelectedFixedVersionSource == "" &&
		p.SelectedRangeSource == "" &&
		p.SelectedEPSSScoreDate == "" &&
		p.SelectedEPSSModelVersion == "" &&
		len(p.AlternateSeverities) == 0 &&
		len(p.FixedVersionBranches) == 0 &&
		len(p.AdvisorySources) == 0 &&
		p.AdvisoryRetraction == nil
}

// AlternateSeverity is one non-selected source severity preserved
// for explainability.
type AlternateSeverity struct {
	Source string  `json:"source"`
	Score  float64 `json:"score,omitempty"`
	// ScoreSource is "derived_from_vector" when Score was computed from Vector,
	// and absent when the source reported it.
	ScoreSource string `json:"score_source,omitempty"`
	Vector      string `json:"vector,omitempty"`
	Label       string `json:"label,omitempty"`
}

// FixedVersionBranch is one source-attributed fixed-version branch
// for one impact finding.
type FixedVersionBranch struct {
	Version string `json:"version"`
	Source  string `json:"source"`
}

// AdvisorySource is one source-attributed advisory observation
// behind a finding, including when the source last updated it and when it
// was withdrawn.
type AdvisorySource struct {
	Source          string `json:"source"`
	AdvisoryID      string `json:"advisory_id,omitempty"`
	SourceUpdatedAt string `json:"source_updated_at,omitempty"`
	WithdrawnAt     string `json:"withdrawn_at,omitempty"`
	// Status and ReplacedBy are what the source reported (#9695).
	Status     string   `json:"status,omitempty"`
	ReplacedBy []string `json:"replaced_by,omitempty"`
}

// AdvisoryRetraction is the explanation the reducer attaches to a finding whose
// every source record rejected or withdrew its advisory (#9695). ReplacedBy
// repeats only what a source stated; Eshu never infers a replacement.
type AdvisoryRetraction struct {
	ReasonCode string             `json:"reason_code"`
	Reason     string             `json:"reason"`
	ReplacedBy []string           `json:"replaced_by,omitempty"`
	Sources    []RetractionSource `json:"sources,omitempty"`
}

// RetractionSource is one source record that retracted its advisory.
type RetractionSource struct {
	Source      string   `json:"source"`
	AdvisoryID  string   `json:"advisory_id,omitempty"`
	ReasonCode  string   `json:"reason_code"`
	Status      string   `json:"status,omitempty"`
	WithdrawnAt string   `json:"withdrawn_at,omitempty"`
	ReplacedBy  []string `json:"replaced_by,omitempty"`
}

// Remediation is the advisory-only safe-upgrade recommendation
// the reducer attaches to one vulnerability impact finding (issue #595). It
// records the installed version, the source-reported vulnerable range, the
// first patched version Eshu can defend, every published fixed-version
// branch, the manifest range preserved from package consumption evidence,
// whether that manifest range admits the patched version, the direct or
// transitive designation, the parent package the caller would need to
// upgrade for transitive findings, the ecosystem the remediation was
// computed for, a stable machine-readable reason code, a confidence label,
// and structured missing-evidence reasons.
//
// The reducer never auto-applies remediation; this block is strictly
// advisory.
type Remediation struct {
	Ecosystem              string               `json:"ecosystem,omitempty"`
	CurrentVersion         string               `json:"current_version,omitempty"`
	VulnerableRange        string               `json:"vulnerable_range,omitempty"`
	FixedVersionSource     string               `json:"fixed_version_source,omitempty"`
	MatchReason            string               `json:"match_reason,omitempty"`
	FirstPatchedVersion    string               `json:"first_patched_version,omitempty"`
	PatchedVersionBranches []FixedVersionBranch `json:"patched_version_branches,omitempty"`
	ManifestRange          string               `json:"manifest_range,omitempty"`
	ManifestAllowsFix      string               `json:"manifest_allows_fix,omitempty"`
	Direct                 *bool                `json:"direct,omitempty"`
	ParentPackage          string               `json:"parent_package,omitempty"`
	Confidence             string               `json:"confidence,omitempty"`
	Reason                 string               `json:"reason,omitempty"`
	MissingEvidence        []string             `json:"missing_evidence,omitempty"`
}

// ReadinessState classifies one bounded vulnerability impact
// answer so callers can tell missing target coverage from a clean result.
type ReadinessState string

const (
	// ReadinessStateNotConfigured means Eshu has no advisory ingestion for the
	// requested scope, so a zero-finding answer cannot be interpreted as safe.
	ReadinessStateNotConfigured ReadinessState = "not_configured"
	// ReadinessStateTargetIncomplete means at least one required target source
	// reported partial or in-flight collection for the requested scope.
	ReadinessStateTargetIncomplete ReadinessState = "target_incomplete"
	// ReadinessStateTargetSkipped means every required target source settled
	// and at least one requested derived package carries planner skip
	// evidence: the system already knows it will never plan that package, so
	// nothing is in flight for it. The planner's skip reason rides in
	// incomplete_reasons as osv:skipped:<reason> and in the derived row's
	// skip_reasons. Callers must not interpret this as clean or affected.
	ReadinessStateTargetSkipped ReadinessState = "target_skipped"
	// ReadinessStateEvidenceIncomplete means some target evidence exists but a
	// required join family is missing for the requested scope.
	ReadinessStateEvidenceIncomplete ReadinessState = "evidence_incomplete"
	// ReadinessStateReadyZeroFindings means required evidence is present, the
	// reducer ran, and no impact finding matched the scope.
	ReadinessStateReadyZeroFindings ReadinessState = "ready_zero_findings"
	// ReadinessStateReadyWithFindings means required evidence is present and
	// reducer-owned impact findings exist for the scope.
	ReadinessStateReadyWithFindings ReadinessState = "ready_with_findings"
	// ReadinessStateAmbiguousScope means the bounded scope matched multiple
	// reducer-owned impact findings, so callers must narrow the request before
	// interpreting readiness as clean or affected.
	ReadinessStateAmbiguousScope ReadinessState = "ambiguous_scope"
	// ReadinessStateReadinessUnavailable means the readiness lookup itself
	// failed; the findings page is still returned but its coverage cannot be
	// classified. Callers must not interpret zero findings as safe in this
	// state.
	ReadinessStateReadinessUnavailable ReadinessState = "readiness_unavailable"
	// ReadinessStateUnsupported means Eshu observed real target evidence
	// (owned dependency in an unsupported ecosystem, package-manager file
	// flagged with an unsupported lockfile feature, VCS/path/URL/editable
	// dependency source, malformed/unsupported SBOM, oversized
	// package-registry metadata, or unsupported image manifest) the matcher
	// cannot resolve into a finding. Callers must not interpret this as clean
	// or affected.
	ReadinessStateUnsupported ReadinessState = "unsupported"
)

// ReadinessEnvelope is the readiness payload attached to a
// vulnerability impact response so a UI, MCP client, or operator can tell
// "nothing matched" from "Eshu has not collected the evidence yet."
type ReadinessEnvelope struct {
	State              ReadinessState      `json:"readiness_state"`
	TargetScope        TargetScope         `json:"target_scope"`
	EvidenceSources    []EvidenceFamily    `json:"evidence_sources"`
	SourceSnapshots    []SourceSnapshot    `json:"source_snapshots,omitempty"`
	SourceStates       []SourceState       `json:"source_states,omitempty"`
	UnsupportedTargets []UnsupportedTarget `json:"unsupported_targets,omitempty"`
	MissingEvidence    []string            `json:"missing_evidence,omitempty"`
	IncompleteReasons  []string            `json:"incomplete_reasons,omitempty"`
	Freshness          string              `json:"freshness"`
	Counts             ReadinessCounts     `json:"counts"`
}

// TargetScope echoes the bounded anchors the caller used so
// the readiness verdict is reproducible without re-deriving query parameters.
type TargetScope struct {
	CVEID         string `json:"cve_id,omitempty"`
	AdvisoryID    string `json:"advisory_id,omitempty"`
	PackageID     string `json:"package_id,omitempty"`
	RepositoryID  string `json:"repository_id,omitempty"`
	SubjectDigest string `json:"subject_digest,omitempty"`
	ImageRef      string `json:"image_ref,omitempty"`
	Ecosystem     string `json:"ecosystem,omitempty"`
	WorkloadID    string `json:"workload_id,omitempty"`
	ServiceID     string `json:"service_id,omitempty"`
	Environment   string `json:"environment,omitempty"`
	Severity      string `json:"severity,omitempty"`
	Status        string `json:"impact_status,omitempty"`
}

// EvidenceFamily summarizes one source-evidence family for the
// requested scope without leaking package names or advisory bodies.
const (
	// EvidenceFamilyVulnerabilityOSPackage groups installed OS-package
	// evidence from the OS-package vulnerability collector (apk/dpkg/rpm),
	// counted only for the scanned image the request's subject digest or
	// image reference resolves to. os_package facts carry no image identity
	// of their own (sdk/go/factschema/vulnerability/v1/os_package.go); the
	// readiness store resolves the digest through the sibling
	// scanner_worker.analysis fact, pair-keyed first (same scope and
	// generation, the reducer's SubjectDigest key:
	// go/internal/reducer/supplychain/core/impact.go) with a scope-level
	// fallback across committed generations for provably single-digest
	// scopes (issue #8878: sibling tiers supersede the analysis generation
	// under the active os_package generation). The fallback is withheld on
	// rescanned multi-digest scopes (issue #9685), where scope-level
	// attribution would count another image's packages; the pair-keyed
	// image_reference arm is withheld there too (issue #9691), since both
	// generations of a rescan share one reference. A present-but-zero
	// count for an image that DID scan (see
	// EvidenceFamilyScannerWorkerAnalysis) is therefore ambiguous on its
	// own: on a single-digest scope it is a valid "no installed packages
	// found" observation, while on a multi-digest scope with an older
	// subject digest it is a deliberately withheld attribution, not a
	// clean scan and not missing evidence. Tell the two apart by the
	// scope's digest cardinality (scope_with_multiple_digests), never by
	// the zero alone.
	EvidenceFamilyVulnerabilityOSPackage = "vulnerability.os_package"
	// EvidenceFamilyScannerWorkerAnalysis groups scanner-worker image
	// analysis facts, which the analyzer emits only for a completed image
	// scan (sdk/go/factschema/scannerworker/v1/analysis.go). This is the
	// signal that distinguishes "this image was never scanned" (family
	// absent) from "scanned and clean" (family present, zero findings): the
	// analysis fact is recorded whether or not the scan found any installed
	// OS packages to match.
	EvidenceFamilyScannerWorkerAnalysis = "scanner_worker.analysis"
)

type EvidenceFamily struct {
	Family           string `json:"family"`
	FactCount        int    `json:"fact_count"`
	LatestObservedAt string `json:"latest_observed_at,omitempty"`
	Freshness        string `json:"freshness,omitempty"`
}

// SourceSnapshot exposes source-cache and observation metadata
// for vulnerability source snapshots without returning raw advisory payloads.
type SourceSnapshot struct {
	Source               string `json:"source"`
	Ecosystem            string `json:"ecosystem,omitempty"`
	CacheArtifactVersion string `json:"cache_artifact_version,omitempty"`
	SnapshotDigest       string `json:"snapshot_digest,omitempty"`
	LastUpdatedAt        string `json:"last_updated_at,omitempty"`
	Freshness            string `json:"freshness,omitempty"`
	Complete             bool   `json:"complete"`
	WarningCode          string `json:"warning_code,omitempty"`
	WarningMessage       string `json:"warning_message,omitempty"`
}

// ReadinessCounts surfaces enough numeric coverage to diagnose
// a zero or partial answer without exposing raw payloads.
type ReadinessCounts struct {
	FindingsReturned   int            `json:"findings_returned"`
	FindingsTruncated  bool           `json:"findings_truncated"`
	FindingsByStatus   map[string]int `json:"findings_by_status,omitempty"`
	EvidenceFactsTotal int            `json:"evidence_facts_total"`
}

// SourceState exposes durable vulnerability source
// checkpoint, retry, and freshness state without raw advisory payloads.
type SourceState struct {
	CollectorInstanceID string            `json:"collector_instance_id"`
	ScopeID             string            `json:"scope_id"`
	Source              string            `json:"source"`
	Ecosystem           string            `json:"ecosystem,omitempty"`
	CollectionWindow    SourceStateWindow `json:"collection_window,omitempty"`
	LastAttemptAt       string            `json:"last_attempt_at,omitempty"`
	LastSuccessAt       string            `json:"last_success_at,omitempty"`
	NextRetryAt         string            `json:"next_retry_at,omitempty"`
	LastErrorClass      string            `json:"last_error_class,omitempty"`
	FreshnessState      string            `json:"freshness_state"`
	TerminalStatus      string            `json:"terminal_status"`
	ResultCount         int               `json:"result_count"`
	WarningCount        int               `json:"warning_count"`
	UpdatedAt           string            `json:"updated_at,omitempty"`
	// Derived marks one aggregate row standing for every derived
	// owned-package OSV scope that covers the request's packages in one
	// (collector instance, source, ecosystem). Its scope_id is a
	// derived:// name, not a collector scope. The fields below are set only
	// on derived rows. FreshnessState is the worst aged state of the kept
	// scopes, read as pending when any requested package has no scope.
	Derived bool `json:"derived,omitempty"`
	// ScopeCount is the number of distinct derived scopes kept: the newest
	// scope per requested package and release, then deduplicated. It includes a
	// planned release with no state yet, which reads pending.
	ScopeCount int `json:"scope_count,omitempty"`
	// PackageCount is the number of requested packages a scope covered or the
	// latest plan expects a scope for; it does not mean every release is fresh.
	PackageCount int `json:"package_count,omitempty"`
	// UnmatchedPackageCount is the number of requested packages no derived
	// scope covered. It includes packages the planner skipped and scopes
	// written before package keys were recorded.
	UnmatchedPackageCount int `json:"unmatched_package_count,omitempty"`
	// FreshCount through PendingCount count the kept scopes by aged state.
	FreshCount       int `json:"fresh_count,omitempty"`
	StaleCount       int `json:"stale_count,omitempty"`
	FailedCount      int `json:"failed_count,omitempty"`
	RateLimitedCount int `json:"rate_limited_count,omitempty"`
	PartialCount     int `json:"partial_count,omitempty"`
	PendingCount     int `json:"pending_count,omitempty"`
	// ScopeIDs lists up to 10 kept scope ids, worst state first and oldest
	// success first within a state.
	ScopeIDs []string `json:"scope_ids,omitempty"`
	// MultiCVETarget marks a configured NVD target that lists several CVEs:
	// absence stays per target, so the target certifies none of its CVEs
	// absent once NVD returned any record for it (#9322).
	MultiCVETarget bool `json:"multi_cve_target,omitempty"`
	// SkippedPackageCount is the number of requested packages no derived
	// scope covered that carry planner skip evidence on a derived aggregate
	// row (#9612). It is zero on configured rows.
	SkippedPackageCount int `json:"skipped_package_count,omitempty"`
	// SkipReasons lists the distinct planner skip reasons behind the skipped
	// packages, such as derived_target_non_exact_version. It carries reasons
	// only, never package names.
	SkipReasons []string `json:"skip_reasons,omitempty"`
	// RetiredReleases names the derived releases the fleet probe retired for
	// this aggregate, as source:distro:release (osv:alpine:v3.17): a release
	// no active installed package still carries stops counting even when its
	// last state is not fresh. A retired release never appears in
	// incomplete_reasons; this field is the operator-visible record that it
	// stopped counting (#10135).
	RetiredReleases  []string `json:"retired_releases,omitempty"`
	coverageEligible bool
	coverageZero     bool
}

// SourceStateWindow is the bounded source collection window.
type SourceStateWindow struct {
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
}

// UnsupportedTarget describes one observed vulnerability
// target Eshu cannot match precisely with the current matcher set. Targets
// carry the kind of evidence Eshu saw and a stable reason code so callers can
// tell "we observed something we cannot resolve" from "we collected nothing".
//
// Unsupported targets never imply the target is safe or affected. They are
// coverage-gap evidence: the producer observed a real artifact but the
// matcher could not turn that artifact into a finding.
type UnsupportedTarget struct {
	TargetKind     string `json:"target_kind"`
	Reason         string `json:"reason"`
	Count          int    `json:"count"`
	Ecosystem      string `json:"ecosystem,omitempty"`
	LockfileFlavor string `json:"lockfile_flavor,omitempty"`
	FeatureToken   string `json:"feature_token,omitempty"`
}

// VersionResolutionCorroboration is one weaker deployment-truth
// tier's own digest/version claim for a finding whose judged version/digest
// (version_resolution_tier) was resolved from a stronger tier. Every present
// weaker tier is disclosed here, including a tier whose claim disagrees with
// the winner -- Agreement is "disagrees" in that case rather than the entry
// being dropped, so an operator can see that two evidence sources disagree
// instead of only ever seeing confirmation. A cross-axis pair (for example a
// version compared against a digest) can never textually agree, so it is
// reported "not_comparable" rather than a misleading "disagrees".
type VersionResolutionCorroboration struct {
	Tier            string `json:"tier"`
	DigestOrVersion string `json:"digest_or_version,omitempty"`
	EvidenceKind    string `json:"evidence_kind,omitempty"`
	Agreement       string `json:"agreement"`
}

// RuntimeContextResult is the response-side envelope attached to
// one impact finding as `runtime_context` (#5746). TruthBasis labels the
// resolution path so a caller cannot mistake these IDs for baked payload
// fields. The workload_id/service_id/environment filters resolve the same
// current repository mappings independently (#5747).
type RuntimeContextResult struct {
	// TruthBasis is always "read_time_resolved": the context was resolved
	// from the repository's active runtime facts at query time, not baked
	// into the finding at reduce time. Empty lists are an honest "no runtime
	// facts landed yet" (fresh ingest) that self-heals on the next read.
	TruthBasis    string   `json:"truth_basis"`
	WorkloadIDs   []string `json:"workload_ids,omitempty"`
	ServiceIDs    []string `json:"service_ids,omitempty"`
	DeploymentIDs []string `json:"deployment_ids,omitempty"`
	Environments  []string `json:"environments,omitempty"`
	// EnvironmentEvidence records the strongest current corroboration state for
	// each admitted exact (subject_digest, environment) lookup. Repository
	// context contributes candidate names only; it cannot supply or default an
	// evidence value. Values use the existing deploy_event/declared vocabulary.
	EnvironmentEvidence map[string]string `json:"environment_evidence,omitempty"`
	// EnvironmentEvidenceProbe reports this finding's page-weighted current
	// confirmation budget. CandidatesTruncated means visible candidate names
	// exceeded that budget; it never reflects hidden or unauthorized facts.
	EnvironmentEvidenceProbe *RuntimeEnvironmentEvidenceProbe `json:"environment_evidence_probe,omitempty"`
	CatalogEntityRefs        []string                         `json:"catalog_entity_refs,omitempty"`
	CatalogOwnerRefs         []string                         `json:"catalog_owner_refs,omitempty"`
}

// RuntimeEnvironmentEvidenceProbe describes the bounded current
// confirmation work performed for one finding's environment candidates.
type RuntimeEnvironmentEvidenceProbe struct {
	CandidateLimit      int  `json:"candidate_limit"`
	CandidatesTruncated bool `json:"candidates_truncated"`
}

// KubernetesRuntimeWorkloadRef is one current, authorized Kubernetes workload
// observed running the parent finding's exact subject digest.
type KubernetesRuntimeWorkloadRef struct {
	UID       string `json:"workload_uid"`
	ClusterID string `json:"cluster_id,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

// KubernetesRuntimeProbeMetadata describes the bounded, page-weighted
// digest-local candidate budget. A nil WorkloadRefsTruncated means
// authorization prevents the caller from learning whether hidden candidates
// exist.
type KubernetesRuntimeProbeMetadata struct {
	CandidateLimit        int   `json:"candidate_limit"`
	WorkloadRefsTruncated *bool `json:"workload_refs_truncated"`
}
