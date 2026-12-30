// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestOSRetractionIsJudgedOverTheRecordsThatListThePackage: a withdrawn or
// rejected record that is the only record listing curl names and decides the
// finding, so the finding must say so. A live record that lists another package,
// or a live cve-only record, never asserted that curl is affected and cannot keep
// the withdrawn assertion alive.
//
// Measured on the first input (host Debian 11 curl, withdrawn DLA-9999-1, live
// DEBIAN-CVE listing libfoo): base e3d816172a read affected_exact with
// AdvisoryRetraction{debian withdrawn DLA-9999-1}. 9c99579a2a read affected_exact,
// no fix, no retraction, and with a scored NVD beside it cvss 9.8, no retraction.
func TestOSRetractionIsJudgedOverTheRecordsThatListThePackage(t *testing.T) {
	t.Parallel()

	const cve = "CVE-2023-38039"
	libfooKey := "built-retraction-libfoo"
	scoredNVD := testutil.VulnerabilityCVEFactWithProvenance("nvd-1", cve, "nvd", cve, 9.8, "", "CRITICAL", "2026-10-01T00:00:00Z")

	variants := map[string]struct {
		live      []facts.Envelope
		wantScore float64
	}{
		"live record listing another package": {live: testutil.UpstreamEnvelopes(t, nil, libfooKey)},
		"live scored nvd":                     {live: []facts.Envelope{scoredNVD}, wantScore: 9.8},
		"both":                                {live: append(testutil.UpstreamEnvelopes(t, nil, libfooKey), scoredNVD), wantScore: 9.8},
	}
	for name, variant := range variants {
		for status, wantCode := range map[string]string{"": advisory.AdvisoryRetractionWithdrawn, "Rejected": advisory.AdvisoryRetractionRejected} {
			dla, dlaFacts := testutil.RetractedDLA(t, status)
			envelopes := append(slices.Clone(variant.live), dla...)
			envelopes = append(envelopes, testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope())
			for order, shuffled := range testutil.Orderings(envelopes) {
				findings := scevaluate.BuildSupplyChainImpactFindings(shuffled)
				if len(findings) != 1 {
					t.Fatalf("%s/%s: findings = %d, want 1: %#v", name, order, len(findings), findings)
				}
				got := findings[0]
				findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
				if got.AdvisoryID != "DLA-9999-1" {
					t.Errorf("%s/%s: AdvisoryID = %q, want DLA-9999-1", name, order, got.AdvisoryID)
				}
				if got.AdvisoryRetraction == nil {
					t.Errorf("%s/%s/%q: AdvisoryRetraction = nil, want the DLA's retraction", name, order, status)
					continue
				}
				if sources := got.AdvisoryRetraction.Sources; len(sources) != 1 ||
					sources[0].AdvisoryID != "DLA-9999-1" || sources[0].Code != wantCode {
					t.Errorf("%s/%s/%q: retraction sources = %#v, want only the DLA with code %q", name, order, status, sources, wantCode)
				}
				if got.CVSSScore != variant.wantScore {
					t.Errorf("%s/%s: CVSSScore = %v, want %v: a retraction does not drop the score", name, order, got.CVSSScore, variant.wantScore)
				}
				if got.FixedVersion != "" {
					t.Errorf("%s/%s: FixedVersion = %q, want none: a retracted record's fix is not offered", name, order, got.FixedVersion)
				}
				if !slices.Contains(got.EvidenceFactIDs, dlaFacts[0]) {
					t.Errorf("%s/%s: evidence %v is missing the DLA's fact", name, order, got.EvidenceFactIDs)
				}
			}
		}
	}
}

// TestOSRetractionNewestCopyOfOneRecordDecides: two cve facts sharing an
// AdvisoryID are two copies of one record, and the newest copy decides it
// (#10042). A newer withdrawn copy retracts even beside an older live one;
// a newer live copy keeps the record live. Either way the answer cannot
// depend on the order the facts load in.
//
// The frozen DLA copy is modified 2026-10-26T18:02:41Z, so the live copy at
// 2026-10-01T00:00:00Z is its older copy and the live copy at
// 2026-10-27T00:00:00Z is its newer copy.
func TestOSRetractionNewestCopyOfOneRecordDecides(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		liveUpdated string
		wantRetract bool
	}{
		{name: "newer withdrawn retracts beside an older live copy", liveUpdated: "2026-10-01T00:00:00Z", wantRetract: true},
		{name: "newer live keeps the record live beside an older withdrawal", liveUpdated: "2026-10-27T00:00:00Z", wantRetract: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dla, _ := testutil.RetractedDLA(t, "")
			envelopes := append(slices.Clone(dla),
				testutil.VulnerabilityCVEFactWithProvenance("dla-live-copy", "CVE-2023-38039", "osv", "DLA-9999-1", 0, "", "", tc.liveUpdated),
				testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope())
			for order, shuffled := range testutil.Orderings(envelopes) {
				findings := scevaluate.BuildSupplyChainImpactFindings(shuffled)
				if len(findings) != 1 {
					t.Fatalf("%s: findings = %d, want 1: %#v", order, len(findings), findings)
				}
				if tc.wantRetract {
					retraction := findings[0].AdvisoryRetraction
					if retraction == nil || retraction.ReasonCode != advisory.AdvisoryRetractionWithdrawn {
						t.Errorf("%s: AdvisoryRetraction = %#v, want the newer DLA copy's withdrawal", order, retraction)
					}
					continue
				}
				if findings[0].AdvisoryRetraction != nil {
					t.Errorf("%s: AdvisoryRetraction = %#v, want nil: the newer copy of the record is live", order, findings[0].AdvisoryRetraction)
				}
			}
		})
	}
}

// TestLanguageRetractionKeepsTheGroupRule is the control: outside the OS classes a
// withdrawn GHSA beside a live NVD record stays unretracted, as on the base. The
// asymmetry is known and out of scope for #9914.
func TestLanguageRetractionKeepsTheGroupRule(t *testing.T) {
	t.Parallel()

	const (
		cve       = "CVE-2021-23337"
		packageID = "npm://registry.npmjs.org/lodash"
	)
	withdrawnGHSA := testutil.VulnerabilityCVEFactWithProvenance("ghsa-cve", cve, "osv", "GHSA-35jh-r3h4-6jhm", 7.2, "", "HIGH", "2026-10-01T00:00:00Z")
	withdrawnGHSA.Payload["withdrawn_at"] = "2026-01-02T00:00:00Z"
	nvd := testutil.VulnerabilityCVEFactWithProvenance("nvd-cve", cve, "nvd", cve, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
	affected := testutil.VulnerabilityAffectedPackageFact("ghsa-pkg", cve, packageID, "npm", "lodash", "4.17.20", "4.17.21")
	affected.Payload["advisory_id"] = "GHSA-35jh-r3h4-6jhm"
	affected.Payload["source"] = "osv"
	consumption := testutil.PackageConsumptionFactWithRange("consumption-1", packageID, testutil.RepositoryID, "4.17.20")

	for order, shuffled := range testutil.Orderings([]facts.Envelope{withdrawnGHSA, nvd, affected, consumption}) {
		findings := scevaluate.BuildSupplyChainImpactFindings(shuffled)
		if len(findings) != 1 {
			t.Fatalf("%s: findings = %d, want 1: %#v", order, len(findings), findings)
		}
		if findings[0].AdvisoryRetraction != nil {
			t.Errorf("%s: AdvisoryRetraction = %#v, want nil: the live NVD record keeps a language finding unretracted", order, findings[0].AdvisoryRetraction)
		}
		if findings[0].AdvisoryID != cve {
			t.Errorf("%s: AdvisoryID = %q, want %q", order, findings[0].AdvisoryID, cve)
		}
	}
}

// TestRecordsListingThePackageDoesNotAllocateWithoutARetraction pins the hot path:
// this runs once per finding, and almost no finding has a retracted record.
func TestRecordsListingThePackageDoesNotAllocateWithoutARetraction(t *testing.T) {
	observations := []advisory.AdvisoryProvenanceObservation{{AdvisoryID: "A", AffectedFactID: "pa"}, {AdvisoryID: "CVE-1"}}
	if allocs := testing.AllocsPerRun(100, func() { advisory.RecordsListingThePackage(observations) }); allocs != 0 {
		t.Errorf("allocs = %v, want 0", allocs)
	}
}
