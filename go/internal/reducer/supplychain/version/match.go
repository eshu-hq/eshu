// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// SupplyChainVersionReasonRangeOnlyManifest defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonRangeOnlyManifest = "range_only_manifest"

// SupplyChainVersionReasonUnsupportedEcosystem defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonUnsupportedEcosystem = "unsupported_ecosystem"

// SupplyChainVersionReasonMalformedRange defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonMalformedRange = "malformed_advisory_range"

// SupplyChainVersionReasonMalformedInstalled defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonMalformedInstalled = "installed_version_malformed"

// SupplyChainVersionReasonNoAffectedMatch defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonNoAffectedMatch = "version_not_in_advisory_range"

// SupplyChainVersionReasonMissingInstalled defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonMissingInstalled = "installed_version_missing"

// SupplyChainVersionReasonSBOMVersionConflict defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonSBOMVersionConflict = "sbom_component_version_conflict"

const supplyChainMissingUnsupportedMatcher = "ecosystem version matcher unsupported"

// SupplyChainMissingMalformedRange defines a supply-chain domain constant in the version package.
const SupplyChainMissingMalformedRange = "advisory version range malformed"

// SupplyChainMissingMalformedInstalled defines a supply-chain domain constant in the version package.
const SupplyChainMissingMalformedInstalled = "installed package version malformed"

// SupplyChainMissingInstalledVersion defines a supply-chain domain constant in the version package.
const SupplyChainMissingInstalledVersion = "installed package version missing"

// SupplyChainMissingSBOMVersionConflict defines a supply-chain domain constant in the version package.
const SupplyChainMissingSBOMVersionConflict = "sbom component version evidence conflicts"

// SupplyChainMissingUnsupportedMatcherForVendor qualifies the unsupported
// matcher token with the closed vendor label whose matcher is missing
// (#10034 item 4). The label is the one the representative outcome counts
// under, so the finding and the counter agree.
func SupplyChainMissingUnsupportedMatcherForVendor(vendor string) string {
	return supplyChainMissingUnsupportedMatcher + " for " + vendor
}

// SupplyChainVersionMatchDecision defines a supply-chain domain type in the version package.
type SupplyChainVersionMatchDecision struct {
	Status              finding.SupplyChainImpactStatus
	Confidence          string
	RuntimeReachability string
	Reason              string
	MissingEvidence     []string
	FailClosed          bool
}

// EvaluateSupplyChainVersionMatch executes supply-chain reducer logic in the version package.
func EvaluateSupplyChainVersionMatch(
	ecosystem string,
	observed string,
	requestedRange string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	return EvaluateSupplyChainVersionMatchForRow(ecosystem, observed, requestedRange, fixedVersion, pkgs, "")
}

// evaluateSupplyChainVersionMatchForRow and the OS version-family derivation
// live in version_family.go (split out to keep this file under the repo's
// 500-line cap).

// NormalizedSupplyChainVersionEcosystem executes supply-chain reducer logic in the version package.
func NormalizedSupplyChainVersionEcosystem(ecosystem string) string {
	return string(packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(ecosystem)))
}

// evaluateNPMSemverMatch matches an npm observed version against an
// advisory's affected packages. Beyond the scalar fixed version it derives a
// per-release-line known-fixed verdict from the typed range events (#9854).
func evaluateNPMSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	return EvaluateSemverFamilyMatch(observed, fixedVersion, pkgs, true)
}

// evaluateScalarSemverMatch is the npm semver match without the per-line
// known-fixed branch. Cargo, Hex, Swift, and Pub share the npm code shape but
// have not proven the multi-line defect, so they keep the scalar-only answer.
func evaluateScalarSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	return EvaluateSemverFamilyMatch(observed, fixedVersion, pkgs, false)
}

// EvaluateSemverFamilyMatch executes supply-chain reducer logic in the version package.
func EvaluateSemverFamilyMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
	perLineKnownFixed bool,
) SupplyChainVersionMatchDecision {
	if !validSupplyChainSemver(observed) {
		return malformedInstalledVersionDecision()
	}
	if affected, malformed := npmAffectedByAnyPackage(observed, pkgs); affected {
		return affectedVersionDecision(finding.SupplyChainVersionReasonNPMSemverAffectedRange)
	} else if malformed {
		return malformedVersionDecision()
	}
	if fixedVersion != "" {
		fixed, valid := semverAtLeast(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if fixed {
			return knownFixedDecision(finding.SupplyChainVersionReasonNPMSemverKnownFixed)
		}
	}
	if perLineKnownFixed {
		line := npmLineFixFor(observed, pkgs)
		if line.malformed {
			return malformedVersionDecision()
		}
		if line.knownFixed() {
			return knownFixedDecision(finding.SupplyChainVersionReasonNPMSemverKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func npmAffectedByAnyPackage(observed string, pkgs []supplychainmodel.AffectedPackage) (bool, bool) {
	malformed := false
	for _, pkg := range pkgs {
		if affected, valid := npmAffectedByPackage(observed, pkg); affected {
			return true, false
		} else if !valid {
			malformed = true
		}
	}
	return false, malformed
}

func npmAffectedByPackage(observed string, pkg supplychainmodel.AffectedPackage) (bool, bool) {
	valid := true
	for _, candidate := range pkg.AffectedVersions {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if equal, ok := semverEqual(observed, candidate); ok && equal {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	for _, affectedRange := range pkg.AffectedRanges {
		if !strings.EqualFold(affectedRange.Kind, "SEMVER") {
			continue
		}
		if affected, ok := SemverRangeContainsDecision(affectedRange, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	if raw := strings.TrimSpace(pkg.AffectedRangeRaw); raw != "" {
		if affected, ok := ComparatorRangeContains(raw, observed, CompareOSVSemver); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	return false, valid
}

// EvaluateNuGetSemverMatch executes supply-chain reducer logic in the version package.
func EvaluateNuGetSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	if !validNuGetVersion(observed) {
		return malformedInstalledVersionDecision()
	}
	if affected, malformed := nugetAffectedByAnyPackage(observed, pkgs); affected {
		return affectedVersionDecision(finding.SupplyChainVersionReasonNuGetSemverAffectedRange)
	} else if malformed {
		return malformedVersionDecision()
	}
	if fixedVersion != "" {
		cmp, valid := compareNuGetVersion(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if cmp >= 0 {
			return knownFixedDecision(finding.SupplyChainVersionReasonNuGetSemverKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func nugetAffectedByAnyPackage(observed string, pkgs []supplychainmodel.AffectedPackage) (bool, bool) {
	malformed := false
	for _, pkg := range pkgs {
		if affected, valid := NugetAffectedByPackage(observed, pkg); affected {
			return true, false
		} else if !valid {
			malformed = true
		}
	}
	return false, malformed
}

// NugetAffectedByPackage executes supply-chain reducer logic in the version package.
func NugetAffectedByPackage(observed string, pkg supplychainmodel.AffectedPackage) (bool, bool) {
	valid := true
	for _, candidate := range pkg.AffectedVersions {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if cmp, ok := compareNuGetVersion(observed, candidate); ok && cmp == 0 {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	for _, affectedRange := range pkg.AffectedRanges {
		if !strings.EqualFold(affectedRange.Kind, "SEMVER") {
			continue
		}
		if affected, ok := nugetSemverRangeContainsDecision(affectedRange, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	if raw := strings.TrimSpace(pkg.AffectedRangeRaw); raw != "" {
		if affected, ok := nugetAffectedRangeRawContains(raw, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	return false, valid
}

func evaluateCargoSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	decision := evaluateScalarSemverMatch(observed, fixedVersion, pkgs)
	switch decision.Reason {
	case finding.SupplyChainVersionReasonNPMSemverAffectedRange:
		decision.Reason = finding.SupplyChainVersionReasonCargoSemverAffectedRange
	case finding.SupplyChainVersionReasonNPMSemverKnownFixed:
		decision.Reason = finding.SupplyChainVersionReasonCargoSemverKnownFixed
	}
	return decision
}

// EvaluateGoSemverMatch executes supply-chain reducer logic in the version package.
func EvaluateGoSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	if !validSupplyChainSemver(observed) {
		return malformedInstalledVersionDecision()
	}
	if affected, malformed := goModuleAffectedByAnyPackage(observed, pkgs); affected {
		return affectedVersionDecision(finding.SupplyChainVersionReasonGoSemverAffectedRange)
	} else if malformed {
		return malformedVersionDecision()
	}
	if fixedVersion != "" {
		cmp, valid := CompareOSVSemver(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if cmp >= 0 {
			return knownFixedDecision(finding.SupplyChainVersionReasonGoSemverKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func evaluateHexSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	decision := evaluateScalarSemverMatch(observed, fixedVersion, pkgs)
	switch decision.Reason {
	case finding.SupplyChainVersionReasonNPMSemverAffectedRange:
		decision.Reason = finding.SupplyChainVersionReasonHexSemverAffectedRange
	case finding.SupplyChainVersionReasonNPMSemverKnownFixed:
		decision.Reason = finding.SupplyChainVersionReasonHexSemverKnownFixed
	}
	return decision
}

func evaluateSwiftSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	decision := evaluateScalarSemverMatch(observed, fixedVersion, pkgs)
	switch decision.Reason {
	case finding.SupplyChainVersionReasonNPMSemverAffectedRange:
		decision.Reason = finding.SupplyChainVersionReasonSwiftSemverAffectedRange
	case finding.SupplyChainVersionReasonNPMSemverKnownFixed:
		decision.Reason = finding.SupplyChainVersionReasonSwiftSemverKnownFixed
	}
	return decision
}

func evaluatePubSemverMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	decision := evaluateScalarSemverMatch(observed, fixedVersion, pkgs)
	switch decision.Reason {
	case finding.SupplyChainVersionReasonNPMSemverAffectedRange:
		decision.Reason = finding.SupplyChainVersionReasonPubSemverAffectedRange
	case finding.SupplyChainVersionReasonNPMSemverKnownFixed:
		decision.Reason = finding.SupplyChainVersionReasonPubSemverKnownFixed
	}
	return decision
}

func evaluateMavenVersionMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	if !validMavenVersion(observed) {
		return malformedInstalledVersionDecision()
	}
	if affected, malformed := mavenAffectedByAnyPackage(observed, pkgs); affected {
		return affectedVersionDecision(finding.SupplyChainVersionReasonMavenRangeMatch)
	} else if malformed {
		return malformedVersionDecision()
	}
	if fixedVersion != "" {
		cmp, valid := CompareMavenVersion(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if cmp >= 0 {
			return knownFixedDecision(finding.SupplyChainVersionReasonMavenKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func mavenAffectedByAnyPackage(observed string, pkgs []supplychainmodel.AffectedPackage) (bool, bool) {
	malformed := false
	for _, pkg := range pkgs {
		if affected, valid := mavenAffectedByPackage(observed, pkg); affected {
			return true, false
		} else if !valid {
			malformed = true
		}
	}
	return false, malformed
}

func mavenAffectedByPackage(observed string, pkg supplychainmodel.AffectedPackage) (bool, bool) {
	valid := true
	for _, candidate := range pkg.AffectedVersions {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if cmp, ok := CompareMavenVersion(observed, candidate); ok && cmp == 0 {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	if raw := strings.TrimSpace(pkg.AffectedRangeRaw); raw != "" {
		if affected, ok := mavenRangeContains(raw, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	return false, valid
}

func semverEqual(left string, right string) (bool, bool) {
	cmp, ok := CompareOSVSemver(left, right)
	return cmp == 0, ok
}

func validSupplyChainSemver(raw string) bool {
	_, ok := normalizeOSVSemver(raw)
	return ok
}
