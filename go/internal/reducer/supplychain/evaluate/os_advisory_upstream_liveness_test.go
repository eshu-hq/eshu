// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestRetractedRecordDoesNotDecideALiveGroup: a withdrawn or rejected record
// beside a live record for the same package neither decides the verdict nor
// sets the fix, though its fact ids and status stay on the finding.
//
// Measured on the input below (bullseye host, live DEBIAN-CVE lists bookworm,
// withdrawn DLA lists bullseye): base e3d816172a read two findings, the
// DEBIAN-CVE one possibly_affected / os_release_not_in_advisory and the DLA one
// affected_exact with AdvisoryRetraction{withdrawn}. c35a68c258 read ONE finding,
// affected_exact from the withdrawn DLA, with no retraction and bookworm's range
// on a bullseye host.
func TestRetractedRecordDoesNotDecideALiveGroup(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]string{"withdrawn": "", "rejected": "Rejected"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dla, dlaFacts := testutil.RetractedDLA(t, status)
			envelopes := append(testutil.UpstreamEnvelopes(t, nil,
				testutil.FrozenDebianCVE), dla...)
			envelopes = append(envelopes, testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope())
			for order, shuffled := range testutil.Orderings(envelopes) {
				findings := evaluate.BuildSupplyChainImpactFindings(shuffled)
				if len(findings) != 1 {
					t.Fatalf("%s: findings = %d, want 1: %#v", order, len(findings), findings)
				}
				got := findings[0]
				findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
				if got.MatchReason != "os_release_not_in_advisory" {
					t.Errorf("%s: MatchReason = %q, want os_release_not_in_advisory", order, got.MatchReason)
				}
				if got.AdvisoryRetraction != nil {
					t.Errorf("%s: AdvisoryRetraction = %#v, want nil: a live record still asserts the CVE", order, got.AdvisoryRetraction)
				}
				if got.FixedVersion != "" {
					t.Errorf("%s: FixedVersion = %q, want none: only the retracted record lists this line", order, got.FixedVersion)
				}
				for _, id := range dlaFacts {
					if !slices.Contains(got.EvidenceFactIDs, id) {
						t.Errorf("%s: evidence %v is missing the retracted record's fact %q", order, got.EvidenceFactIDs, id)
					}
				}
				if !slices.ContainsFunc(got.AdvisorySources, func(source finding.AdvisorySourceObservation) bool {
					return source.AdvisoryID == "DLA-9999-1" && (source.WithdrawnAt != "" || source.Status != "")
				}) {
					t.Errorf("%s: AdvisorySources = %#v, want the DLA with its retraction", order, got.AdvisorySources)
				}
			}
		})
	}
}

// TestWhollyRetractedGroupKeepsItsVerdict is the control: with no live record
// the facts still decide and the finding carries the retraction, exactly as
// #9695 pinned for a single record.
func TestWhollyRetractedGroupKeepsItsVerdict(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]string{"withdrawn": "", "rejected": "Rejected"} {
		dla, _ := testutil.RetractedDLA(t, status)
		envelopes := append(dla, testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope())
		for order, shuffled := range testutil.Orderings(envelopes) {
			findings := evaluate.BuildSupplyChainImpactFindings(shuffled)
			if len(findings) != 1 {
				t.Fatalf("%s %s: findings = %d, want 1: %#v", name, order, len(findings), findings)
			}
			got := findings[0]
			findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
			if got.AdvisoryID != "DLA-9999-1" || got.AdvisoryRetraction == nil {
				t.Errorf("%s %s: advisory/retraction = %q/%#v, want DLA-9999-1 with the retraction", name, order, got.AdvisoryID, got.AdvisoryRetraction)
			}
		}
	}
}

// TestLiveAdvisoryPackages pins the filter's edges: which record counts as
// retracted, when nothing is dropped, and that the input slice is left alone
// because the index shares it across installed rows.
func TestLiveAdvisoryPackages(t *testing.T) {
	t.Parallel()

	const withdrawn = "2026-01-02T00:00:00Z"
	anchored, quarantined, err := evaluate.BuildSupplyChainImpactIndexWithQuarantine([]facts.Envelope{
		testutil.UbuntuCurl("22.04", unjoinableVersion).Envelope(),
		unjoinableRetractedPackage("os"), unjoinableLivePackage("nvd", "os", ""),
	})
	if err != nil || len(quarantined) != 0 {
		t.Fatalf("build index: err=%v quarantined=%v", err, quarantined)
	}
	pkgA := supplychainmodel.AffectedPackage{FactID: "pa", AdvisoryID: "A"}
	pkgB := supplychainmodel.AffectedPackage{FactID: "pb", AdvisoryID: "B"}
	tests := []struct {
		name        string
		cves        []supplychainmodel.ImpactCVE
		pkgs        []supplychainmodel.AffectedPackage
		index       evaluate.SupplyChainImpactIndex
		wantPkgs    []string
		wantRetired []string
	}{
		{
			name:        "retracted record beside a live one is dropped",
			cves:        []supplychainmodel.ImpactCVE{{AdvisoryID: "A", WithdrawnAt: withdrawn}, {AdvisoryID: "B"}},
			pkgs:        []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs:    []string{"pb"},
			wantRetired: []string{"pa"},
		},
		{
			name:        "rejected status retracts as a withdrawn timestamp does",
			cves:        []supplychainmodel.ImpactCVE{{AdvisoryID: "A", Status: " REJECTED "}, {AdvisoryID: "B"}},
			pkgs:        []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs:    []string{"pb"},
			wantRetired: []string{"pa"},
		},
		{
			name:     "every record retracted keeps every fact",
			cves:     []supplychainmodel.ImpactCVE{{AdvisoryID: "A", WithdrawnAt: withdrawn}, {AdvisoryID: "B", Status: "rejected"}},
			pkgs:     []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs: []string{"pa", "pb"},
		},
		{
			name:     "a live source with no package fact does not count as a live package",
			cves:     []supplychainmodel.ImpactCVE{{AdvisoryID: "A", WithdrawnAt: withdrawn}, {AdvisoryID: "NVD-1"}},
			pkgs:     []supplychainmodel.AffectedPackage{pkgA},
			wantPkgs: []string{"pa"},
		},
		{
			name:     "a package with no cve fact is live, as retractionFromObservations reads it",
			cves:     []supplychainmodel.ImpactCVE{{AdvisoryID: "B", WithdrawnAt: withdrawn}},
			pkgs:     []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs: []string{"pa"}, wantRetired: []string{"pb"},
		},
		{
			name:     "one live cve fact of the record keeps it live",
			cves:     []supplychainmodel.ImpactCVE{{AdvisoryID: "A", WithdrawnAt: withdrawn}, {AdvisoryID: "A"}, {AdvisoryID: "B"}},
			pkgs:     []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs: []string{"pa", "pb"},
		},
		{
			name:     "only the retracted record has an anchor on the index, so its fact stays",
			cves:     []supplychainmodel.ImpactCVE{{Source: "ubuntu", AdvisoryID: unjoinableAdvisory, WithdrawnAt: withdrawn}, {Source: "nvd", AdvisoryID: "EXT-1"}},
			pkgs:     anchored.AffectedPackages[unjoinableCVE],
			index:    anchored,
			wantPkgs: []string{"affected-own"},
		},
		{
			name:     "no retraction at all returns the input",
			cves:     []supplychainmodel.ImpactCVE{{AdvisoryID: "A"}, {AdvisoryID: "B"}},
			pkgs:     []supplychainmodel.AffectedPackage{pkgA, pkgB},
			wantPkgs: []string{"pa", "pb"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := slices.Clone(tc.pkgs)
			group, got := evaluate.LiveAdvisoryPackages(advisory.SupplyChainCVEGroup{Observations: tc.cves}, input, tc.index)
			if ids := testutil.PackageFactIDs(got); !slices.Equal(ids, tc.wantPkgs) {
				t.Errorf("packages = %v, want %v", ids, tc.wantPkgs)
			}
			if !slices.Equal(group.RetiredAffectedFactIDs, tc.wantRetired) {
				t.Errorf("retired = %v, want %v", group.RetiredAffectedFactIDs, tc.wantRetired)
			}
			if !slices.Equal(testutil.PackageFactIDs(input), testutil.PackageFactIDs(tc.pkgs)) {
				t.Errorf("input slice changed to %v, want it untouched", testutil.PackageFactIDs(input))
			}
		})
	}
}

// TestLiveAdvisoryPackagesDoesNotAllocateWithoutARetraction pins the hot path:
// this runs once per package group per finding pass, and almost no group has a
// retracted record.
func TestLiveAdvisoryPackagesDoesNotAllocateWithoutARetraction(t *testing.T) {
	group := advisory.SupplyChainCVEGroup{Observations: []supplychainmodel.ImpactCVE{{AdvisoryID: "A"}, {AdvisoryID: "B"}}}
	pkgs := []supplychainmodel.AffectedPackage{{FactID: "pa", AdvisoryID: "A"}, {FactID: "pb", AdvisoryID: "B"}}
	if allocs := testing.AllocsPerRun(100, func() { evaluate.LiveAdvisoryPackages(group, pkgs, evaluate.SupplyChainImpactIndex{}) }); allocs != 0 {
		t.Errorf("allocs = %v, want 0", allocs)
	}
}

const (
	unjoinableCVE       = "CVE-2023-9990"
	unjoinablePackageID = "pkg:deb/ubuntu/curl"
	unjoinablePURL      = "pkg:deb/ubuntu/curl?arch=amd64&distro=ubuntu-22.04"
	unjoinableVersion   = "1.0-3"
	unjoinableAdvisory  = "USN-9990-1"
)

// unjoinableRetractedCVE is the Ubuntu record's cve fact, retracted by a withdrawn
// timestamp or by a Rejected status.
func unjoinableRetractedCVE(how string) facts.Envelope {
	if how == "withdrawn" {
		return testutil.VulnerabilityCVEFactWithdrawn("cve-own", unjoinableCVE, "ubuntu", unjoinableAdvisory, 7.5, "HIGH",
			"2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z")
	}
	cve := testutil.VulnerabilityCVEFactWithProvenance("cve-own", unjoinableCVE, "ubuntu", unjoinableAdvisory, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
	cve.Payload["status"] = "Rejected"
	return cve
}

// unjoinableRetractedPackage is the Ubuntu record's package fact: it lists the
// host's version and carries the purl that joins the host's row.
func unjoinableRetractedPackage(ecosystem string) facts.Envelope {
	return facts.Envelope{FactID: "affected-own", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
		"cve_id": unjoinableCVE, "advisory_id": unjoinableAdvisory, "source": "ubuntu", "ecosystem": ecosystem,
		"package_id": unjoinablePackageID, "package_name": "curl", "purl": unjoinablePURL, "affected_versions": []any{unjoinableVersion},
	}}
}

// unjoinableLiveCVE is the other source's live cve fact.
func unjoinableLiveCVE(source string) facts.Envelope {
	return testutil.VulnerabilityCVEFactWithProvenance("cve-other", unjoinableCVE, source, "EXT-1", 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
}

// unjoinableLivePackage is the other source's live package fact for the same package
// id. With no purl it cannot join the Ubuntu host's row.
func unjoinableLivePackage(source, ecosystem, purl string) facts.Envelope {
	payload := map[string]any{
		"cve_id": unjoinableCVE, "advisory_id": "EXT-1", "source": source, "ecosystem": ecosystem,
		"package_id": unjoinablePackageID, "package_name": "curl", "fixed_versions": []any{"1.0-2"},
	}
	if purl != "" {
		payload["purl"] = purl
	}
	return facts.Envelope{FactID: "affected-other", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

// assertRetractedRecordFinding requires the one finding the retracted record yields
// alone, named by it and showing its retraction, deep-equal to the control built
// without the live record's package fact.
func assertRetractedRecordFinding(t *testing.T, findings, control []finding.SupplyChainImpactFinding) {
	t.Helper()
	if len(control) != 1 {
		t.Fatalf("control findings = %d, want 1: %#v", len(control), control)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1: a fact that cannot anchor a finding must not remove it", len(findings))
	}
	got := findings[0]
	if got.AdvisoryID != unjoinableAdvisory {
		t.Errorf("AdvisoryID = %q, want the retracted record", got.AdvisoryID)
	}
	if got.AdvisoryRetraction == nil || len(got.AdvisoryRetraction.Sources) != 1 || got.AdvisoryRetraction.Sources[0].AdvisoryID != unjoinableAdvisory {
		t.Errorf("AdvisoryRetraction = %#v, want it to name only the retracted record", got.AdvisoryRetraction)
	}
	if !reflect.DeepEqual(got, control[0]) {
		t.Errorf("finding differs from the control without the live package fact:\n got %#v\nwant %#v", got, control[0])
	}
}

// TestUnjoinableLiveRecordDoesNotChangeARetractedFinding pins arbiter ruling 9914-r5:
// a fact that cannot anchor a finding on an index must not change the finding that
// index would produce without it. The withdrawn or rejected Ubuntu record is the only
// one joining the host. A live record from another source lists the same package id
// and has no anchor, so the finding stays the retracted record's, with the retraction
// shown, exactly as if the live record listed no package.
//
// Observed before the fix: 0 findings on every row, where the control reads 1.
func TestUnjoinableLiveRecordDoesNotChangeARetractedFinding(t *testing.T) {
	t.Parallel()

	for _, how := range []string{"withdrawn", "rejected"} {
		for _, ecosystem := range []string{"os", "ubuntu", "deb"} {
			for _, source := range []string{"nvd", "debian", "osv"} {
				t.Run(how+"/"+ecosystem+"/"+source, func(t *testing.T) {
					t.Parallel()

					host := testutil.UbuntuCurl("22.04", unjoinableVersion).Envelope()
					base := []facts.Envelope{unjoinableRetractedCVE(how), unjoinableLiveCVE(source), unjoinableRetractedPackage(ecosystem), host}
					control := evaluate.BuildSupplyChainImpactFindings(slices.Clone(base))
					for _, order := range testutil.EveryOrder(append(base, unjoinableLivePackage(source, ecosystem, ""))) {
						assertRetractedRecordFinding(t, evaluate.BuildSupplyChainImpactFindings(order), control)
						if t.Failed() {
							return
						}
					}
				})
			}
		}
	}
}
