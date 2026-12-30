// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version_test

import (
	"testing"

	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// BenchmarkSelectOSAdvisoryRelease measures the per-finding narrowing step
// (#9806 PR-2b) on one tagged OSV fact: a listed host line (copy and narrow),
// an unlisted one (copy and mark), an untagged fact (early return), and a
// host whose release maps to no line (early return before any fact), plus the
// untagged fact with a vendor-sourced installed row and the three outcomes of
// the vendor line check (#9945).
func BenchmarkSelectOSAdvisoryRelease(b *testing.B) {
	untagged := testutil.OSVDebianCurlFact()
	untagged.AffectedRanges = []supplychainmodel.AffectedRange{
		{Kind: "ECOSYSTEM", Events: untagged.AffectedRanges[0].Events},
		{Kind: "ECOSYSTEM", Events: untagged.AffectedRanges[1].Events},
	}
	for _, tc := range []struct {
		name string
		pkg  supplychainmodel.AffectedPackage
		row  supplychainmodel.OSPackage
	}{
		{"listed", testutil.OSVDebianCurlFact(), supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "12"}},
		{"unlisted", testutil.OSVDebianCurlFact(), supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "11"}},
		{"untagged", untagged, supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "12"}},
		{"host-unknown", testutil.OSVDebianCurlFact(), supplychainmodel.OSPackage{Distro: "debian"}},
		// The vendor line check (#9945) adds one source compare and one source
		// classification per fact that is neither tagged nor selectable, so an
		// untagged OSV fact on a real row (which always has a vendor advisory
		// source) must stay at zero allocations.
		{"untagged-vendor-row", untagged, testutil.BookwormRow},
		{"vendor-matched", testutil.VendorLineFact("debian", "pkg:deb/debian/curl?arch=amd64&distro=debian-12"), testutil.BookwormRow},
		{"vendor-mismatch", testutil.VendorLineFact("debian", "pkg:deb/debian/curl?arch=amd64&distro=debian-11"), testutil.BookwormRow},
		{"vendor-unknown", testutil.VendorLineFact("debian", "pkg:deb/debian/curl?arch=amd64"), testutil.BookwormRow},
		// The SBOM-only path runs the boundary with the zero row, so a vendor
		// fact takes the unknown arm and an untagged OSV fact is left alone.
		{"vendor-zero-row", testutil.VendorLineFact("debian", "pkg:deb/debian/curl?arch=amd64&distro=debian-12"), supplychainmodel.OSPackage{}},
		{"untagged-zero-row", untagged, supplychainmodel.OSPackage{}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			pkgs := []supplychainmodel.AffectedPackage{tc.pkg}
			b.ReportAllocs()
			var sink []supplychainmodel.AffectedPackage
			for i := 0; i < b.N; i++ {
				sink = version.SelectOSAdvisoryRelease(pkgs, tc.row)
			}
			_ = sink
		})
	}
}
