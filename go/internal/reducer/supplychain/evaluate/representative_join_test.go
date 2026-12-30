// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// The issue's fixture host: an Ubuntu row. "ubuntu" ranks 999 under the deb and
// language tables and loses a rank-1 tie to "debian" under the os table (#9990).

// repJoinCases are the issue's n=0 shapes: an ecosystem and another source.
func repJoinCases() []struct{ ecosystem, other string } {
	var cases []struct{ ecosystem, other string }
	for _, ecosystem := range []string{"deb", "dpkg", ""} {
		for _, other := range []string{"nvd", "debian", "alpine", "", "osv"} {
			cases = append(cases, struct{ ecosystem, other string }{ecosystem, other})
		}
	}
	return append(cases, struct{ ecosystem, other string }{"os", "debian"})
}

// assertRepJoinFinding holds every issue shape to one verdict: a verified line and
// a list that names the host are exact, and a blank ecosystem reads the version
// family from the purl, as the os ecosystem does.
func assertRepJoinFinding(t *testing.T, findings []finding.SupplyChainImpactFinding) {
	t.Helper()
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.Status != finding.SupplyChainImpactAffectedExact || got.MatchReason != finding.SupplyChainVersionReasonDPKGExactAffected {
		t.Fatalf("verdict = %s/%s, want %s/%s", got.Status, got.MatchReason, finding.SupplyChainImpactAffectedExact, finding.SupplyChainVersionReasonDPKGExactAffected)
	}
	if got.PURL == "" || got.ObservedVersion != testutil.RepJoinVersion {
		t.Fatalf("purl %q, observed %q, want the installed row's", got.PURL, got.ObservedVersion)
	}
	if !slices.Contains(got.EvidencePath, chain.VulnerabilityOSPackageFactKind) {
		t.Fatalf("evidence path %v, want the installed row on it", got.EvidencePath)
	}
	// The joining fact lists the host and offers no fix, and a fact that cannot join
	// offers none on a reselected finding, so the other fact's 1.0-2 must not show.
	if got.FixedVersion != "" {
		t.Fatalf("fixed version = %q, want none", got.FixedVersion)
	}
}

// TestBlankEcosystemReadsTheFamilyAndASpelledOneKeepsItsMatcher pins how far the
// family lookup reaches (#9990). A blank ecosystem names no matcher, so it reads the
// family from the group's OS purl. dpkg also normalizes to nothing but names a real
// matcher, and a finding that exists today reads it: an apk purl in the group must
// not move that verdict.
func TestBlankEcosystemReadsTheFamilyAndASpelledOneKeepsItsMatcher(t *testing.T) {
	t.Parallel()
	group := func(purl string) []supplychainmodel.AffectedPackage {
		return []supplychainmodel.AffectedPackage{{PURL: purl, AffectedVersions: []string{testutil.RepJoinVersion}}}
	}
	decide := func(ecosystem, purl string) version.SupplyChainVersionMatchDecision {
		return version.EvaluateSupplyChainVersionMatch(ecosystem, testutil.RepJoinVersion, "", "", group(purl))
	}
	if got, want := decide("", testutil.RepJoinPURL), decide("deb", testutil.RepJoinPURL); !reflect.DeepEqual(got, want) {
		t.Fatalf("blank with a deb purl = %+v, want what deb earns: %+v", got, want)
	}
	if got, want := decide(" \t", testutil.RepJoinPURL), decide("deb", testutil.RepJoinPURL); !reflect.DeepEqual(got, want) {
		t.Fatalf("whitespace ecosystem with a deb purl = %+v, want what deb earns: %+v", got, want)
	}
	if got := decide("", "pkg:npm/example").Reason; got != version.SupplyChainVersionReasonUnsupportedEcosystem {
		t.Fatalf("blank with a language purl reason = %q, want %q", got, version.SupplyChainVersionReasonUnsupportedEcosystem)
	}
	if got := decide("", "").Reason; got != version.SupplyChainVersionReasonUnsupportedEcosystem {
		t.Fatalf("blank with no purl reason = %q, want %q", got, version.SupplyChainVersionReasonUnsupportedEcosystem)
	}
	if got, want := decide("dpkg", "pkg:apk/alpine/curl"), decide("dpkg", ""); !reflect.DeepEqual(got, want) {
		t.Fatalf("dpkg with an apk purl = %+v, want the dpkg matcher: %+v", got, want)
	}
}

// TestRepresentativeJoinsTheInstalledRowForEveryIssueShape is the issue's
// red-first case on the fleet path (#9990): the fact that can join the row names
// the finding whichever unrelated source won source order, in every fact order.
func TestRepresentativeJoinsTheInstalledRowForEveryIssueShape(t *testing.T) {
	t.Parallel()
	for _, tc := range repJoinCases() {
		t.Run(fmt.Sprintf("ecosystem=%q/other=%q", tc.ecosystem, tc.other), func(t *testing.T) {
			t.Parallel()
			cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
			own := testutil.RepJoinOwnFact(tc.ecosystem)
			other := testutil.RepJoinOtherFact("affected-other", tc.other, tc.ecosystem)
			host := testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()
			var first []finding.SupplyChainImpactFinding
			for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other, host}) {
				got := evaluate.BuildSupplyChainImpactFindings(order)
				assertRepJoinFinding(t, got)
				if first == nil {
					first = got
				} else if !reflect.DeepEqual(got, first) {
					t.Fatalf("findings depend on fact order:\n%#v\n%#v", got, first)
				}
			}
		})
	}
}

// repJoinAdvisory stamps one advisory envelope with the feed scope its source
// authorizes, as the authorized loader selects it.
func repJoinAdvisory(envelope facts.Envelope, source string) facts.Envelope {
	envelope.ScopeID = "vuln-intel://" + source + "/feed"
	envelope.GenerationID = "gen-" + source
	envelope.SourceRef.SourceRecordID = envelope.FactID
	return envelope
}

// repJoinAuthority authorizes one source's feed scope.
func repJoinAuthority(source string) finding.AdvisoryAuthorityDependency {
	return finding.AdvisoryAuthorityDependency{
		Kind: "public_registration", ID: "registration-" + source, RevisionID: "revision-" + source,
		AdvisoryScopeID: "vuln-intel://" + source + "/feed", AdvisoryGenerationID: "gen-" + source,
		ConfigFingerprint: "config-" + source, ProviderID: source, TrustedSourceClass: source,
		ContentProfile: "supply_chain_impact_v1",
	}
}

// assertRepJoinVendorVerdict wants the verdict the host vendor's fact earns: its fix
// is above the host, so the host is not known-fixed.
func assertRepJoinVendorVerdict(t *testing.T, findings []finding.SupplyChainImpactFinding) {
	t.Helper()
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.Status != finding.SupplyChainImpactPossiblyAffected || got.MatchReason != version.SupplyChainVersionReasonNoAffectedMatch {
		t.Fatalf("verdict = %s/%s, want the vendor's %s/%s", got.Status, got.MatchReason, finding.SupplyChainImpactPossiblyAffected, version.SupplyChainVersionReasonNoAffectedMatch)
	}
	if got.FixedVersion != "1.0-5" {
		t.Fatalf("fixed version = %q, want the vendor's 1.0-5", got.FixedVersion)
	}
}

// TestReselectedGroupIsDecidedByTheFactsThatJoin pins that a fact that cannot join
// the installed row decides nothing on a reselected finding (#9990). The vendor's fix
// is above the host and another source's is below it, and that other source must not
// make the host read known-fixed, on either path and in any fact order.
func TestReselectedGroupIsDecidedByTheFactsThatJoin(t *testing.T) {
	t.Parallel()
	for _, ecosystem := range []string{"", "deb", "dpkg", "ubuntu", "os"} {
		for _, source := range []string{"nvd", "debian", "osv"} {
			t.Run(fmt.Sprintf("ecosystem=%q/other=%q", ecosystem, source), func(t *testing.T) {
				t.Parallel()
				cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
				own := testutil.RepJoinVendorFixFact(ecosystem)
				other := testutil.RepJoinOtherFact("affected-other", source, ecosystem)
				host := testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()
				t.Run("fleet", func(t *testing.T) {
					for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other, host}) {
						assertRepJoinVendorVerdict(t, evaluate.BuildSupplyChainImpactFindings(order))
					}
				})
				t.Run("authorized", func(t *testing.T) {
					scopedCVE := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
					scopedCVE.Payload["source"], scopedCVE.Payload["advisory_id"] = "ubuntu", "USN-9990-1"
					authority := []finding.AdvisoryAuthorityDependency{repJoinAuthority("ubuntu"), repJoinAuthority(source)}
					scoped := []facts.Envelope{repJoinAdvisory(scopedCVE, "ubuntu"), repJoinAdvisory(own, "ubuntu"), repJoinAdvisory(other, source)}
					for _, order := range testutil.RepJoinPermutations(scoped) {
						target := authorizedOSVTarget(0, order, authority, testutil.UbuntuCurl("22.04", testutil.RepJoinVersion))
						got, err := evaluate.BuildAuthorizedScanImpactFindings(nil, []evaluate.AuthorizedScanImpactEvidence{target})
						if err != nil {
							t.Fatalf("BuildAuthorizedScanImpactFindings: %v", err)
						}
						assertRepJoinVendorVerdict(t, got)
					}
				})
			})
		}
	}
}

// TestAuthorizedScanRepresentativeJoinsTheInstalledRow is the same case on the
// authorized per-target path. A blank source has no trusted class, so the
// boundary refuses it with an error before any selection: it is not silent.
func TestAuthorizedScanRepresentativeJoinsTheInstalledRow(t *testing.T) {
	t.Parallel()
	for _, tc := range repJoinCases() {
		t.Run(fmt.Sprintf("ecosystem=%q/other=%q", tc.ecosystem, tc.other), func(t *testing.T) {
			t.Parallel()
			cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
			cve.Payload["source"], cve.Payload["advisory_id"] = "ubuntu", "USN-9990-1"
			own := repJoinAdvisory(testutil.RepJoinOwnFact(tc.ecosystem), "ubuntu")
			other := testutil.RepJoinOtherFact("affected-other", tc.other, tc.ecosystem)
			otherScope := tc.other
			if otherScope == "" {
				otherScope = "ubuntu"
			}
			other = repJoinAdvisory(other, otherScope)
			authority := []finding.AdvisoryAuthorityDependency{repJoinAuthority("ubuntu")}
			if otherScope != "ubuntu" {
				authority = append(authority, repJoinAuthority(otherScope))
			}
			base := []facts.Envelope{repJoinAdvisory(cve, "ubuntu"), own, other}
			var first []finding.SupplyChainImpactFinding
			for _, order := range testutil.RepJoinPermutations(base) {
				target := authorizedOSVTarget(0, order, authority, testutil.UbuntuCurl("22.04", testutil.RepJoinVersion))
				got, err := evaluate.BuildAuthorizedScanImpactFindings(nil, []evaluate.AuthorizedScanImpactEvidence{target})
				if tc.other == "" {
					if err == nil {
						t.Fatalf("a blank-source advisory must be refused at the boundary, got %#v", got)
					}
					continue
				}
				if err != nil {
					t.Fatalf("BuildAuthorizedScanImpactFindings: %v", err)
				}
				assertRepJoinFinding(t, got)
				if first == nil {
					first = got
				} else if !reflect.DeepEqual(got, first) {
					t.Fatalf("findings depend on fact order:\n%#v\n%#v", got, first)
				}
			}
		})
	}
}
