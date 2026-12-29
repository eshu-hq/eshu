// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// PayloadBool forwards to [payloadcore.PayloadBool].
func PayloadBool(payload map[string]any, key string) bool {
	return payloadcore.PayloadBool(payload, key)
}

// SupplyChainVersionReasonRubyGemsAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonRubyGemsAffectedRange = "rubygems_affected_range"

// JsTSPackageAPIMissingEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPIMissingEvidence = "package_api_missing_evidence"

// SupplyChainVersionReasonDPKGExactKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonDPKGExactKnownFixed = "dpkg_exact_known_fixed"

// AdvisoryRetraction records that every source observation of one CVE group
// retracted its advisory. It is the single input to the advisory_retracted
// suppression state, whether the source said rejected or withdrawn.
type AdvisoryRetraction struct {
	// ReasonCode is one of the AdvisoryRetraction* constants.
	ReasonCode string
	// Reason is the sentence a reader sees on the finding.
	Reason string
	// ReplacedBy is the sorted, de-duplicated union of the replacement CVE ids
	// the retracting sources stated. Empty unless a source stated one.
	ReplacedBy []string
	// Sources names each retracting observation, ordered by source then id.
	Sources []AdvisoryRetractionSource
}

// PayloadKeyFanOutRemaining defines a supply-chain domain constant in the finding package.
const

// PayloadKeyFanOutRemaining is the work-item payload key holding the sorted
// holder scope ids a claim did not reach.
PayloadKeyFanOutRemaining = "fanout_remaining"

// SupplyChainVersionReasonNuGetSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonNuGetSemverKnownFixed = "nuget_semver_known_fixed"

// SupplyChainVersionReasonHexSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonHexSemverKnownFixed = "hex_semver_known_fixed"

// SupplyChainVersionReasonPyPIPep440KnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonPyPIPep440KnownFixed = "pypi_pep440_known_fixed"

// SupplyChainVersionReasonComposerSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonComposerSemverKnownFixed = "composer_semver_known_fixed"

// AlternateSeverity is one source-attributed severity that was not selected
// for the finding but is preserved so callers can see vendor/source
// disagreement.
type AlternateSeverity struct {
	Source string
	Score  float64
	// ScoreSource is cvss.ScoreSourceDerivedFromVector when Score was computed
	// from Vector rather than reported by Source, and empty otherwise.
	ScoreSource string
	Vector      string
	Label       string
}

// SupplyChainSuppressionDecision is the reducer's per-finding suppression
// outcome. It is always populated (state=active when no suppression matched)
// so the writer can persist a deterministic block and the API can explain
// suppression context regardless of whether the finding is hidden.
type SupplyChainSuppressionDecision struct {
	State          SupplyChainSuppressionState
	SuppressionID  string
	Source         string
	Justification  string
	Author         string
	AuthoredAt     time.Time
	ExpiresAt      time.Time
	Reason         string
	EvidenceRef    string
	VEXDocumentID  string
	VEXStatementID string
	// MatchedID is the finding-side identity the winning suppression named
	// (#10409 D1): a group member id, or the finding's cve_id/advisory_id on
	// a direct naming. MatchedField is the scope field that supplied it
	// ("cve_id" or "advisory_id") and MatchedVia tells a direct naming from
	// a group-member (alias) match. All three are empty when no identity
	// field named the finding, so an operator can audit why a GHSA-named
	// VEX hid a CVE-keyed finding.
	MatchedID    string
	MatchedField string
	MatchedVia   string
}

// SupplyChainVersionReasonRPMKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonRPMKnownFixed = "rpm_known_fixed"

// SupplyChainWorkloadRepositoryID executes supply-chain reducer logic in the finding package.
func SupplyChainWorkloadRepositoryID(envelope facts.Envelope) string {
	direct := payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(envelope.Payload, "repository_id"),
		payloadcore.PayloadStr(envelope.Payload, "repo_id"),
	)
	if direct != "" {
		return direct
	}
	scoped := payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(envelope.Payload, "scope_id"),
		envelope.ScopeID,
	)
	if repositoryID := repositoryIDFromReducerScope(scoped); repositoryID != "" {
		return repositoryID
	}
	for _, scopeID := range payloadcore.PayloadOrderedStrings(envelope.Payload, "related_scope_ids") {
		if repositoryID := repositoryIDFromReducerScope(scopeID); repositoryID != "" {
			return repositoryID
		}
	}
	return strings.TrimSpace(scoped)
}

// AdvisoryAuthorityDependency identifies the server-owned grant that made an
// advisory generation available to one scan target. Readers must recheck it
// before selecting or returning a persisted finding.
type AdvisoryAuthorityDependency struct {
	Kind                 string
	ScanTargetID         string
	ID                   string
	RevisionID           string
	AuthorityEpoch       int64
	AdvisoryScopeEpoch   int64
	AdvisoryScopeID      string
	AdvisoryGenerationID string
	ConfigFingerprint    string
	ProviderID           string
	TrustedSourceClass   string
	ContentProfile       string
}

// JsTSPackageAPIReExportEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPIReExportEvidence = "package_api_reexport"

// SupplyChainVersionReasonAPKAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonAPKAffectedRange = "apk_affected_range"

// SupplyChainReachabilityUnknown defines a supply-chain domain constant in the finding package.
const

// SupplyChainReachabilityUnknown means Eshu has some target evidence but
// cannot classify call/runtime reachability.
SupplyChainReachabilityUnknown SupplyChainReachabilityState = "unknown"

// FixedVersionBranch records one source-attributed fixed-version branch.
type FixedVersionBranch struct {
	Version string
	Source  string
}

// SupplyChainServiceWorkloadPair records one (ServiceID, WorkloadID) pair
// exactly as it appeared together on a single reducer_service_catalog_
// correlation fact (#5466 round-8 review F-2). It exists because
// finding.ServiceIDs/WorkloadIDs are independently flattened, deduplicated
// lists with no record of which value paired with which -- WorkloadIDs in
// particular mixes this genuinely-paired source with
// reducer_workload_identity's workload IDs, which have no known service at
// all. suppressionServiceWorkloadPairMatches
// (scope.go) uses this to verify a
// suppression scoped by BOTH workload_id and service_id names a combination
// that actually co-occurred, rather than two independently-true list
// memberships that never occurred together.
type SupplyChainServiceWorkloadPair struct {
	ServiceID  string
	WorkloadID string
}

// SupplyChainReachabilityNotCalled defines a supply-chain domain constant in the finding package.
const

// SupplyChainReachabilityNotCalled means an ecosystem-specific analyzer
// proved the vulnerable symbol or package is not called from an entrypoint.
SupplyChainReachabilityNotCalled SupplyChainReachabilityState = "not_called"

// SupplyChainVersionReasonNPMSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonNPMSemverKnownFixed = "npm_semver_known_fixed"

// SupplyChainVersionReasonPubSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonPubSemverAffectedRange = "pub_semver_affected_range"

// SupplyChainVersionReasonPubSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonPubSemverKnownFixed = "pub_semver_known_fixed"

// SupplyChainVersionReasonCargoSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonCargoSemverAffectedRange = "cargo_semver_affected_range"

// SupplyChainVersionReasonComposerSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonComposerSemverAffectedRange = "composer_semver_affected_range"

// SupplyChainVersionReasonRPMExactAffected defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonRPMExactAffected = "rpm_exact_affected_version"

// SupplyChainReachability describes the evidence and confidence behind one
// finding's reachability enrichment. Impact confidence remains on the parent
// finding so callers cannot mistake reachability for affected/not-affected
// truth.
type SupplyChainReachability struct {
	State            SupplyChainReachabilityState
	Confidence       string
	Source           string
	Evidence         string
	Reason           string
	LanguageMaturity string
	MissingEvidence  []string
	// ScanLevel, ScanMode, ScannerVersion, and TraceCount are the
	// govulncheck scan provenance behind a Go verdict (#10028): which
	// scan depth and mode ran, which scanner release ran it, and how
	// many call traces it found. Other ecosystems leave them empty.
	ScanLevel      string
	ScanMode       string
	ScannerVersion string
	TraceCount     *int
}

// SupplyChainVersionReasonGoSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonGoSemverAffectedRange = "go_semver_affected_range"

// SupplyChainVersionReasonMavenRangeMatch defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonMavenRangeMatch = "maven_range_match"

// SupplyChainVersionReasonDPKGExactAffected defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonDPKGExactAffected = "dpkg_exact_affected_version"

// JsTSPackageAPIAmbiguousEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPIAmbiguousEvidence = "package_api_ambiguous"

// ParseAdvisoryInstant parses one advisory-source timestamp for recency
// ranking and advisory age. It accepts RFC 3339 (a Z or an offset) and, as a
// second shape, the unzoned ISO 8601 seconds-precision value NVD emits, read
// as UTC: NVD reports UTC and the CVE 5 schema states that an absent offset
// means GMT (#10741). An empty or unparseable value reports false, so the
// caller ranks it oldest and credits it no advisory age. A date-only value
// ("2026-05-20"), a space separator, and hour 24 stay unparseable.
//
// The reader is deliberately wider than the SQL newest-copy election for
// source "ghsa" (ghsa_newest_copy_sql.go), whose strict RFC 3339 pattern is
// parity-locked to the readiness window-descriptor pattern: GHSA, OSV, and
// Dependabot stamps always carry Z, so the second layout never fires for them.
// Only this reader widens; eshu-authored timestamps (suppressions, cursors,
// window descriptors, feed timestamps) keep their strict RFC 3339 parses.
func ParseAdvisoryInstant(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if instant, err := time.Parse(time.RFC3339, raw); err == nil {
		return instant, true
	}
	instant, err := time.ParseInLocation(advisoryUnzonedLayout, raw, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return instant, true
}

// SupplyChainVersionReasonRubyGemsKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonRubyGemsKnownFixed = "rubygems_known_fixed"

// JsTSPackageAPISCIPCallEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPISCIPCallEvidence = "package_api_scip_call"

// JsTSPackageAPIUnknownEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPIUnknownEvidence = "package_api_unknown"

// SupplyChainVersionReasonAPKExactAffected defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonAPKExactAffected = "apk_exact_affected_version"

// SupplyChainVersionReasonAPKExactKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonAPKExactKnownFixed = "apk_exact_known_fixed"

// SupplyChainImpactRemediation is the advisory-only safe-upgrade explanation
// the reducer attaches to one vulnerability impact finding. It captures the
// observed installed version, the source-reported vulnerable range, the first
// patched version Eshu can defend, every published fixed-version branch, the
// manifest range preserved from package consumption evidence, whether that
// manifest range admits the patched version, the direct/transitive
// designation, the parent package a caller would need to upgrade for
// transitive findings, the ecosystem the remediation was computed for, a
// stable machine-readable reason code, and a confidence label.
//
// Confidence is one of:
//
//   - "exact": every required input is present and unambiguous. The reason
//     fully describes the safe upgrade path.
//   - "partial": the remediation is actionable but at least one input is
//     ambiguous (transitive parent path, multiple patched branches,
//     malformed manifest range, etc.) so callers should review before acting.
//   - "unknown": the remediation cannot be computed yet (no patched version,
//     missing observed version, ecosystem not yet supported, etc.).
//
// The reducer never auto-applies remediation. Issue #595 keeps the path
// strictly advisory so callers can decide whether to open a pull request.
type SupplyChainImpactRemediation struct {
	// Ecosystem records the ecosystem the remediation was computed for.
	Ecosystem string
	// CurrentVersion is the installed version that produced the impact match.
	// Mirrors SupplyChainImpactFinding.ObservedVersion so the remediation
	// block stays self-contained when serialized through the API or MCP.
	CurrentVersion string
	// VulnerableRange is the source-reported affected range expression for
	// the advisory selected by reducer provenance.
	VulnerableRange string
	// FixedVersionSource records the advisory source that supplied the
	// selected FirstPatchedVersion.
	FixedVersionSource string
	// MatchReason preserves the reducer impact matcher reason separately
	// from the remediation reason so callers can distinguish why a package
	// matched from what upgrade action is safe.
	MatchReason string
	// FirstPatchedVersion is the lowest source-reported fixed version Eshu
	// can defend, preferring branches inside the observed major when one
	// exists. Blank when the advisory carries no fixed versions.
	FirstPatchedVersion string
	// PatchedVersionBranches lists every source-attributed fixed-version
	// branch so callers can see when an advisory published patches across
	// multiple majors or vendor branches.
	PatchedVersionBranches []FixedVersionBranch
	// ManifestRange is the original manifest/requested range preserved from
	// package consumption evidence (e.g. "^1.2.0", "~1.2.0", "1.2.3").
	ManifestRange string
	// ManifestAllowsFix is "allowed" when the manifest range admits the
	// FirstPatchedVersion, "blocked" when it does not, and "unknown" when
	// either the range or the fix is missing or unparseable. The reducer
	// uses ecosystem-specific range evaluation so a transitive finding
	// without a known parent manifest stays "unknown" rather than guessing.
	ManifestAllowsFix string
	// Direct mirrors SupplyChainImpactFinding.DirectDependency so the
	// remediation block can be consumed without re-reading the finding.
	Direct *bool
	// ParentPackage names the parent package the caller would need to
	// upgrade for a transitive finding. Blank for direct dependencies or
	// when the dependency chain does not name a parent.
	ParentPackage string
	// Confidence labels how much trust callers can place in the
	// recommendation: "exact", "partial", or "unknown".
	Confidence string
	// Reason is a stable machine-readable label describing the recommended
	// action; see BuildSupplyChainImpactRemediation for the enumerated set.
	Reason string
	// MissingEvidence enumerates structured reasons the remediation could
	// not be computed exactly so callers can surface remediable gaps
	// (missing observed version, missing manifest range, malformed range,
	// unsupported ecosystem, no patched version).
	MissingEvidence []string
}

// AdvisorySourceObservation is the bounded provenance row surfaced through
// the finding payload. It carries source identity, advisory identifier,
// update timestamp, and withdrawal timestamp so API/MCP callers can explain
// why one severity was selected over alternates without re-reading raw
// source facts.
type AdvisorySourceObservation struct {
	Source          string
	AdvisoryID      string
	SourceUpdatedAt string
	WithdrawnAt     string
	// Status and ReplacedBy repeat what the source reported, so a group that
	// only one source retracted still shows that rejection (#9695).
	Status     string
	ReplacedBy []string
}

// SupplyChainVersionReasonPyPIPep440AffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonPyPIPep440AffectedRange = "pypi_pep440_affected_range"

// SupplyChainVersionReasonSwiftSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonSwiftSemverKnownFixed = "swift_semver_known_fixed"

// JsTSPackageAPICallEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPICallEvidence = "package_api_call"

// JsTSPackageAPIImportEvidence defines a supply-chain domain constant in the finding package.
const JsTSPackageAPIImportEvidence = "package_api_import"

// SupplyChainReachabilityReachable defines a supply-chain domain constant in the finding package.
const

// SupplyChainReachabilityReachable means evidence proves the vulnerable
// package, image component, package import, or symbol is reachable for the
// scoped target.
SupplyChainReachabilityReachable SupplyChainReachabilityState = "reachable"

// SupplyChainReachabilityMissingEvidence defines a supply-chain domain constant in the finding package.
const

// SupplyChainReachabilityMissingEvidence means a supported analyzer could
// answer, but its evidence is missing from the current finding.
SupplyChainReachabilityMissingEvidence SupplyChainReachabilityState = "missing_evidence"

// SupplyChainVersionReasonNuGetSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonNuGetSemverAffectedRange = "nuget_semver_affected_range"

// SupplyChainReachabilityUnavailable defines a supply-chain domain constant in the finding package.
const

// SupplyChainReachabilityUnavailable means no implemented reachability
// analyzer exists for the ecosystem/target shape.
SupplyChainReachabilityUnavailable SupplyChainReachabilityState = "unavailable"

// SupplyChainVersionReasonHexSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonHexSemverAffectedRange = "hex_semver_affected_range"

// SupplyChainVersionReasonGoSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonGoSemverKnownFixed = "go_semver_known_fixed"

// SupplyChainVersionReasonSwiftSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonSwiftSemverAffectedRange = "swift_semver_affected_range"

// SupplyChainVersionReasonMavenKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonMavenKnownFixed = "maven_known_fixed"

// SupplyChainVersionReasonDPKGAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonDPKGAffectedRange = "dpkg_affected_range"

// SupplyChainVersionReasonNPMSemverAffectedRange defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonNPMSemverAffectedRange = "npm_semver_affected_range"

// SupplyChainVersionReasonCargoSemverKnownFixed defines a supply-chain domain constant in the finding package.
const SupplyChainVersionReasonCargoSemverKnownFixed = "cargo_semver_known_fixed"

// SupplyChainSuppressionState names the reducer decision for one finding
// after VEX, operator-policy, and provider-dismissal suppression facts have
// been evaluated against the finding's identity and evidence path.
type SupplyChainSuppressionState string

// repositoryIDFromReducerScope forwards to [payloadcore.RepositoryIDFromReducerScope].
func repositoryIDFromReducerScope(scopeID string) string {
	return payloadcore.RepositoryIDFromReducerScope(scopeID)
}

// SupplyChainReachabilityState is the stable cross-language reachability
// enrichment state attached to a vulnerability finding. The state is
// prioritization metadata; it never changes impact truth.
type SupplyChainReachabilityState string

// advisoryUnzonedLayout is the ISO 8601 seconds-precision shape with no zone
// designator that NVD API 2.0 reports for lastModified and published (for
// example "2026-08-11T19:33:44.513"). Go accepts an optional fractional second
// after the seconds field when parsing, so the millisecond and no-fraction
// forms both read under this one layout.
const advisoryUnzonedLayout = "2006-01-02T15:04:05"

// AdvisoryRetractionSource is one source observation that retracted.
type AdvisoryRetractionSource struct {
	Source      string
	AdvisoryID  string
	Code        string
	Status      string
	WithdrawnAt string
	ReplacedBy  []string
}
