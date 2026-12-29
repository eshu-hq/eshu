// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"strings"

	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// goAdvisoryApplicabilityForModule decides whether at least one affected_range
// or affected_version on the advisory applies to the module's effective
// version (replacement_version when present, declared required_version
// otherwise). Reducers do not invent SEMVER answers: if every range/version is
// unparseable for the observed version, the function returns
// `hasRangeEvidence=false` so the classifier can record that the finding was
// kept under "unknown applicability" rather than silently dropping it.
//
// Fixed versions reported without ranges are treated as a hard "at or beyond
// this version is safe" claim, matching the existing supply-chain impact
// reducer's `not_affected_known_fixed` decision shape.
func goAdvisoryApplicabilityForModule(
	rows []GoAffectedPackageRow,
	module GoModuleEvidenceRow,
) goAdvisoryApplicability {
	observed := goEffectiveModuleVersion(module)
	if observed == "" {
		return goAdvisoryApplicability{applicable: true}
	}
	state := goAdvisoryApplicability{}
	for _, row := range rows {
		for _, version := range row.affectedVersions {
			if version == observed {
				return goAdvisoryApplicability{applicable: true, hasRangeEvidence: true}
			}
		}
		for _, affectedRange := range row.affectedRanges {
			if !strings.EqualFold(affectedRange.Kind, "SEMVER") {
				continue
			}
			vulnerable, valid := scversion.SemverRangeContainsDecision(affectedRange, observed)
			if !valid {
				continue
			}
			state.hasRangeEvidence = true
			if vulnerable {
				return goAdvisoryApplicability{applicable: true, hasRangeEvidence: true}
			}
		}
		if len(row.affectedRanges) == 0 && len(row.fixedVersions) > 0 {
			anyValid := false
			vulnerable := false
			for _, fixed := range row.fixedVersions {
				cmp, ok := scversion.CompareOSVSemver(observed, fixed)
				if !ok {
					continue
				}
				anyValid = true
				if cmp < 0 {
					vulnerable = true
					break
				}
			}
			if anyValid {
				state.hasRangeEvidence = true
				if vulnerable {
					return goAdvisoryApplicability{applicable: true, hasRangeEvidence: true}
				}
			}
		}
	}
	return state
}

// goEffectiveModuleVersion returns the version `go mod download` resolved for
// this requirement: the replacement version when a `replace` directive
// supplied one, otherwise the declared `required_version`. Local-path
// replacements (replacement without version) fall back to the declared
// version so the comparison does not silently switch coordinates.
func goEffectiveModuleVersion(module GoModuleEvidenceRow) string {
	if strings.TrimSpace(module.replacementVersion) != "" {
		return module.replacementVersion
	}
	return module.requiredVersion
}

// goReachabilityLevelPriority returns the sort priority for a govulncheck-
// parsed reachability level. Lower is more specific (symbol beats import beats
// module). An unknown or future level returns a value strictly greater than
// any known level so an unrecognized row never out-sorts a real symbol or
// import row when both are present for the same advisory.
func goReachabilityLevelPriority(level string) int {
	switch level {
	case "symbol":
		return 0
	case "import":
		return 1
	case "not_called":
		return 2
	case "module":
		return 3
	case "unknown":
		return 4
	default:
		return 100
	}
}
