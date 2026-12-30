// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version_test

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// TestOSHostReleaseLine pins the installed side of the #9806 PR-2b key: the
// producer's distro_version (os-release VERSION_ID, else VERSION) maps to the
// same "<vendor>:<line>" the OSV converter tags ranges with.
func TestOSHostReleaseLine(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		distro, version, want string
	}{
		{"debian", "12", "debian:12"},
		{"debian", "12 (bookworm)", "debian:12"},
		{"debian", "6.0", "debian:6"},
		{"alpine", "3.18.4", "alpine:3.18"},
		{"alpine", "3.21", "alpine:3.21"},
		{"ubuntu", "22.04", "ubuntu:22.04"},
		{"Ubuntu", "24.04", "ubuntu:24.04"},
		{"alpine", "edge", ""},
		{"alpine", "3", ""},
		{"debian", "", ""},
		{"redhat", "9.2", ""},
	} {
		if got := scversion.OsHostReleaseLine(tc.distro, tc.version); got != tc.want {
			t.Errorf("osHostReleaseLine(%q, %q) = %q, want %q", tc.distro, tc.version, got, tc.want)
		}
	}
}

// TestSelectOSAdvisoryRelease pins the narrowing step: a fact whose ranges are
// all tagged keeps only the host line's ranges and fixes, a fact that names no
// range for the host's line is marked unlisted and left whole, and a fact the
// rule does not cover is returned unchanged.
func TestSelectOSAdvisoryRelease(t *testing.T) {
	t.Parallel()

	bookworm := supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "12"}
	bullseye := supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "11"}

	t.Run("host line listed", func(t *testing.T) {
		t.Parallel()
		got := scversion.SelectOSAdvisoryRelease([]supplychainmodel.AffectedPackage{testutil.OSVDebianCurlFact()}, bookworm)
		if len(got) != 1 {
			t.Fatalf("packages = %d, want 1", len(got))
		}
		want := testutil.OSVDebianCurlFact()
		want.AffectedRanges = want.AffectedRanges[:1]
		want.FixedVersions = []string{"7.88.1-10+deb12u3"}
		want.AffectedVersions = nil
		want.ReleaseLine = "debian:12"
		if !reflect.DeepEqual(got[0], want) {
			t.Fatalf("selected = %+v, want %+v", got[0], want)
		}
	})
	t.Run("host line unlisted", func(t *testing.T) {
		t.Parallel()
		got := scversion.SelectOSAdvisoryRelease([]supplychainmodel.AffectedPackage{testutil.OSVDebianCurlFact()}, bullseye)
		want := testutil.OSVDebianCurlFact()
		// The fact keeps every range for the weak read, but its fixed
		// versions are blanked: every one names another line's fix (#9806,
		// ruling Q2.9-Q2.11).
		want.FixedVersions = nil
		want.ReleaseUnlisted = true
		if !reflect.DeepEqual(got[0], want) {
			t.Fatalf("selected = %+v, want the whole fact marked unlisted %+v", got[0], want)
		}
	})
	for _, tc := range []struct {
		name string
		edit func(*supplychainmodel.AffectedPackage)
		row  supplychainmodel.OSPackage
	}{
		{"one range untagged", func(p *supplychainmodel.AffectedPackage) { p.AffectedRanges[1].Releases = nil }, bookworm},
		{"no range tagged", func(p *supplychainmodel.AffectedPackage) {
			for i := range p.AffectedRanges {
				p.AffectedRanges[i].Releases = nil
			}
		}, bookworm},
		{"host release unknown", func(*supplychainmodel.AffectedPackage) {}, supplychainmodel.OSPackage{Distro: "debian"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pkg := testutil.OSVDebianCurlFact()
			tc.edit(&pkg)
			want := testutil.OSVDebianCurlFact()
			tc.edit(&want)
			got := scversion.SelectOSAdvisoryRelease([]supplychainmodel.AffectedPackage{pkg}, tc.row)
			if !reflect.DeepEqual(got[0], want) {
				t.Fatalf("selected = %+v, want the fact unchanged %+v", got[0], want)
			}
		})
	}
	t.Run("input not mutated", func(t *testing.T) {
		t.Parallel()
		in := []supplychainmodel.AffectedPackage{testutil.OSVDebianCurlFact()}
		_ = scversion.SelectOSAdvisoryRelease(in, bookworm)
		if !reflect.DeepEqual(in[0], testutil.OSVDebianCurlFact()) {
			t.Fatalf("input changed to %+v; the shared index slice must stay whole for other rows", in[0])
		}
	})
}

// TestOSVSelectedReleaseDecidesExactly pins the verdicts a narrowed fact gives:
// the host line's own range is release evidence, so a version below its fix is
// affected_exact and a version at or above it is known-fixed on the host's own
// fix, where PR-2a could only say possibly_affected.
func TestOSVSelectedReleaseDecidesExactly(t *testing.T) {
	t.Parallel()

	bookworm := supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "12"}
	for _, tc := range []struct {
		observed   string
		wantStatus finding.SupplyChainImpactStatus
		wantReason string
	}{
		{"7.88.1-10+deb12u2", finding.SupplyChainImpactAffectedExact, finding.SupplyChainVersionReasonDPKGAffectedRange},
		{"7.88.1-10+deb12u3", finding.SupplyChainImpactNotAffectedKnownFixed, finding.SupplyChainVersionReasonDPKGExactKnownFixed},
		{"7.88.1-10+deb12u12", finding.SupplyChainImpactNotAffectedKnownFixed, scversion.SupplyChainVersionReasonDPKGKnownFixed},
	} {
		pkgs := scversion.SelectOSAdvisoryRelease([]supplychainmodel.AffectedPackage{testutil.OSVDebianCurlFact()}, bookworm)
		decision := scversion.EvaluateSupplyChainVersionMatch("os", tc.observed, "", advisory.SingleFixedVersion(pkgs[0].FixedVersions), pkgs)
		if decision.Status != tc.wantStatus || decision.Reason != tc.wantReason {
			t.Errorf("observed %s: decision = %s/%s, want %s/%s", tc.observed, decision.Status, decision.Reason, tc.wantStatus, tc.wantReason)
		}
	}
}
