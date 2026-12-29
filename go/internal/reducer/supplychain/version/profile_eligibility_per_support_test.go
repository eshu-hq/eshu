// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// TestDetectionProfileIsAPerSupportOutputOfOneCanonicalKey records, from the
// writer, that two findings with the same canonical-key inputs can differ in
// precise eligibility (#10880 PR-B0 profile proof).
//
// The canonical key names the advisory, package, observed version, requested
// range, impact status, repository, and subject digest. It does not name the
// match reason, and the package path never sets the product criteria or match
// criteria id. classifySupplyChainImpactDetectionProfile reads status, observed
// version, and match reason. So two supports of one key, written from scopes
// whose evidence differs, share status and observed version and can still
// carry different match reasons. On the OS path both outcomes below are
// not_affected_known_fixed for the same observed version and release line: one
// scope holds a fix equal to the observed version (dpkg_exact_known_fixed,
// precise); another holds an earlier fix below it (dpkg_known_fixed,
// comprehensive).
func TestDetectionProfileIsAPerSupportOutputOfOneCanonicalKey(t *testing.T) {
	t.Parallel()
	const (
		observed = "2.0-1"
		line     = "ubuntu:22.04"
	)
	exactFixed := []supplychainmodel.AffectedPackage{{
		Source: "ubuntu", AdvisoryID: "USN-1", Ecosystem: "ubuntu",
		FixedVersions: []string{observed}, ReleaseLine: line,
		AffectedRanges: []supplychainmodel.AffectedRange{{
			Kind:     "ECOSYSTEM",
			Releases: []string{line},
			Events: []supplychainmodel.AffectedRangeEvent{
				{Introduced: "0"},
				{Fixed: observed},
			},
		}},
	}}
	earlierFixed := []supplychainmodel.AffectedPackage{{
		Source: "osv", AdvisoryID: "OSV-1", Ecosystem: "ubuntu",
		FixedVersions: []string{"1.5-1"}, ReleaseLine: line,
		AffectedRanges: []supplychainmodel.AffectedRange{{
			Kind:     "ECOSYSTEM",
			Releases: []string{line},
			Events: []supplychainmodel.AffectedRangeEvent{
				{Introduced: "0"},
				{Fixed: "1.5-1"},
			},
		}},
	}}

	finding := func(fixedVersion string, pkgs []supplychainmodel.AffectedPackage) scfinding.SupplyChainImpactFinding {
		decision := EvaluateSupplyChainVersionMatch("ubuntu", observed, "", fixedVersion, pkgs)
		out := scfinding.SupplyChainImpactFinding{
			Status: decision.Status, ObservedVersion: observed, MatchReason: decision.Reason,
		}
		out.DetectionProfile = scfinding.ClassifySupplyChainImpactDetectionProfile(out)
		return out
	}
	fromExactFix, fromEarlierFix := finding(observed, exactFixed), finding("1.5-1", earlierFixed)

	if fromExactFix.Status != scfinding.SupplyChainImpactNotAffectedKnownFixed ||
		fromEarlierFix.Status != scfinding.SupplyChainImpactNotAffectedKnownFixed {
		t.Fatalf("status = %s / %s, want not_affected_known_fixed for both (the key's impact_status is equal)",
			fromExactFix.Status, fromEarlierFix.Status)
	}
	if fromExactFix.MatchReason != scfinding.SupplyChainVersionReasonDPKGExactKnownFixed ||
		fromEarlierFix.MatchReason != SupplyChainVersionReasonDPKGKnownFixed {
		t.Fatalf("match reasons = %q / %q, want %q / %q",
			fromExactFix.MatchReason, fromEarlierFix.MatchReason,
			scfinding.SupplyChainVersionReasonDPKGExactKnownFixed, SupplyChainVersionReasonDPKGKnownFixed)
	}
	if fromExactFix.DetectionProfile != scfinding.DetectionProfilePrecise ||
		fromEarlierFix.DetectionProfile != scfinding.DetectionProfileComprehensive {
		t.Fatalf("profiles = %s / %s, want precise / comprehensive: precise eligibility is not a function of the canonical key",
			fromExactFix.DetectionProfile, fromEarlierFix.DetectionProfile)
	}
}
