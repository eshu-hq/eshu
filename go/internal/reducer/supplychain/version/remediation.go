// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"slices"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainRemediationReasonDirectUpgradeAllowed defines a supply-chain domain constant in the version package.
const

// Remediation reason codes. The set is closed; new codes require explicit
// docs + API/MCP description updates.

SupplyChainRemediationReasonDirectUpgradeAllowed = "direct_upgrade_allowed"

// SupplyChainRemediationReasonDirectRangeBlocked defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonDirectRangeBlocked = "direct_range_blocked"

// SupplyChainRemediationReasonTransitiveParentUpgrade defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonTransitiveParentUpgrade = "transitive_parent_upgrade_required"

// SupplyChainRemediationReasonAlreadyFixed defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonAlreadyFixed = "already_fixed"

// SupplyChainRemediationReasonNoPatchedVersion defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonNoPatchedVersion = "no_patched_version"

// SupplyChainRemediationReasonMultiplePatchedBranches defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonMultiplePatchedBranches = "multiple_patched_branches"

// SupplyChainRemediationReasonPackageManagerUnsupported defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonPackageManagerUnsupported = "package_manager_unsupported"

// SupplyChainRemediationReasonManifestRangeMalformed defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonManifestRangeMalformed = "manifest_range_malformed"

// SupplyChainRemediationReasonManifestRangeMissing defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonManifestRangeMissing = "manifest_range_missing"

// SupplyChainRemediationReasonInstalledVersionMissing defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonInstalledVersionMissing = "installed_version_missing"

// SupplyChainRemediationReasonInstalledVersionMalformed defines a supply-chain domain constant in the version package.
const SupplyChainRemediationReasonInstalledVersionMalformed = "installed_version_malformed"

// SupplyChainRemediationConfidenceExact defines a supply-chain domain constant in the version package.
const

// Remediation confidence labels.

SupplyChainRemediationConfidenceExact = "exact"

// SupplyChainRemediationConfidencePartial defines a supply-chain domain constant in the version package.
const SupplyChainRemediationConfidencePartial = "partial"

// SupplyChainRemediationConfidenceUnknown defines a supply-chain domain constant in the version package.
const SupplyChainRemediationConfidenceUnknown = "unknown"

// SupplyChainRemediationManifestAllowed defines a supply-chain domain constant in the version package.
const

// Remediation manifest-allows-fix labels.

SupplyChainRemediationManifestAllowed = "allowed"

// SupplyChainRemediationManifestBlocked defines a supply-chain domain constant in the version package.
const SupplyChainRemediationManifestBlocked = "blocked"

// SupplyChainRemediationManifestUnknown defines a supply-chain domain constant in the version package.
const SupplyChainRemediationManifestUnknown = "unknown"

// SupplyChainRemediationMissingFixedVersion defines a supply-chain domain constant in the version package.
const

// Remediation missing-evidence labels surfaced inside the remediation block.

SupplyChainRemediationMissingFixedVersion = "fixed_version_missing"

// SupplyChainRemediationMissingObservedVersion defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingObservedVersion = "observed_version_missing"

// SupplyChainRemediationMissingManifestRange defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingManifestRange = "manifest_range_missing"

// SupplyChainRemediationMissingManifestRangeMalformed defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingManifestRangeMalformed = "manifest_range_malformed"

// SupplyChainRemediationMissingInstalledVersionMalformed defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingInstalledVersionMalformed = "installed_version_malformed"

// SupplyChainRemediationMissingEcosystemUnsupported defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingEcosystemUnsupported = "ecosystem_remediation_unsupported"

// SupplyChainRemediationMissingAdvisoryProvenance defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingAdvisoryProvenance = "advisory_provenance_missing"

// SupplyChainRemediationMissingFixedBranchAmbiguous defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingFixedBranchAmbiguous = "fixed_version_branch_ambiguous"

// SupplyChainRemediationMissingVersionOrdering defines a supply-chain domain constant in the version package.
const SupplyChainRemediationMissingVersionOrdering = "version_ordering_unsupported"

// BuildSupplyChainImpactRemediation computes the advisory-only safe-upgrade
// explanation for one impact finding using the inputs the reducer already
// owns: ecosystem, observed version, requested (manifest) range, advisory
// fixed version, source-attributed fixed-version branches, and the
// dependency chain. The function never mutates the finding.
//
// Ecosystems without a proven remediation matcher return a remediation row
// with reason="package_manager_unsupported" and confidence="unknown" so the
// API and MCP surfaces stay explicit about the gap.
func BuildSupplyChainImpactRemediation(finding scfinding.SupplyChainImpactFinding) scfinding.SupplyChainImpactRemediation {
	ecosystem := strings.TrimSpace(finding.Ecosystem)
	remediation := scfinding.SupplyChainImpactRemediation{
		Ecosystem:              ecosystem,
		CurrentVersion:         strings.TrimSpace(finding.ObservedVersion),
		VulnerableRange:        strings.TrimSpace(finding.VulnerableRange),
		FixedVersionSource:     strings.TrimSpace(finding.FixedVersionSource),
		MatchReason:            strings.TrimSpace(finding.MatchReason),
		ManifestRange:          strings.TrimSpace(finding.RequestedRange),
		ManifestAllowsFix:      SupplyChainRemediationManifestUnknown,
		Direct:                 cloneBool(finding.DirectDependency),
		ParentPackage:          parentPackageFromChain(finding.DependencyPath),
		PatchedVersionBranches: cloneFixedVersionBranches(finding.FixedVersionBranches),
		Confidence:             SupplyChainRemediationConfidenceUnknown,
	}

	ops, supported := remediationOperationsForFinding(finding)
	if !supported {
		remediation.Reason = SupplyChainRemediationReasonPackageManagerUnsupported
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingEcosystemUnsupported)
		return finalizeRemediation(remediation)
	}
	if ops.osPackage {
		if remediation.CurrentVersion == "" {
			remediation.Reason = SupplyChainRemediationReasonInstalledVersionMissing
			remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingObservedVersion)
			return finalizeRemediation(remediation)
		}
		if missing := osRemediationMissingEvidence(finding); len(missing) > 0 {
			remediation.Reason = SupplyChainRemediationReasonPackageManagerUnsupported
			remediation.FirstPatchedVersion = ""
			remediation.MissingEvidence = append(remediation.MissingEvidence, missing...)
			return finalizeRemediation(remediation)
		}
	}

	// A malformed observed version is a first-class remediation outcome.
	// Without a parseable installed version, comparator decisions and
	// branch-selection logic both lose their anchor, so the reducer
	// refuses to commit to an upgrade path.
	if remediation.CurrentVersion != "" && !ops.valid(remediation.CurrentVersion) {
		remediation.Reason = SupplyChainRemediationReasonInstalledVersionMalformed
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingInstalledVersionMalformed)
		patched, branchCount, _ := selectFirstPatchedVersion(
			"",
			finding.FixedVersion,
			finding.FixedVersionBranches,
			ops,
		)
		if branchCount == 1 {
			remediation.FirstPatchedVersion = patched
		}
		return finalizeRemediation(remediation)
	}

	patched, branchCount, _ := selectFirstPatchedVersion(
		remediation.CurrentVersion,
		finding.FixedVersion,
		finding.FixedVersionBranches,
		ops,
	)
	remediation.FirstPatchedVersion = patched
	remediation.FixedVersionSource = fixedVersionSourceForPatch(
		patched,
		finding.FixedVersion,
		finding.FixedVersionSource,
		finding.FixedVersionBranches,
	)

	if patched == "" {
		remediation.Reason = SupplyChainRemediationReasonNoPatchedVersion
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingFixedVersion)
		return finalizeRemediation(remediation)
	}
	// Release filtering and multi-branch ambiguity blanking run before the
	// already-fixed shortcut (#9806, ruling Q2.10): the fact-to-finding
	// boundary already narrowed the branches to the host's release line, and
	// several host-line branches naming different fixes must blank the answer
	// instead of presenting one branch's fix as already fixed.
	if ops.osPackage && branchCount > 1 {
		remediation.Reason = SupplyChainRemediationReasonPackageManagerUnsupported
		remediation.Confidence = SupplyChainRemediationConfidenceUnknown
		remediation.FirstPatchedVersion = ""
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingFixedBranchAmbiguous)
		return finalizeRemediation(remediation)
	}
	if finding.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed {
		remediation.Reason = SupplyChainRemediationReasonAlreadyFixed
		remediation.Confidence = SupplyChainRemediationConfidenceExact
		return finalizeRemediation(remediation)
	}

	// Missing installed version is fatal only when the advisory publishes
	// more than one fixed-version branch. Without an installed version,
	// Eshu cannot anchor the branch selector by major, so the recommended
	// upgrade could be a downgrade or unnecessary cross-major bump.
	// Single-branch advisories stay actionable because there is only one
	// fix to choose from.
	if remediation.CurrentVersion == "" && branchCount > 1 {
		remediation.Reason = SupplyChainRemediationReasonInstalledVersionMissing
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingObservedVersion)
		// Blank the selected branch — Eshu cannot defend the choice.
		remediation.FirstPatchedVersion = ""
		return finalizeRemediation(remediation)
	}

	allowance := SupplyChainRemediationManifestUnknown
	if ops.manifestRequired {
		var allowanceMissing string
		allowance, allowanceMissing = ops.manifestAllowsFix(remediation.ManifestRange, patched)
		remediation.ManifestAllowsFix = allowance
		if allowanceMissing != "" {
			remediation.MissingEvidence = append(remediation.MissingEvidence, allowanceMissing)
		}
	}
	if remediation.CurrentVersion == "" {
		// Single-branch case where Eshu still recommends the patched
		// version. Record the missing observed version so callers see
		// the soft signal without changing the recommendation.
		remediation.MissingEvidence = append(remediation.MissingEvidence, SupplyChainRemediationMissingObservedVersion)
	}

	direct := finding.DirectDependency != nil && *finding.DirectDependency
	switch {
	case finding.DirectDependency != nil && !direct:
		remediation.Reason = SupplyChainRemediationReasonTransitiveParentUpgrade
		remediation.Confidence = SupplyChainRemediationConfidencePartial
		// The user does not own the parent's manifest range, so the
		// admission decision stays unknown even when we can read the
		// affected package's range.
		remediation.ManifestAllowsFix = SupplyChainRemediationManifestUnknown
	case branchCount > 1:
		remediation.Reason = SupplyChainRemediationReasonMultiplePatchedBranches
		remediation.Confidence = SupplyChainRemediationConfidencePartial
	case !ops.manifestRequired:
		remediation.Reason = SupplyChainRemediationReasonDirectUpgradeAllowed
		remediation.Confidence = SupplyChainRemediationConfidenceExact
	case allowance == SupplyChainRemediationManifestAllowed:
		remediation.Reason = SupplyChainRemediationReasonDirectUpgradeAllowed
		remediation.Confidence = SupplyChainRemediationConfidenceExact
	case allowance == SupplyChainRemediationManifestBlocked:
		remediation.Reason = SupplyChainRemediationReasonDirectRangeBlocked
		remediation.Confidence = SupplyChainRemediationConfidenceExact
	case remediation.ManifestRange == "":
		remediation.Reason = SupplyChainRemediationReasonManifestRangeMissing
		remediation.Confidence = SupplyChainRemediationConfidencePartial
	default:
		remediation.Reason = SupplyChainRemediationReasonManifestRangeMalformed
		remediation.Confidence = SupplyChainRemediationConfidencePartial
	}

	return finalizeRemediation(remediation)
}

func finalizeRemediation(remediation scfinding.SupplyChainImpactRemediation) scfinding.SupplyChainImpactRemediation {
	remediation.MissingEvidence = payloadcore.UniqueSortedStrings(remediation.MissingEvidence)
	return remediation
}

// RemediationVersionOperations defines a supply-chain domain type in the version package.
type RemediationVersionOperations struct {
	valid             func(string) bool
	compare           VersionCompareFunc
	major             func(string) (int, bool)
	manifestAllowsFix func(string, string) (string, string)
	manifestRequired  bool
	osPackage         bool
}

// RemediationEcosystemOperations executes supply-chain reducer logic in the version package.
func RemediationEcosystemOperations(ecosystem string) (RemediationVersionOperations, bool) {
	normalized := packageidentity.LowerASCII(string(packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(ecosystem))))
	switch normalized {
	case string(packageidentity.EcosystemNPM):
		return semverRemediationOperations(evaluateNPMManifestAllowsFix), true
	case string(packageidentity.EcosystemCargo):
		return semverRemediationOperations(evaluateCargoManifestAllowsFix), true
	case string(packageidentity.EcosystemGoModule):
		return semverRemediationOperations(evaluateGoModuleManifestAllowsFix), true
	case string(packageidentity.EcosystemPyPI):
		return RemediationVersionOperations{
			valid:             validPyPIVersion,
			compare:           comparePyPIVersion,
			major:             pypiVersionMajor,
			manifestAllowsFix: evaluatePyPIManifestAllowsFix,
			manifestRequired:  true,
		}, true
	case string(packageidentity.EcosystemMaven):
		return RemediationVersionOperations{
			valid:             validMavenVersion,
			compare:           CompareMavenVersion,
			major:             mavenVersionMajor,
			manifestAllowsFix: evaluateMavenManifestAllowsFix,
			manifestRequired:  true,
		}, true
	case string(packageidentity.EcosystemNuGet):
		return RemediationVersionOperations{
			valid:             validNuGetVersion,
			compare:           compareNuGetVersion,
			major:             nugetVersionMajor,
			manifestAllowsFix: evaluateNuGetManifestAllowsFix,
			manifestRequired:  true,
		}, true
	case string(packageidentity.EcosystemComposer):
		return RemediationVersionOperations{
			valid:             validComposerVersion,
			compare:           compareComposerVersion,
			major:             composerVersionMajor,
			manifestAllowsFix: evaluateComposerManifestAllowsFix,
			manifestRequired:  true,
		}, true
	case string(packageidentity.EcosystemRubyGems):
		return RemediationVersionOperations{
			valid:             validRubyGemsVersion,
			compare:           CompareRubyGemsVersion,
			major:             rubyGemsVersionMajor,
			manifestAllowsFix: evaluateRubyGemsManifestAllowsFix,
			manifestRequired:  true,
		}, true
	default:
		switch packageidentity.LowerASCII(strings.TrimSpace(ecosystem)) {
		case "redhat", "fedora", "centos", "rocky", "alma", "amazon", "amazonlinux", "rpm":
			return RemediationVersionOperations{
				valid:            validRPMEVR,
				compare:          CompareRPMEVR,
				manifestRequired: false,
				osPackage:        true,
			}, true
		case "debian", "ubuntu", "deb", "dpkg":
			return RemediationVersionOperations{
				valid:            validDPKGVersion,
				compare:          CompareDPKGVersion,
				manifestRequired: false,
				osPackage:        true,
			}, true
		case "alpine", "apk":
			return RemediationVersionOperations{
				valid:            validAPKVersion,
				compare:          CompareAPKVersion,
				manifestRequired: false,
				osPackage:        true,
			}, true
		default:
			return RemediationVersionOperations{}, false
		}
	}
}

func remediationOperationsForFinding(finding scfinding.SupplyChainImpactFinding) (RemediationVersionOperations, bool) {
	if ops, supported := RemediationEcosystemOperations(finding.Ecosystem); supported {
		return ops, true
	}
	if packageidentity.LowerASCII(strings.TrimSpace(finding.Ecosystem)) != string(packageidentity.EcosystemOS) {
		return RemediationVersionOperations{}, false
	}
	switch osRemediationFamilyForFinding(finding) {
	case "rpm":
		return RemediationVersionOperations{
			valid:            validRPMEVR,
			compare:          CompareRPMEVR,
			manifestRequired: false,
			osPackage:        true,
		}, true
	case "dpkg":
		return RemediationVersionOperations{
			valid:            validDPKGVersion,
			compare:          CompareDPKGVersion,
			manifestRequired: false,
			osPackage:        true,
		}, true
	case "apk":
		return RemediationVersionOperations{
			valid:            validAPKVersion,
			compare:          CompareAPKVersion,
			manifestRequired: false,
			osPackage:        true,
		}, true
	default:
		return RemediationVersionOperations{}, false
	}
}

func semverRemediationOperations(
	manifestAllowsFix func(string, string) (string, string),
) RemediationVersionOperations {
	return RemediationVersionOperations{
		valid:             validSupplyChainSemver,
		compare:           CompareOSVSemver,
		major:             semverMajor,
		manifestAllowsFix: manifestAllowsFix,
		manifestRequired:  true,
	}
}

func parentPackageFromChain(path []string) string {
	if len(path) < 2 {
		return ""
	}
	return strings.TrimSpace(path[len(path)-2])
}

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneFixedVersionBranches(values []scfinding.FixedVersionBranch) []scfinding.FixedVersionBranch {
	if len(values) == 0 {
		return nil
	}
	return slices.Clone(values)
}

func fixedVersionSourceForPatch(
	patched string,
	primaryFixed string,
	primarySource string,
	branches []scfinding.FixedVersionBranch,
) string {
	patched = strings.TrimSpace(patched)
	if patched == "" {
		return strings.TrimSpace(primarySource)
	}
	if patched == strings.TrimSpace(primaryFixed) && strings.TrimSpace(primarySource) != "" {
		return strings.TrimSpace(primarySource)
	}
	for _, branch := range branches {
		if strings.TrimSpace(branch.Version) == patched && strings.TrimSpace(branch.Source) != "" {
			return strings.TrimSpace(branch.Source)
		}
	}
	return strings.TrimSpace(primarySource)
}
