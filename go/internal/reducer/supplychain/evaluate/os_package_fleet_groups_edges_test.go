// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// TestDigestlessFleetRepresentativeIsStable pins which row a group reads: the
// least by purl, then scope, generation, and fact ID, in any arrival order. Each
// case's least row loses on every later field, so dropping a field changes it.
func TestDigestlessFleetRepresentativeIsStable(t *testing.T) {
	t.Parallel()
	arm := testutil.DebianCurl("12", "1:1.0-3")
	arm.Arch = "arm64"
	amd := testutil.DebianCurl("12", "1:1.0-3")
	build := func(row testutil.InstalledOSRow, factID, scope, generation string) facts.Envelope {
		envelope := row.Envelope()
		envelope.FactID, envelope.ScopeID, envelope.GenerationID = factID, scope, generation
		return envelope
	}
	cases := []struct {
		name string
		rows []facts.Envelope
		want string
	}{
		{
			name: "raw version decides before purl",
			rows: []facts.Envelope{
				build(arm, "a-fact", "a-scope", "a-gen"),
				build(testutil.DebianCurl("12", "1:1.0-3 "), "z-fact", "a-scope", "a-gen"),
			},
			want: "a-fact",
		},
		{
			name: "purl decides before scope",
			rows: []facts.Envelope{
				build(arm, "a-fact", "a-scope", "a-gen"),
				build(amd, "z-fact", "z-scope", "z-gen"),
			},
			want: "z-fact",
		},
		{
			name: "scope decides before generation",
			rows: []facts.Envelope{
				build(amd, "z-fact", "a-scope", "z-gen"),
				build(amd, "a-fact", "z-scope", "a-gen"),
			},
			want: "z-fact",
		},
		{
			name: "generation decides before fact ID",
			rows: []facts.Envelope{
				build(amd, "z-fact", "a-scope", "a-gen"),
				build(amd, "a-fact", "a-scope", "z-gen"),
			},
			want: "z-fact",
		},
		{
			name: "fact ID decides last",
			rows: []facts.Envelope{
				build(amd, "z-fact", "a-scope", "a-gen"),
				build(amd, "m-fact", "a-scope", "a-gen"),
				build(amd, "a-fact", "a-scope", "a-gen"),
			},
			want: "a-fact",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			findings := assertFleetOrderIndependent(t, vendorDebian11Facts(), tc.rows)
			if len(findings) != 1 {
				t.Fatalf("findings = %d, want 1: %#v", len(findings), findings)
			}
			if !slices.Contains(findings[0].EvidenceFactIDs, tc.want) {
				t.Fatalf("EvidenceFactIDs = %v, want the least row %s", findings[0].EvidenceFactIDs, tc.want)
			}
		})
	}
}

// TestSBOMBaseRowsSplitLikeTheFleet pins the SBOM branch's base, which holds
// digest-less rows and digests no attached SBOM names. The attached subject
// keeps its own finding, and the base splits exactly as the no-SBOM fleet does.
func TestSBOMBaseRowsSplitLikeTheFleet(t *testing.T) {
	t.Parallel()
	subject := fmt.Sprintf("sha256:%064x", 0xc3)
	unattached := fmt.Sprintf("sha256:%064x", 0xd4)
	other := fmt.Sprintf("sha256:%064x", 0xe5)
	packageID := vendorLineScenarios[0].packageID
	withUnattached := testutil.FleetOSRow(testutil.DebianCurl("12", "1:1.0-3"), "image://fleet/unattached", "gen-unattached", unattached)
	withOther := testutil.FleetOSRow(testutil.DebianCurl("12", "1:1.0-3"), "image://fleet/other", "gen-other", other)
	advisory := append(vendorDebian11Facts(),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-subject", "doc-subject", packageID+"@1:1.0-3", packageID, "1:1.0-3"),
		testutil.SBOMAttachmentImpactFact("attachment-subject", "doc-subject", subject),
		testutil.ContainerImageIdentityImpactFact("image-subject", subject, testutil.RepositoryID),
		withUnattached[1],
		withOther[1],
	)
	findings := assertFleetOrderIndependent(t, advisory, []facts.Envelope{
		withUnattached[0],
		withOther[0],
		digestlessOSRow(testutil.DebianCurl("11", "1:1.0-3"), "bare-11"),
		digestlessOSRow(testutil.DebianCurl("12", "1:1.0-3"), "bare-12"),
	})
	seen := map[string]int{}
	for _, finding := range findings {
		seen[finding.SubjectDigest]++
	}
	if seen[subject] != 1 || seen[unattached] != 1 || seen[other] != 1 || seen[""] != 2 {
		t.Fatalf("findings by digest = %v, want one per digest and two digest-less: %#v", seen, findings)
	}
}

// TestDigestlessFleetPURLWithoutDistroCoalescesAcrossLines pins the limit of the
// split at the writer identity, which holds the purl and not the line. Rows whose
// purl names no distro qualifier share an identity across lines, so shards with
// one verdict merge their evidence into one finding, in every order.
func TestDigestlessFleetPURLWithoutDistroCoalescesAcrossLines(t *testing.T) {
	t.Parallel()
	bare := func(release, scope string) facts.Envelope {
		envelope := digestlessOSRow(testutil.DebianCurl(release, "1:1.0-3"), scope)
		payload := make(map[string]any, len(envelope.Payload))
		for key, value := range envelope.Payload {
			payload[key] = value
		}
		payload["purl"] = "pkg:deb/debian/curl@1:1.0-3?arch=amd64"
		envelope.Payload = payload
		return envelope
	}
	findings := assertFleetOrderIndependent(t, vendorDebian11Facts(), []facts.Envelope{
		bare("11", "d11"),
		bare("12", "d12"),
		bare("10", "d10"),
	})
	if len(findings) != 2 {
		t.Fatalf("findings = %d, want the exact line and the merged foreign lines: %#v", len(findings), findings)
	}
	for _, finding := range findings {
		if finding.Status != scfinding.SupplyChainImpactPossiblyAffected {
			continue
		}
		if !slices.Contains(finding.EvidenceFactIDs, "os-d10") || !slices.Contains(finding.EvidenceFactIDs, "os-d12") {
			t.Fatalf("EvidenceFactIDs = %v, want both foreign-line rows", finding.EvidenceFactIDs)
		}
	}
}

// TestDigestlessFleetCoalescedShardsKeepOneStableFix pins why the shards run in
// key order. Two lines with one purl and one verdict share a writer identity but
// not a fix, and coalesce keeps the first finding's fields, so the shard order
// has to be stable from one build to the next. The repeats are there because an
// unordered pass would differ by map iteration, not by row order.
func TestDigestlessFleetCoalescedShardsKeepOneStableFix(t *testing.T) {
	t.Parallel()
	bare := func(release, scope string) facts.Envelope {
		envelope := digestlessOSRow(testutil.DebianCurl(release, "7.0.0-1"), scope)
		payload := make(map[string]any, len(envelope.Payload))
		for key, value := range envelope.Payload {
			payload[key] = value
		}
		payload["purl"] = "pkg:deb/debian/curl@7.0.0-1?arch=amd64"
		envelope.Payload = payload
		return envelope
	}
	advisory := testutil.ConvertedOSVFixture(t, "file-debian-cve-2023-38039", false)
	rows := []facts.Envelope{bare("12", "d12"), bare("13", "d13")}
	want, findings := fleetFindingsJSON(t, advisory, rows)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want the two lines coalesced: %#v", len(findings), findings)
	}
	if findings[0].FixedVersion != "7.88.1-10+deb12u3" {
		t.Fatalf("FixedVersion = %q, want the first line's fix", findings[0].FixedVersion)
	}
	for attempt := range 40 {
		if got, _ := fleetFindingsJSON(t, advisory, rows); got != want {
			t.Fatalf("build %d changed the findings:\n%s\n%s", attempt, want, got)
		}
	}
}

// bareDebianCurl is a digest-less curl row whose purl names no distro
// qualifier, so the writer identity cannot tell its release line apart.
func bareDebianCurl(release, scope string) facts.Envelope {
	envelope := digestlessOSRow(testutil.DebianCurl(release, "1:1.0-3"), scope)
	payload := make(map[string]any, len(envelope.Payload))
	for key, value := range envelope.Payload {
		payload[key] = value
	}
	payload["purl"] = "pkg:deb/debian/curl@1:1.0-3?arch=amd64"
	envelope.Payload = payload
	return envelope
}

// TestDigestlessFleetPURLWithoutDistroKeepsReasonWithoutSBOM pins what a merge
// of two shards says when no SBOM exists (#9984). A debian 12 host that the
// advisory does not list and a "sid" host the line table cannot read share a
// purl and a status, so they share a writer identity, but their reasons differ.
// The merged finding must not claim a conflict between SBOM components, SBOM
// reachability, or the missing-evidence entry for one: there is no SBOM. It
// keeps the lesser of the two reasons, both missing-evidence entries, and both
// rows, in every arrival order.
func TestDigestlessFleetPURLWithoutDistroKeepsReasonWithoutSBOM(t *testing.T) {
	t.Parallel()
	foreign, unreadable := bareDebianCurl("12", "d12"), bareDebianCurl("sid", "sid")
	advisory := vendorDebian11Facts()
	alone := func(row facts.Envelope) scfinding.SupplyChainImpactFinding {
		t.Helper()
		_, found := fleetFindingsJSON(t, advisory, []facts.Envelope{row})
		if len(found) != 1 {
			t.Fatalf("one row built %d findings, want 1: %#v", len(found), found)
		}
		return found[0]
	}
	a, b := alone(foreign), alone(unreadable)
	if a.MatchReason == b.MatchReason || a.Status != b.Status {
		t.Fatalf("fixture drifted: reasons %q and %q, statuses %q and %q; want two reasons under one status",
			a.MatchReason, b.MatchReason, a.Status, b.Status)
	}
	findings := assertFleetOrderIndependent(t, advisory, []facts.Envelope{foreign, unreadable})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want the two lines merged into one: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.MatchReason == version.SupplyChainVersionReasonSBOMVersionConflict {
		t.Fatalf("MatchReason = %q on a finding with no SBOM", got.MatchReason)
	}
	if got.RuntimeReachability == "image_sbom" {
		t.Fatalf("RuntimeReachability = %q on a finding with no SBOM", got.RuntimeReachability)
	}
	if want := min(a.MatchReason, b.MatchReason); got.MatchReason != want {
		t.Fatalf("MatchReason = %q, want the lesser input reason %q", got.MatchReason, want)
	}
	if slices.Contains(got.MissingEvidence, version.SupplyChainMissingSBOMVersionConflict) {
		t.Fatalf("MissingEvidence = %v names an SBOM conflict with no SBOM", got.MissingEvidence)
	}
	for _, input := range []scfinding.SupplyChainImpactFinding{a, b} {
		for _, entry := range input.MissingEvidence {
			if !slices.Contains(got.MissingEvidence, entry) {
				t.Fatalf("MissingEvidence = %v lost %q from an input finding", got.MissingEvidence, entry)
			}
		}
	}
	for _, id := range []string{"os-d12", "os-sid"} {
		if !slices.Contains(got.EvidenceFactIDs, id) {
			t.Fatalf("EvidenceFactIDs = %v, want both rows", got.EvidenceFactIDs)
		}
	}
	assertMergeRebuilt(t, got)
}

// TestDigestlessFleetTwoLookupKeysInOneGroupAreOrderIndependent puts one
// group's rows under two lookup keys of the advisory (curl and libcurl, same
// line and version). Each key keeps its own least row and the classifier walks
// the keys in sorted order, so the finding cannot depend on which key's row
// arrived first. A shard that kept only the first key seen would pick by map
// iteration, which the repeats expose.
func TestDigestlessFleetTwoLookupKeysInOneGroupAreOrderIndependent(t *testing.T) {
	t.Parallel()
	scenario := vendorLineScenarios[0]
	advisory := []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-9945", testutil.VendorLineCVE, 7.5),
		scenario.affectedEnvelope("pkg:deb/debian/libcurl?distro=debian-12"),
	}
	library := testutil.DebianCurl("12", "1:1.0-3")
	library.Name = "libcurl"
	rows := []facts.Envelope{
		digestlessOSRow(testutil.DebianCurl("12", "1:1.0-3"), "under-curl"),
		digestlessOSRow(library, "under-libcurl"),
	}
	want, findings := fleetFindingsJSON(t, advisory, rows)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want one for the one (line, version) group: %#v", len(findings), findings)
	}
	for attempt := range 200 {
		order := slices.Clone(rows)
		if attempt%2 == 1 {
			slices.Reverse(order)
		}
		if got, _ := fleetFindingsJSON(t, advisory, order); got != want {
			t.Fatalf("build %d changed the findings:\n%s\n%s", attempt, want, got)
		}
	}
	if !strings.Contains(findings[0].PURL, "/curl@") {
		t.Fatalf("PURL = %q, want the first sorted key, curl before libcurl", findings[0].PURL)
	}
}

// assertMergeRebuilt fails unless merged is what appendSupplyChainImpactFinding
// would produce for it: the reachability, priority, and remediation that follow
// a merge's reason and confidence must be derived from the merged finding, not
// carried over from one input.
func assertMergeRebuilt(t *testing.T, merged scfinding.SupplyChainImpactFinding) {
	t.Helper()
	rebuilt := evaluate.AppendSupplyChainImpactFinding(nil, merged)
	if len(rebuilt) != 1 {
		t.Fatalf("rebuilding the merged finding returned %d findings, want 1", len(rebuilt))
	}
	got, err := json.Marshal(merged)
	if err != nil {
		t.Fatalf("marshal merged finding: %v", err)
	}
	want, err := json.Marshal(rebuilt[0])
	if err != nil {
		t.Fatalf("marshal rebuilt finding: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("merged finding was not rebuilt after the merge:\n got %s\nwant %s", got, want)
	}
}

// TestCoalesceNamesAnSBOMConflictOnlyWhenAnSBOMWasRead pins both arms of the
// merge on a writer identity shared by findings with different reasons. With an
// SBOM component read for either finding, whichever sorts first, the
// disagreement is an SBOM version conflict with image_sbom reachability. With
// none, it is not: the merge keeps the lesser reason, settles differing
// confidence on partial, and rebuilds the derived fields.
func TestCoalesceNamesAnSBOMConflictOnlyWhenAnSBOMWasRead(t *testing.T) {
	t.Parallel()
	build := func(reason, reachability string, path ...string) scfinding.SupplyChainImpactFinding {
		return scfinding.SupplyChainImpactFinding{
			CVEID: "CVE-2099-9945", PackageID: "pkg:deb/debian/curl",
			PURL: "pkg:deb/debian/curl@1:1.0-3", ObservedVersion: "1:1.0-3",
			Status: scfinding.SupplyChainImpactPossiblyAffected, Confidence: "partial",
			MatchReason: reason, RuntimeReachability: reachability,
			SubjectDigest: "sha256:" + strings.Repeat("a", 64),
			EvidencePath:  path, MissingEvidence: []string{"missing " + reason},
		}
	}
	withConfidence := func(finding scfinding.SupplyChainImpactFinding, confidence string) scfinding.SupplyChainImpactFinding {
		finding.Confidence = confidence
		return finding
	}
	sbom := []string{chain.SBOMComponentFactKind}
	cases := []struct {
		name          string
		first, second scfinding.SupplyChainImpactFinding
		wantConflict  bool
	}{
		{"both read an SBOM", build("reason_b", "image_sbom", sbom...), build("reason_a", "image_sbom", sbom...), true},
		{"the lesser reason read an SBOM", build("reason_a", "image_sbom", sbom...), build("reason_b", "image_os_package"), true},
		{"the lesser reason read no SBOM", build("reason_a", "image_os_package"), build("reason_b", "image_sbom", sbom...), true},
		{"neither read an SBOM", build("reason_a", "image_os_package"), build("reason_b", "unknown"), false},
		{"neither read an SBOM, confidence differs", withConfidence(build("reason_a", "image_os_package"), "strong"), build("reason_a", "image_os_package"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var want string
			for at, in := range [][]scfinding.SupplyChainImpactFinding{{tc.first, tc.second}, {tc.second, tc.first}} {
				out := evaluate.CoalesceAndSortSupplyChainImpactFindings(slices.Clone(in))
				if len(out) != 1 {
					t.Fatalf("findings = %d, want 1: %#v", len(out), out)
				}
				got := out[0]
				if isConflict := got.MatchReason == version.SupplyChainVersionReasonSBOMVersionConflict; isConflict != tc.wantConflict {
					t.Fatalf("MatchReason = %q, conflict = %t, want %t", got.MatchReason, isConflict, tc.wantConflict)
				}
				if has := slices.Contains(got.MissingEvidence, version.SupplyChainMissingSBOMVersionConflict); has != tc.wantConflict {
					t.Fatalf("MissingEvidence = %v, names a conflict = %t, want %t", got.MissingEvidence, has, tc.wantConflict)
				}
				if tc.wantConflict && got.RuntimeReachability != "image_sbom" {
					t.Fatalf("RuntimeReachability = %q, want image_sbom on an SBOM conflict", got.RuntimeReachability)
				}
				if !tc.wantConflict && got.MatchReason != "reason_a" {
					t.Fatalf("MatchReason = %q, want the lesser reason", got.MatchReason)
				}
				if got.Confidence != "partial" {
					t.Fatalf("Confidence = %q, want partial for findings that disagree", got.Confidence)
				}
				for _, input := range []scfinding.SupplyChainImpactFinding{tc.first, tc.second} {
					for _, entry := range input.MissingEvidence {
						if !slices.Contains(got.MissingEvidence, entry) {
							t.Fatalf("MissingEvidence = %v, lost %q from an input", got.MissingEvidence, entry)
						}
					}
				}
				assertMergeRebuilt(t, got)
				raw, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("marshal finding: %v", err)
				}
				encoded := string(raw)
				if at == 0 {
					want = encoded
				} else if encoded != want {
					t.Fatalf("arrival order changed the merge:\n%s\n%s", want, encoded)
				}
			}
		})
	}
}

// TestCoalesceKeepsAgreedConfidenceWithoutSBOM pins that a no-SBOM merge of two
// reasons that agree on confidence keeps that confidence instead of weakening it.
func TestCoalesceKeepsAgreedConfidenceWithoutSBOM(t *testing.T) {
	t.Parallel()
	a := scfinding.SupplyChainImpactFinding{CVEID: "CVE-2099-9945", PURL: "pkg:deb/debian/curl@1", Status: scfinding.SupplyChainImpactPossiblyAffected, Confidence: "exact", MatchReason: "reason_a", SubjectDigest: "sha256:a"}
	b := a
	b.MatchReason = "reason_b"
	if got := evaluate.CoalesceAndSortSupplyChainImpactFindings([]scfinding.SupplyChainImpactFinding{a, b}); len(got) != 1 || got[0].Confidence != "exact" {
		t.Fatalf("findings = %#v, want one that keeps the confidence both agree on", got)
	}
}

func TestCoalescePreservesHostSBOMReachabilityOnVersionConflict(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, kind, id, reachA, reachB, wantReach string
	}{
		{"ami_sbom", "ami", "ami-0hostconflict", "ami_sbom", "ami_sbom", "ami_sbom"},
		{"host_sbom", "ec2_instance", "i-0hostconflict", "host_sbom", "host_sbom", "host_sbom"},
		{"ami_known_fixed_fallback", "ami", "ami-0hostfixed", "known_fixed", "known_fixed", "ami_sbom"},
		{"host_mixed_order", "ec2_instance", "i-0hostmixed", "image_os_package", "host_sbom", "host_sbom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := scfinding.SupplyChainImpactFinding{
				CVEID: "CVE-2099-9947", PackageID: "pkg:npm/lodash", PURL: "pkg:npm/lodash@4.17.5",
				ObservedVersion: "4.17.5", Status: scfinding.SupplyChainImpactPossiblyAffected,
				Confidence: "exact", MatchReason: "reason_a",
				SubjectKind: tc.kind, SubjectID: tc.id, RuntimeReachability: tc.reachA,
				EvidencePath: []string{chain.SBOMComponentFactKind},
			}
			b := a
			b.MatchReason = "reason_b"
			b.RuntimeReachability = tc.reachB

			for _, order := range [][]scfinding.SupplyChainImpactFinding{{a, b}, {b, a}} {
				got := evaluate.CoalesceAndSortSupplyChainImpactFindings(order)
				if len(got) != 1 {
					t.Fatalf("findings = %d, want 1: %#v", len(got), got)
				}
				if got[0].MatchReason != version.SupplyChainVersionReasonSBOMVersionConflict {
					t.Fatalf("MatchReason = %q, want %q", got[0].MatchReason, version.SupplyChainVersionReasonSBOMVersionConflict)
				}
				if got[0].RuntimeReachability != tc.wantReach {
					t.Fatalf("RuntimeReachability = %q, want %q", got[0].RuntimeReachability, tc.wantReach)
				}
			}
		})
	}
}
