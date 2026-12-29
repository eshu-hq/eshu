// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func evaluateRubyGemsVersionMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	if !validRubyGemsVersion(observed) {
		return malformedInstalledVersionDecision()
	}
	if affected, malformed := rubyGemsAffectedByAnyPackage(observed, pkgs); affected {
		return affectedVersionDecision(finding.SupplyChainVersionReasonRubyGemsAffectedRange)
	} else if malformed {
		return malformedVersionDecision()
	}
	if fixedVersion != "" {
		cmp, valid := CompareRubyGemsVersion(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if cmp >= 0 {
			return knownFixedDecision(finding.SupplyChainVersionReasonRubyGemsKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func rubyGemsAffectedByAnyPackage(observed string, pkgs []supplychainmodel.AffectedPackage) (bool, bool) {
	malformed := false
	for _, pkg := range pkgs {
		if affected, valid := RubyGemsAffectedByPackage(observed, pkg); affected {
			return true, false
		} else if !valid {
			malformed = true
		}
	}
	return false, malformed
}

// RubyGemsAffectedByPackage executes supply-chain reducer logic in the version package.
func RubyGemsAffectedByPackage(observed string, pkg supplychainmodel.AffectedPackage) (bool, bool) {
	valid := true
	for _, candidate := range pkg.AffectedVersions {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if cmp, ok := CompareRubyGemsVersion(observed, candidate); ok && cmp == 0 {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	for _, affectedRange := range pkg.AffectedRanges {
		if !RubyGemsAffectedRangeKind(affectedRange.Kind) {
			continue
		}
		if affected, ok := rubyGemsRangeContainsDecision(affectedRange, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	if raw := strings.TrimSpace(pkg.AffectedRangeRaw); raw != "" {
		if affected, ok := RubyGemsRequirementContains(raw, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	return false, valid
}

// RubyGemsAffectedRangeKind executes supply-chain reducer logic in the version package.
func RubyGemsAffectedRangeKind(kind string) bool {
	return strings.EqualFold(kind, "SEMVER") || strings.EqualFold(kind, "ECOSYSTEM")
}
