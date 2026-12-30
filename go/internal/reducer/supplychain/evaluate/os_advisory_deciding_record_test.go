// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// TestSelectAdvisoryProvenanceNamesTheDecidingRecordForOSClass: for an OS-class
// package the record that supplied the fact the version decision read first
// names the finding. A scored source still supplies the score; it does not
// rename the finding. The ecosystems are the OS-class values the code reads:
// "os" is what the OSV converter emits (os://debian/curl), the rest are the
// vendorForOSPackageClass keys.
func TestSelectAdvisoryProvenanceNamesTheDecidingRecordForOSClass(t *testing.T) {
	t.Parallel()

	dla := advisory.AdvisoryProvenanceObservation{
		Source: "osv", AdvisoryID: "DLA-9999-1", CVEFactID: "cve-dla", AffectedFactID: "pkg-dla",
		ReleaseTier: advisory.OsReleaseTierListed,
	}
	debianCVE := advisory.AdvisoryProvenanceObservation{
		Source: "osv", AdvisoryID: "DEBIAN-CVE-2023-38039", CVEFactID: "cve-debian", AffectedFactID: "pkg-debian",
		ReleaseTier: advisory.OsReleaseTierUnlisted,
	}
	nvd := advisory.AdvisoryProvenanceObservation{Source: "nvd", AdvisoryID: "CVE-2023-38039", CVEFactID: "cve-nvd", SeverityScore: 7.5}
	ghsa := advisory.AdvisoryProvenanceObservation{Source: "ghsa", AdvisoryID: "GHSA-aaaa-bbbb-cccc", CVEFactID: "cve-ghsa", SeverityScore: 8.1}

	for _, ecosystem := range []string{"os", "OS", "deb", "debian", "ubuntu", "apk", "alpine", "rpm"} {
		tests := []struct {
			name         string
			observations []advisory.AdvisoryProvenanceObservation
			wantScore    float64
		}{
			{name: "records only", observations: []advisory.AdvisoryProvenanceObservation{dla, debianCVE}},
			{name: "scored nvd", observations: []advisory.AdvisoryProvenanceObservation{debianCVE, nvd, dla}, wantScore: 7.5},
			{name: "scored ghsa", observations: []advisory.AdvisoryProvenanceObservation{ghsa, dla, debianCVE}, wantScore: 8.1},
			{name: "scored nvd and ghsa", observations: []advisory.AdvisoryProvenanceObservation{nvd, ghsa, debianCVE, dla}},
		}
		for _, tc := range tests {
			selection := advisory.SelectAdvisoryProvenance(ecosystem, tc.observations)
			if selection.DecidingAdvisoryID != "DLA-9999-1" {
				t.Errorf("%s/%s: DecidingAdvisoryID = %q, want DLA-9999-1", ecosystem, tc.name, selection.DecidingAdvisoryID)
			}
			if got := evaluate.ProvenanceAdvisoryID(selection, advisory.SupplyChainCVEGroup{}); got != "DLA-9999-1" {
				t.Errorf("%s/%s: advisory id = %q, want DLA-9999-1", ecosystem, tc.name, got)
			}
			if tc.wantScore != 0 && selection.SeverityScore != tc.wantScore {
				t.Errorf("%s/%s: SeverityScore = %v, want %v", ecosystem, tc.name, selection.SeverityScore, tc.wantScore)
			}
		}
	}
}

// TestSelectAdvisoryProvenanceDecidingRecordRules pins the retraction edges and
// that a non-OS ecosystem never gets a deciding record.
func TestSelectAdvisoryProvenanceDecidingRecordRules(t *testing.T) {
	t.Parallel()

	const withdrawn = "2026-01-02T00:00:00Z"
	liveZ := advisory.AdvisoryProvenanceObservation{Source: "osv", AdvisoryID: "Z-1", AffectedFactID: "pz"}
	retractedA := advisory.AdvisoryProvenanceObservation{Source: "osv", AdvisoryID: "A-1", AffectedFactID: "pa", WithdrawnAt: withdrawn}
	rejectedB := advisory.AdvisoryProvenanceObservation{Source: "osv", AdvisoryID: "B-1", AffectedFactID: "pb", Status: "Rejected"}
	noFact := advisory.AdvisoryProvenanceObservation{Source: "osv", AdvisoryID: "A-0"}

	tests := []struct {
		name         string
		ecosystem    string
		observations []advisory.AdvisoryProvenanceObservation
		want         string
	}{
		{"a live fact beats a retracted one that sorts first", "os", []advisory.AdvisoryProvenanceObservation{retractedA, liveZ}, "Z-1"},
		{"a rejected record does not decide either", "os", []advisory.AdvisoryProvenanceObservation{rejectedB, liveZ}, "Z-1"},
		{"wholly retracted: the first retracted record names it", "os", []advisory.AdvisoryProvenanceObservation{rejectedB, retractedA}, "A-1"},
		{"an observation with no fact does not decide", "os", []advisory.AdvisoryProvenanceObservation{noFact, liveZ}, "Z-1"},
		{"no fact at all leaves it empty", "os", []advisory.AdvisoryProvenanceObservation{noFact}, ""},
		{"language ecosystem has no deciding record", "npm", []advisory.AdvisoryProvenanceObservation{liveZ}, ""},
		{"unknown ecosystem has no deciding record", "", []advisory.AdvisoryProvenanceObservation{liveZ}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := advisory.SelectAdvisoryProvenance(tc.ecosystem, tc.observations).DecidingAdvisoryID; got != tc.want {
				t.Errorf("DecidingAdvisoryID = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestOSFindingIdentityDoesNotDependOnWhatThePassLoaded: finding_id hashes
// advisory_id, so a name that depends on whether this pass loaded a scored
// record would move the identity of every grouped OS finding between passes.
//
// Measured on the input below (bullseye, DLA plus DEBIAN-CVE): c35a68c258 read
// advisory_id DLA-9999-1 without an NVD record and CVE-2023-38039 with a scored
// one, so the finding_id moved with the load.
func TestOSFindingIdentityDoesNotDependOnWhatThePassLoaded(t *testing.T) {
	t.Parallel()

	const cve = "CVE-2023-38039"
	base := append(testutil.UpstreamEnvelopes(t, nil,
		testutil.FrozenDebianCVE, frozenDLA9999,
	), testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope())
	nvd := testutil.VulnerabilityCVEFactWithProvenance("nvd-1", cve, "nvd", cve, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
	ghsa := testutil.VulnerabilityCVEFactWithProvenance("ghsa-1", cve, "osv", "GHSA-aaaa-bbbb-cccc", 8.1, "", "HIGH", "2026-10-01T00:00:00Z")

	want := evaluate.BuildSupplyChainImpactFindings(base)
	if len(want) != 1 || want[0].AdvisoryID != "DLA-9999-1" {
		t.Fatalf("baseline = %#v, want one finding named DLA-9999-1", want)
	}
	wantID := writer.SupplyChainImpactFindingID(want[0])
	for name, tc := range map[string]struct {
		extra     []facts.Envelope
		wantScore float64
	}{
		"scored nvd":  {extra: []facts.Envelope{nvd}, wantScore: 7.5},
		"scored ghsa": {extra: []facts.Envelope{ghsa}, wantScore: 8.1},
	} {
		for order, shuffled := range testutil.Orderings(append(slices.Clone(base), tc.extra...)) {
			got := evaluate.BuildSupplyChainImpactFindings(shuffled)
			if len(got) != 1 {
				t.Fatalf("%s %s: findings = %d, want 1: %#v", name, order, len(got), got)
			}
			if got[0].AdvisoryID != "DLA-9999-1" {
				t.Errorf("%s %s: AdvisoryID = %q, want DLA-9999-1", name, order, got[0].AdvisoryID)
			}
			if id := writer.SupplyChainImpactFindingID(got[0]); id != wantID {
				t.Errorf("%s %s: finding_id = %q, want %q: the identity moved with the load", name, order, id, wantID)
			}
			if got[0].CVSSScore != tc.wantScore {
				t.Errorf("%s %s: CVSSScore = %v, want %v: the scored record still supplies the score", name, order, got[0].CVSSScore, tc.wantScore)
			}
		}
	}
}

// TestRetractedRecordDoesNotNameALiveGroup completes
// TestRetractedRecordDoesNotDecideALiveGroup: the live record names the finding,
// and restoring a single record's retraction does not move its name (#9695).
func TestRetractedRecordDoesNotNameALiveGroup(t *testing.T) {
	t.Parallel()

	host := testutil.DebianCurl("11", "7.74.0-1.3+deb11u7").Envelope()
	for name, status := range map[string]string{"withdrawn": "", "rejected": "Rejected"} {
		dla, _ := testutil.RetractedDLA(t, status)
		mixed := append(testutil.UpstreamEnvelopes(t, nil,
			testutil.FrozenDebianCVE), dla...)
		got := evaluate.BuildSupplyChainImpactFindings(append(mixed, host))
		if len(got) != 1 || got[0].AdvisoryID != "DEBIAN-CVE-2023-38039" {
			t.Errorf("%s mixed: findings = %#v, want one named DEBIAN-CVE-2023-38039", name, got)
		}
		alone := evaluate.BuildSupplyChainImpactFindings(append(slices.Clone(dla), host))
		if len(alone) != 1 || alone[0].AdvisoryID != "DLA-9999-1" {
			t.Errorf("%s alone: findings = %#v, want one named DLA-9999-1", name, alone)
		}
	}
}

// TestLanguageFindingIdentityKeepsTheScoredSourceRule is the #9693 control: a
// TestLanguageFindingIdentityKeepsTheScoredSourceRule pins #11103 alongside
// #9914: CVE-keyed non-OS findings converge on their canonical CVE regardless
// of which source reported a score, while non-CVE language groups still follow
// the scored-source rule.
func TestLanguageFindingIdentityKeepsTheScoredSourceRule(t *testing.T) {
	t.Parallel()

	const cve = "CVE-2021-23337"
	consumption := func(packageID string) facts.Envelope {
		return testutil.PackageConsumptionFactWithRange("consumption-1", packageID, testutil.RepositoryID, "4.17.20")
	}
	tests := []struct {
		name string
		key  string
		cves []facts.Envelope
		want string
	}{
		{
			name: "scored ghsa beside scored nvd names canonical cve",
			key:  cve,
			cves: []facts.Envelope{
				testutil.VulnerabilityCVEFactWithProvenance("ghsa-cve", cve, "osv", "GHSA-35jh-r3h4-6jhm", 7.2, "", "HIGH", "2026-10-01T00:00:00Z"),
				testutil.VulnerabilityCVEFactWithProvenance("nvd-cve", cve, "nvd", cve, 7.5, "", "HIGH", "2026-10-01T00:00:00Z"),
			},
			want: cve,
		},
		{
			name: "unscored ghsa beside scored nvd names canonical cve",
			key:  cve,
			cves: []facts.Envelope{
				testutil.VulnerabilityCVEFactWithProvenance("ghsa-cve", cve, "osv", "GHSA-35jh-r3h4-6jhm", 0, "", "", "2026-10-01T00:00:00Z"),
				testutil.VulnerabilityCVEFactWithProvenance("nvd-cve", cve, "nvd", cve, 7.5, "", "HIGH", "2026-10-01T00:00:00Z"),
			},
			want: cve,
		},
		{
			name: "non-cve scored ghsa beside scored osv names ghsa",
			key:  "OSV-2021-23337",
			cves: []facts.Envelope{
				testutil.VulnerabilityCVEFactWithProvenance("ghsa-cve", "OSV-2021-23337", "osv", "GHSA-35jh-r3h4-6jhm", 7.2, "", "HIGH", "2026-10-01T00:00:00Z"),
				testutil.VulnerabilityCVEFactWithProvenance("osv-cve", "OSV-2021-23337", "osv", "OSV-2021-23337", 7.5, "", "HIGH", "2026-10-01T00:00:00Z"),
			},
			want: "GHSA-35jh-r3h4-6jhm",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			packageID := "npm://registry.npmjs.org/lodash"
			affected := testutil.VulnerabilityAffectedPackageFact("ghsa-pkg", tc.key, packageID, "npm", "lodash", "4.17.20", "4.17.21")
			affected.Payload["advisory_id"] = "GHSA-35jh-r3h4-6jhm"
			affected.Payload["source"] = "osv"
			envelopes := append(slices.Clone(tc.cves), affected, consumption(packageID))
			got := evaluate.BuildSupplyChainImpactFindings(envelopes)
			if len(got) != 1 || got[0].AdvisoryID != tc.want {
				t.Fatalf("findings = %#v, want one named %q", got, tc.want)
			}
		})
	}
}
