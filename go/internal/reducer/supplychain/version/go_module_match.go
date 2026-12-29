// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func goModuleAffectedByAnyPackage(observed string, pkgs []supplychainmodel.AffectedPackage) (bool, bool) {
	malformed := false
	for _, pkg := range pkgs {
		if affected, valid := GoModuleAffectedByPackage(observed, pkg); affected {
			return true, false
		} else if !valid {
			malformed = true
		}
	}
	return false, malformed
}

// GoModuleAffectedByPackage executes supply-chain reducer logic in the version package.
func GoModuleAffectedByPackage(observed string, pkg supplychainmodel.AffectedPackage) (bool, bool) {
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
		if !strings.EqualFold(affectedRange.Kind, "SEMVER") &&
			!strings.EqualFold(affectedRange.Kind, "ECOSYSTEM") {
			continue
		}
		if affected, ok := GoModuleRangeContainsDecision(affectedRange, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	if raw := strings.TrimSpace(pkg.AffectedRangeRaw); raw != "" {
		if affected, ok := GoModuleComparatorRangeContains(raw, observed); affected {
			return true, true
		} else if !ok {
			valid = false
		}
	}
	return false, valid
}

// GoModuleRangeContainsDecision executes supply-chain reducer logic in the version package.
func GoModuleRangeContainsDecision(
	affectedRange supplychainmodel.AffectedRange,
	observed string,
) (bool, bool) {
	if ok, valid := versionBeforeLimitsDecision(observed, affectedRange.Events, CompareOSVSemver); !valid {
		return false, false
	} else if !ok {
		return false, true
	}
	return rangeEventsVulnerable(affectedRange.Events, observed, CompareOSVSemver, GoModuleVersionFloor)
}

// GoModuleComparatorRangeContains executes supply-chain reducer logic in the version package.
func GoModuleComparatorRangeContains(raw string, observed string) (bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, true
	}
	malformed := false
	for _, branch := range comparatorRangeBranches(raw) {
		branch = strings.TrimSpace(branch)
		if branch == "" {
			malformed = true
			continue
		}
		ok, valid := goModuleComparatorBranchContains(branch, observed)
		if ok {
			return true, true
		}
		if !valid {
			malformed = true
		}
	}
	return false, !malformed
}

func goModuleComparatorBranchContains(branch string, observed string) (bool, bool) {
	fields := strings.Fields(branch)
	if len(fields) == 0 {
		return false, false
	}
	// Read every field before answering: a field that does not match must not
	// hide a later malformed one, or the branch reads as "valid, not contained"
	// where it is malformed. This mirrors comparatorBranchContains.
	contained, wellFormed := true, true
	for _, field := range fields {
		ok, valid := GoModuleComparatorConstraintContains(field, observed)
		if !valid {
			wellFormed = false
			continue
		}
		contained = contained && ok
	}
	if !wellFormed {
		return false, false
	}
	return contained, true
}

// GoModuleComparatorConstraintContains executes supply-chain reducer logic in the version package.
func GoModuleComparatorConstraintContains(token string, observed string) (bool, bool) {
	operator, version := splitVersionComparator(token)
	if version == "" {
		return false, false
	}
	if operator == ">=" && GoModuleVersionFloor(version) {
		return validSupplyChainSemver(observed), true
	}
	return comparatorConstraintContains(token, observed, CompareOSVSemver)
}

// GoModuleVersionFloor executes supply-chain reducer logic in the version package.
func GoModuleVersionFloor(raw string) bool {
	normalized, ok := normalizeOSVSemver(raw)
	return ok && normalized == "v0.0.0"
}
