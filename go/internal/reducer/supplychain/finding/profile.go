// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"strings"
)

// DetectionProfile names the evidence tier a supply-chain impact finding
// meets. Reducers emit every finding with a tier so downstream readers can
// choose between low-noise precision and broader recall without losing
// truth labels.
type DetectionProfile string

// DetectionProfilePrecise defines a supply-chain domain constant in the finding package.
const

// DetectionProfilePrecise marks findings backed by an exact installed
// version anchor (lockfile, manifest with pinned version, SBOM
// component version) that resolved with an ecosystem-aware matcher.
// Range-only manifest, malformed, derived product/CPE, and
// missing-version evidence do not qualify. Unsupported matcher
// ecosystems are withheld from impact findings and surfaced through
// readiness coverage gaps instead.
DetectionProfilePrecise DetectionProfile = "precise"

// DetectionProfileComprehensive defines a supply-chain domain constant in the finding package.
const

// DetectionProfileComprehensive marks findings that do not meet the
// precise bar but still carry owned anchor evidence (SBOM component,
// CPE-derived image path, range-only manifest, malformed range, or
// missing observed version). They keep their truth labels (status,
// confidence, runtime_reachability) and explicit missing-evidence reasons
// so callers can interpret recall correctly.
DetectionProfileComprehensive DetectionProfile = "comprehensive"

// ValidDetectionProfile reports whether value is a known detection profile
// string. The empty profile is allowed because old, on-disk findings written
// before profile tagging do not have a profile in their payload.
func ValidDetectionProfile(value string) bool {
	switch DetectionProfile(value) {
	case "", DetectionProfilePrecise, DetectionProfileComprehensive:
		return true
	default:
		return false
	}
}

// ClassifySupplyChainImpactDetectionProfile returns the profile tier the
// finding qualifies for. The reducer always emits the finding; the profile
// is request-time evidence selection, not data suppression. A finding only
// qualifies as precise when its installed-version evidence is non-empty,
// status is exact or known-fixed, and the match reason is a supported
// ecosystem-aware exact or release-verified range match. Non-exact OS
// known-fixed reasons (apk_known_fixed, dpkg_known_fixed) remain
// comprehensive because their emitters are reachable without release evidence.
func ClassifySupplyChainImpactDetectionProfile(finding SupplyChainImpactFinding) DetectionProfile {
	switch finding.Status {
	case SupplyChainImpactAffectedExact, SupplyChainImpactNotAffectedKnownFixed:
	default:
		return DetectionProfileComprehensive
	}
	if strings.TrimSpace(finding.ObservedVersion) == "" {
		return DetectionProfileComprehensive
	}
	switch finding.MatchReason {
	case SupplyChainVersionReasonNPMSemverAffectedRange,
		SupplyChainVersionReasonNPMSemverKnownFixed,
		SupplyChainVersionReasonNuGetSemverAffectedRange,
		SupplyChainVersionReasonNuGetSemverKnownFixed,
		SupplyChainVersionReasonCargoSemverAffectedRange,
		SupplyChainVersionReasonCargoSemverKnownFixed,
		SupplyChainVersionReasonHexSemverAffectedRange,
		SupplyChainVersionReasonHexSemverKnownFixed,
		SupplyChainVersionReasonGoSemverAffectedRange,
		SupplyChainVersionReasonGoSemverKnownFixed,
		SupplyChainVersionReasonPyPIPep440AffectedRange,
		SupplyChainVersionReasonPyPIPep440KnownFixed,
		SupplyChainVersionReasonSwiftSemverAffectedRange,
		SupplyChainVersionReasonSwiftSemverKnownFixed,
		SupplyChainVersionReasonPubSemverAffectedRange,
		SupplyChainVersionReasonPubSemverKnownFixed,
		SupplyChainVersionReasonComposerSemverAffectedRange,
		SupplyChainVersionReasonComposerSemverKnownFixed,
		SupplyChainVersionReasonMavenRangeMatch,
		SupplyChainVersionReasonMavenKnownFixed,
		SupplyChainVersionReasonRPMExactAffected,
		SupplyChainVersionReasonRPMKnownFixed,
		SupplyChainVersionReasonDPKGExactAffected,
		SupplyChainVersionReasonDPKGExactKnownFixed,
		SupplyChainVersionReasonDPKGAffectedRange,
		SupplyChainVersionReasonAPKExactAffected,
		SupplyChainVersionReasonAPKExactKnownFixed,
		SupplyChainVersionReasonAPKAffectedRange,
		SupplyChainVersionReasonRubyGemsAffectedRange,
		SupplyChainVersionReasonRubyGemsKnownFixed:
		return DetectionProfilePrecise
	default:
		return DetectionProfileComprehensive
	}
}
