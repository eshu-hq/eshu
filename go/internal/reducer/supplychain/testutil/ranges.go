// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"slices"

	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
)

// SemverLine builds one SEMVER range with an introduced..fixed pair.
func SemverLine(introduced, fixed string) supplychainmodel.AffectedRange {
	return supplychainmodel.AffectedRange{
		Kind: "SEMVER",
		Events: []supplychainmodel.AffectedRangeEvent{
			{Introduced: introduced},
			{Fixed: fixed},
		},
	}
}

// SemverLastAffectedLine builds one SEMVER range closed by last_affected.
func SemverLastAffectedLine(introduced, lastAffected string) supplychainmodel.AffectedRange {
	return supplychainmodel.AffectedRange{
		Kind: "SEMVER",
		Events: []supplychainmodel.AffectedRangeEvent{
			{Introduced: introduced},
			{LastAffected: lastAffected},
		},
	}
}

// AffectedPackageWithRanges wraps the given ranges in the canonical npm
// example package ([PackageID]) so version-matching tests can vary only the
// ranges.
func AffectedPackageWithRanges(ranges ...supplychainmodel.AffectedRange) []supplychainmodel.AffectedPackage {
	return []supplychainmodel.AffectedPackage{{
		PackageID:      PackageID,
		Ecosystem:      "npm",
		Name:           "example",
		AffectedRanges: ranges,
	}}
}

// TaggedRange builds one ECOSYSTEM range fixed at the given version and
// tagged with the given OS release lines.
func TaggedRange(fixed string, releases ...string) supplychainmodel.AffectedRange {
	return supplychainmodel.AffectedRange{
		Kind:     "ECOSYSTEM",
		Events:   []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: fixed}},
		Releases: releases,
	}
}

// OSVDebianCurlFact is DEBIAN-CVE-2023-38039 as the converter emits it with
// release tags: bookworm fixed at deb12u3, trixie and forky at 8.3.0-1.
func OSVDebianCurlFact() supplychainmodel.AffectedPackage {
	return supplychainmodel.AffectedPackage{
		CVEID: "DEBIAN-CVE-2023-38039", Source: "osv", AdvisoryID: "DEBIAN-CVE-2023-38039",
		PackageID: "os://debian/curl", Ecosystem: "os", Name: "curl",
		PURL:             "pkg:deb/debian/curl?arch=source&distro=bookworm",
		AffectedVersions: []string{"7.88.1-10", "7.88.1-10+deb12u1"},
		AffectedRanges: []supplychainmodel.AffectedRange{
			TaggedRange("7.88.1-10+deb12u3", "debian:12"),
			TaggedRange("8.3.0-1", "debian:13", "debian:14"),
		},
		FixedVersions: []string{"7.88.1-10+deb12u3", "8.3.0-1"},
	}
}

// VerifiedForOSHost stamps every package with the debian:12 release line, as
// the release-line check would after a host row verified the line.
func VerifiedForOSHost(pkgs []supplychainmodel.AffectedPackage) []supplychainmodel.AffectedPackage {
	out := slices.Clone(pkgs)
	for i := range out {
		out[i].ReleaseLine = "debian:12"
	}
	return out
}
