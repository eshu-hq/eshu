// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// SbomVersionEvidenceConflicts checks independent versions before an SBOM
// attachment can contribute to a precise package-advisory decision.
func SbomVersionEvidenceConflicts(
	ecosystem string,
	component supplychainmodel.SBOMComponent,
	consumption supplychainmodel.PackageConsumption,
) bool {
	if !EquivalentSupplyChainVersions(ecosystem, component.PayloadVersion, component.PURLVersion) {
		return true
	}
	consumed := strings.TrimSpace(consumption.ObservedVersion)
	if consumed == "" {
		if exact, ok := ExactConsumptionDependencyVersion(ecosystem, consumption); ok {
			consumed = exact
		}
	}
	if consumed == "" || component.Version == "" {
		return false
	}
	return !EquivalentSupplyChainVersions(ecosystem, consumed, component.Version)
}

// EquivalentSupplyChainVersions executes supply-chain reducer logic in the version package.
func EquivalentSupplyChainVersions(ecosystem, left, right string) bool {
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	if left == "" || right == "" || left == right {
		return true
	}
	var compare func(string, string) (int, bool)
	switch NormalizedSupplyChainVersionEcosystem(ecosystem) {
	case "npm", "gomod", "cargo", "hex", "pub", "swift", "composer":
		compare = CompareOSVSemver
	case "nuget":
		compare = compareNuGetVersion
	case "pypi":
		compare = comparePyPIVersion
	case "maven":
		compare = CompareMavenVersion
	case "rubygems":
		compare = CompareRubyGemsVersion
	}
	if compare == nil {
		return false
	}
	ordering, valid := compare(left, right)
	return valid && ordering == 0
}

// ConsumptionProvesObservedVersion prevents a range-only manifest from
// borrowing an exact installed version supplied by an attached SBOM.
func ConsumptionProvesObservedVersion(
	ecosystem, observed string,
	consumption supplychainmodel.PackageConsumption,
) bool {
	consumed := strings.TrimSpace(consumption.ObservedVersion)
	if consumed == "" {
		var ok bool
		consumed, ok = ExactConsumptionDependencyVersion(ecosystem, consumption)
		if !ok {
			return false
		}
	}
	return EquivalentSupplyChainVersions(ecosystem, consumed, observed)
}
