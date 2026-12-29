// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

func osRemediationMissingEvidence(finding scfinding.SupplyChainImpactFinding) []string {
	var missing []string
	family := osRemediationFamilyForFinding(finding)
	if !osRemediationMatchReasonSupported(family, finding.MatchReason) {
		missing = append(missing, SupplyChainRemediationMissingVersionOrdering)
	}
	if strings.TrimSpace(finding.FixedVersion) != "" &&
		!OsRemediationSourceSupported(family, finding.FixedVersionSource) {
		missing = append(missing, SupplyChainRemediationMissingAdvisoryProvenance)
	}
	for _, branch := range finding.FixedVersionBranches {
		if strings.TrimSpace(branch.Version) == "" {
			continue
		}
		if !OsRemediationSourceSupported(family, branch.Source) {
			missing = append(missing, SupplyChainRemediationMissingAdvisoryProvenance)
		}
	}
	return missing
}

func osRemediationMatchReasonSupported(family string, matchReason string) bool {
	switch family {
	case "rpm":
		return matchReason == scfinding.SupplyChainVersionReasonRPMExactAffected ||
			matchReason == scfinding.SupplyChainVersionReasonRPMKnownFixed
	case "dpkg":
		return matchReason == scfinding.SupplyChainVersionReasonDPKGExactAffected ||
			matchReason == scfinding.SupplyChainVersionReasonDPKGExactKnownFixed ||
			matchReason == scfinding.SupplyChainVersionReasonDPKGAffectedRange ||
			matchReason == SupplyChainVersionReasonDPKGKnownFixed
	case "apk":
		return matchReason == scfinding.SupplyChainVersionReasonAPKExactAffected ||
			matchReason == scfinding.SupplyChainVersionReasonAPKExactKnownFixed ||
			matchReason == scfinding.SupplyChainVersionReasonAPKAffectedRange ||
			matchReason == SupplyChainVersionReasonAPKKnownFixed
	default:
		return false
	}
}

// OsRemediationSourceSupported executes supply-chain reducer logic in the version package.
func OsRemediationSourceSupported(family string, source string) bool {
	source = packageidentity.LowerASCII(strings.TrimSpace(source))
	switch family {
	case "rpm":
		switch source {
		case "redhat", "fedora", "centos", "rocky", "alma", "amazon", "amazonlinux":
			return true
		default:
			return false
		}
	case "dpkg":
		switch source {
		case "debian", "ubuntu":
			return true
		default:
			return false
		}
	case "apk":
		return source == "alpine"
	default:
		return false
	}
}

func osRemediationFamilyForFinding(finding scfinding.SupplyChainImpactFinding) string {
	if family := OsRemediationFamily(finding.Ecosystem); family != "" {
		return family
	}
	switch strings.TrimSpace(finding.MatchReason) {
	case scfinding.SupplyChainVersionReasonRPMExactAffected, scfinding.SupplyChainVersionReasonRPMKnownFixed:
		return "rpm"
	case scfinding.SupplyChainVersionReasonDPKGExactAffected, scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
		scfinding.SupplyChainVersionReasonDPKGAffectedRange, SupplyChainVersionReasonDPKGKnownFixed:
		return "dpkg"
	case scfinding.SupplyChainVersionReasonAPKExactAffected, scfinding.SupplyChainVersionReasonAPKExactKnownFixed,
		scfinding.SupplyChainVersionReasonAPKAffectedRange, SupplyChainVersionReasonAPKKnownFixed:
		return "apk"
	default:
		return OsRemediationFamilyFromSource(finding.FixedVersionSource)
	}
}

// OsRemediationFamilyFromSource executes supply-chain reducer logic in the version package.
func OsRemediationFamilyFromSource(source string) string {
	switch packageidentity.LowerASCII(strings.TrimSpace(source)) {
	case "redhat", "fedora", "centos", "rocky", "alma", "amazon", "amazonlinux":
		return "rpm"
	case "debian", "ubuntu":
		return "dpkg"
	case "alpine":
		return "apk"
	default:
		return ""
	}
}

// OsRemediationFamily executes supply-chain reducer logic in the version package.
func OsRemediationFamily(ecosystem string) string {
	switch packageidentity.LowerASCII(strings.TrimSpace(ecosystem)) {
	case "redhat", "fedora", "centos", "rocky", "alma", "amazon", "amazonlinux", "rpm":
		return "rpm"
	case "debian", "ubuntu", "deb", "dpkg":
		return "dpkg"
	case "alpine", "apk":
		return "apk"
	default:
		return ""
	}
}
