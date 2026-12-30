// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// mixedFindingForRow returns the finding whose evidence names the installed row.
func mixedFindingForRow(fs []scfinding.SupplyChainImpactFinding, row string) (scfinding.SupplyChainImpactFinding, bool) {
	for _, f := range fs {
		if slices.Contains(f.EvidenceFactIDs, row) {
			return f, true
		}
	}
	return scfinding.SupplyChainImpactFinding{}, false
}

// TestVersionedRowEqualsTheOwnOnlyControl is test 4.2 of ruling 9990-f6: a row with an
// installed version has no base row, so the blank vendor fact alone decides it, in every
// order of facts and rows, whatever the other rows of the host look like.
func TestVersionedRowEqualsTheOwnOnlyControl(t *testing.T) {
	t.Parallel()
	for _, topo := range testutil.MixedTopologies {
		t.Run(topo.Name, func(t *testing.T) {
			rows, analyses := testutil.MixedEnvs(topo.Rows)
			cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
			own, other := testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")
			var versionedRows []facts.Envelope
			for _, e := range rows {
				if strings.TrimSpace(fmt.Sprint(e.Payload["installed_version"])) != "" && e.FactID != "row-n" {
					versionedRows = append(versionedRows, e)
				}
			}
			// The control holds only the versioned rows: on a shard that holds both, the
			// classifier reads one row, so the own fact alone can read the other row.
			control := evaluate.BuildSupplyChainImpactFindings(append(append([]facts.Envelope{cve, own}, versionedRows...), analyses...))
			for _, rowOrder := range testutil.RepJoinPermutations(rows) {
				for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other}) {
					got := evaluate.BuildSupplyChainImpactFindings(append(append(slices.Clone(order), rowOrder...), analyses...))
					for _, r := range topo.Rows {
						if r.Ver != testutil.RepJoinVersion {
							continue
						}
						want, ok := mixedFindingForRow(control, r.ID)
						if !ok {
							t.Fatalf("control has no finding on %s", r.ID)
						}
						f, ok := mixedFindingForRow(got, r.ID)
						if !ok {
							t.Fatalf("order %s: no finding on %s: %s", testutil.RepDirectOrderLabel(order), r.ID, findingtest.RepDirectSummary(got))
						}
						if !reflect.DeepEqual(f, want) {
							t.Fatalf("order %s rows %s: %s\nwant %s", testutil.RepDirectOrderLabel(order), testutil.RepDirectOrderLabel(rowOrder), findingtest.RepDirectSummary([]scfinding.SupplyChainImpactFinding{f}), findingtest.RepDirectSummary([]scfinding.SupplyChainImpactFinding{want}))
						}
					}
				}
			}
		})
	}
}

// TestVersionlessRowKeepsTheBaseWholeGroupRead pins the row that exists at the base: a
// row with no installed version stays installed_version_missing with the other fact in
// its evidence in the order where the blank fact is the source-order representative.
func TestVersionlessRowKeepsTheBaseWholeGroupRead(t *testing.T) {
	t.Parallel()
	rows, analyses := testutil.MixedEnvs(testutil.MixedTopologies[0].Rows)
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	own, other := testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")
	seen := 0
	for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other}) {
		_, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions(append(append(slices.Clone(order), rows...), analyses...))
		if err != nil {
			t.Fatal(err)
		}
		got := evaluate.BuildSupplyChainImpactFindings(append(append(slices.Clone(order), rows...), analyses...))
		f, ok := mixedFindingForRow(got, "row-n")
		if !ok {
			t.Fatalf("no finding on row-n: %s", findingtest.RepDirectSummary(got))
		}
		if f.Status != scfinding.SupplyChainImpactPossiblyAffected || f.MatchReason != version.SupplyChainVersionReasonMissingInstalled {
			t.Fatalf("row-n verdict %s/%s", f.Status, f.MatchReason)
		}
		if stats.OsRepresentativeOutcomes[evaluate.OsRepresentativeOutcomeKey{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeJoined}] != 1 {
			continue
		}
		seen++
		if !slices.Contains(f.EvidenceFactIDs, testutil.RepDirectOtherID) {
			t.Fatalf("order %s: row-n lost the other fact: %v", testutil.RepDirectOrderLabel(order), f.EvidenceFactIDs)
		}
	}
	if seen == 0 {
		t.Fatal("no order joined directly")
	}
}

// TestMixedVersionGroupCountsOnce wants one outcome count per group, however its rows split.
func TestMixedVersionGroupCountsOnce(t *testing.T) {
	t.Parallel()
	rows, analyses := testutil.MixedEnvs(testutil.MixedTopologies[0].Rows)
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	own, other := testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")
	for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other}) {
		_, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions(append(append(slices.Clone(order), rows...), analyses...))
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for v := range maps.Values(stats.OsRepresentativeOutcomes) {
			total += v
		}
		if total != 1 {
			t.Fatalf("order %s: outcomes %v, want one count", testutil.RepDirectOrderLabel(order), stats.OsRepresentativeOutcomes)
		}
	}
}

// assertMixedVersionedKeepsOther wants the other fact in the evidence of the versioned
// row, in every order where the group reached a direct finding.
func assertMixedVersionedKeepsOther(t *testing.T, own, other facts.Envelope, extra []facts.Envelope, rows []testutil.MixedRow) {
	t.Helper()
	envs, analyses := testutil.MixedEnvs(rows)
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	checked := 0
	for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, own, other}) {
		input := append(append(append(slices.Clone(order), envs...), analyses...), extra...)
		_, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions(slices.Clone(input))
		if err != nil {
			t.Fatal(err)
		}
		if stats.OsRepresentativeOutcomes[evaluate.OsRepresentativeOutcomeKey{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeJoined}] == 0 &&
			stats.OsRepresentativeOutcomes[evaluate.OsRepresentativeOutcomeKey{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeOtherAnchor}] == 0 {
			continue
		}
		got := evaluate.BuildSupplyChainImpactFindings(slices.Clone(input))
		if f, ok := mixedFindingForRow(got, "row-v"); ok {
			checked++
			if !slices.Contains(f.EvidenceFactIDs, testutil.RepDirectOtherID) {
				t.Fatalf("order %s: row-v evidence %v lost the other fact", testutil.RepDirectOrderLabel(order), f.EvidenceFactIDs)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no order reached a direct finding on row-v")
	}
}

// The four guards below keep the group whole where a row exists at the base or an anchor
// owns the finding.
func TestMixedRowsSpelledOSKeepsTheWholeGroup(t *testing.T) {
	t.Parallel()
	assertMixedVersionedKeepsOther(t, testutil.RepJoinOwnFact("os"), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "nvd", ""), nil, testutil.MixedTopologies[0].Rows)
}

func TestMixedRowsSpelledDpkgKeepsTheWholeGroup(t *testing.T) {
	t.Parallel()
	assertMixedVersionedKeepsOther(t, testutil.RepJoinOwnFact("dpkg"), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "nvd", "os"), nil, testutil.MixedTopologies[0].Rows)
}

func TestMixedRowsConsumerKeepsTheWholeGroup(t *testing.T) {
	t.Parallel()
	consume := []facts.Envelope{testutil.PackageConsumptionFactWithRange("consume-9990", testutil.RepJoinPackageID, "repository:r_9990", testutil.RepJoinVersion)}
	assertMixedVersionedKeepsOther(t, testutil.RepJoinOwnFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "nvd", "os"), consume, testutil.MixedTopologies[0].Rows)
}

func TestMixedRowsSBOMPathKeepsTheWholeGroup(t *testing.T) {
	t.Parallel()
	sbom := []facts.Envelope{
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component", "doc", testutil.RepJoinPackageID+"@"+testutil.RepJoinVersion, testutil.RepJoinPackageID, testutil.RepJoinVersion),
		testutil.SBOMAttachmentImpactFact("attachment", "doc", testutil.MixedDigestA),
		testutil.ContainerImageIdentityImpactFact("image", testutil.MixedDigestA, "repository:r_1"),
	}
	assertMixedVersionedKeepsOther(t, testutil.RepJoinOwnFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "nvd", "os"), sbom, testutil.MixedTopologies[0].Rows)
}

// TestMixedRowsSBOMPathDoesNotSplit keeps the split inside the no-SBOM-path branch (ruling
// 9990-f6, 2.3). A split above that check changes the answer for an SBOM-anchored group: a
// blank fact whose group has an SBOM path would gain a third finding in some orders, one
// more than the two the rows of the host earn. The finding of an anchored group exists at
// the base, so a slip here would add to a group the rule leaves alone (review 5, F9).
func TestMixedRowsSBOMPathDoesNotSplit(t *testing.T) {
	t.Parallel()
	envs, analyses := testutil.MixedEnvs(testutil.MixedTopologies[0].Rows)
	rest := append(append(envs, analyses...),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component", "doc", testutil.RepJoinPackageID+"@"+testutil.RepJoinVersion, testutil.RepJoinPackageID, testutil.RepJoinVersion),
		testutil.SBOMAttachmentImpactFact("attachment", "doc", testutil.MixedDigestA),
		testutil.ContainerImageIdentityImpactFact("image", testutil.MixedDigestA, "repository:r_1"))
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")}) {
		if got := evaluate.BuildSupplyChainImpactFindings(append(slices.Clone(order), rest...)); len(got) > 2 {
			t.Fatalf("order %s: %d findings, want at most 2: %s", testutil.RepDirectOrderLabel(order), len(got), findingtest.RepDirectSummary(got))
		}
	}
}

// TestMixedVersionRowsAuthorizedAgreesWithFleet wants the authorized path to read the
// versioned row as the fleet path does, with the rows in two targets and in one.
func TestMixedVersionRowsAuthorizedAgreesWithFleet(t *testing.T) {
	t.Parallel()
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	cve.Payload["source"], cve.Payload["advisory_id"] = "ubuntu", "USN-9990-1"
	own, other := testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")
	authority := []scfinding.AdvisoryAuthorityDependency{repJoinAuthority("ubuntu"), repJoinAuthority("osv")}
	scoped := []facts.Envelope{repJoinAdvisory(cve, "ubuntu"), repJoinAdvisory(own, "ubuntu"), repJoinAdvisory(other, "osv")}
	for _, order := range testutil.RepJoinPermutations(scoped) {
		targets := []evaluate.AuthorizedScanImpactEvidence{
			authorizedOSVTarget(0, order, authority, testutil.UbuntuCurl("22.04", testutil.RepJoinVersion)),
			authorizedOSVTarget(1, order, authority, testutil.UbuntuCurl("22.04", "")),
		}
		got, err := evaluate.BuildAuthorizedScanImpactFindings(nil, targets)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range got {
			if f.ObservedVersion == testutil.RepJoinVersion && (f.FixedVersion != "1.0-5" || f.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed) {
				t.Fatalf("order %s: %s", testutil.RepDirectOrderLabel(order), findingtest.RepDirectSummary([]scfinding.SupplyChainImpactFinding{f}))
			}
		}
		// One target that holds both rows: its index is not split by target.
		one := authorizedOSVTarget(0, order, authority, testutil.UbuntuCurl("22.04", testutil.RepJoinVersion))
		rowN := testutil.UbuntuCurl("22.04", "").Envelope()
		rowN.FactID, rowN.ScopeID, rowN.GenerationID = "row-n", one.OSPackages[0].ScopeID, one.OSPackages[0].GenerationID
		one.OSPackages = append(one.OSPackages, rowN)
		got, err = evaluate.BuildAuthorizedScanImpactFindings(nil, []evaluate.AuthorizedScanImpactEvidence{one})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range got {
			if f.ObservedVersion == testutil.RepJoinVersion && (f.FixedVersion != "1.0-5" || f.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed) {
				t.Fatalf("one target, order %s: %s", testutil.RepDirectOrderLabel(order), findingtest.RepDirectSummary([]scfinding.SupplyChainImpactFinding{f}))
			}
		}
	}
}

// TestVersionedRowBesideAVersionlessRowIsDecidedByTheFactsThatJoin is the review's F6
// test. Two images, one row has no version. The versioned row has no base row, so it is a
// row this change creates, and a fact that cannot join must not decide it.
func TestVersionedRowBesideAVersionlessRowIsDecidedByTheFactsThatJoin(t *testing.T) {
	t.Parallel()
	const digestV, digestN = "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "sha256:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	rowV := testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()
	rowV.FactID, rowV.ScopeID, rowV.GenerationID = "row-v", "image://v", "g-v"
	rowN := testutil.UbuntuCurl("22.04", "").Envelope()
	rowN.FactID, rowN.ScopeID, rowN.GenerationID = "row-n", "image://n", "g-n"
	rest := []facts.Envelope{
		rowV, rowN,
		testutil.ScannerWorkerAnalysisFact("image://v", "g-v", digestV, "registry.example/v@"+digestV),
		testutil.ScannerWorkerAnalysisFact("image://n", "g-n", digestN, "registry.example/n@"+digestN),
	}
	cve := testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5)
	wrong, orders := 0, 0
	for _, order := range testutil.RepJoinPermutations([]facts.Envelope{cve, testutil.RepJoinVendorFixFact(""), testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")}) {
		for _, finding := range evaluate.BuildSupplyChainImpactFindings(append(slices.Clone(order), rest...)) {
			if !slices.Contains(finding.EvidenceFactIDs, "row-v") {
				continue
			}
			orders++
			if finding.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed || finding.FixedVersion != "1.0-5" {
				wrong++
			}
		}
	}
	if orders == 0 {
		t.Fatalf("no finding on the versioned row")
	}
	if wrong > 0 {
		t.Fatalf("%d of %d orders read the fix of a fact that cannot join on the versioned row", wrong, orders)
	}
}

// TestMixedRowsWithdrawalAcrossTheRowSplit pins the liveness filter's second
// pass over the row split (ruling 9990-f6 5.1): the recursive classify call runs
// liveAdvisoryPackages again on each part, and that pass is idempotent there,
// so withdrawal moves nothing the split does not own.
func TestMixedRowsWithdrawalAcrossTheRowSplit(t *testing.T) {
	t.Parallel()
	rows, analyses := testutil.MixedEnvs(testutil.MixedTopologies[0].Rows)
	own := testutil.RepJoinVendorFixFact("")
	other := testutil.RepJoinOtherFact(testutil.RepDirectOtherID, "osv", "ubuntu")
	mkCVE := func(withdrawn bool, factID, source, advisory string) facts.Envelope {
		if withdrawn {
			return testutil.VulnerabilityCVEFactWithdrawn(factID, testutil.VendorLineCVE, source, advisory, 7.5, "HIGH", "2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z")
		}
		return testutil.VulnerabilityCVEFactWithProvenance(factID, testutil.VendorLineCVE, source, advisory, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
	}
	build := func(ownWithdrawn, otherWithdrawn bool, pkgs []facts.Envelope) []scfinding.SupplyChainImpactFinding {
		envs := append([]facts.Envelope{
			mkCVE(ownWithdrawn, "cve-own", "ubuntu", "USN-9990-1"),
			mkCVE(otherWithdrawn, "cve-other", "osv", "EXT-"+testutil.RepDirectOtherID),
		}, pkgs...)
		envs = append(envs, rows...)
		return evaluate.BuildSupplyChainImpactFindings(append(envs, analyses...))
	}
	byRow := func(t *testing.T, findings []scfinding.SupplyChainImpactFinding) map[string]scfinding.SupplyChainImpactFinding {
		t.Helper()
		out := map[string]scfinding.SupplyChainImpactFinding{}
		for _, r := range testutil.MixedTopologies[0].Rows {
			f, ok := mixedFindingForRow(findings, r.ID)
			if !ok {
				t.Fatalf("no finding on %s: %s", r.ID, findingtest.RepDirectSummary(findings))
			}
			out[r.ID] = f
		}
		if len(findings) != len(out) {
			t.Fatalf("findings = %d, want one per row: %s", len(findings), findingtest.RepDirectSummary(findings))
		}
		return out
	}
	pkgOrders := [][]facts.Envelope{{own, other}, {other, own}}

	// Withdrawing the only record that joins leaves nothing that anchors: the
	// blank ecosystem is outside the OS class the retraction rule covers
	// (9914-r5 limit 1.7a), so the withdrawn fact is dropped and the live fact
	// that cannot join yields no finding, in either fact order.
	for _, pkgs := range pkgOrders {
		if got := build(true, false, pkgs); len(got) != 0 {
			t.Fatalf("own withdrawn: findings = %d, want 0: %s", len(got), findingtest.RepDirectSummary(got))
		}
	}

	// Withdrawing the record that cannot join changes nothing but the name: the
	// live record decides both rows with no retraction shown, in either order.
	for _, pkgs := range pkgOrders {
		for id, f := range byRow(t, build(false, true, pkgs)) {
			if f.AdvisoryRetraction != nil {
				t.Fatalf("%s: retraction shown, want the live record's answer: %+v", id, f.AdvisoryRetraction)
			}
			if f.AdvisoryID != "USN-9990-1" || f.FixedVersion != "1.0-5" {
				t.Fatalf("%s: advisory %q fix %q, want the live record USN-9990-1/1.0-5", id, f.AdvisoryID, f.FixedVersion)
			}
		}
	}

	// Withdrawing both keeps both rows with the retraction shown. The versioned
	// row never carries the fact that cannot join; the verdicts match the live
	// baseline row for row. The versionless row's evidence still differs by fact
	// order there, which is #10034 item 1's class, so only the versioned row's
	// evidence is pinned.
	live := map[string]scfinding.SupplyChainImpactFinding{}
	for _, pkgs := range pkgOrders {
		for id, f := range byRow(t, build(false, false, pkgs)) {
			live[testutil.RepDirectOrderLabel(pkgs)+id] = f
		}
	}
	for _, pkgs := range pkgOrders {
		for id, f := range byRow(t, build(true, true, pkgs)) {
			if f.AdvisoryRetraction == nil {
				t.Fatalf("%s: no retraction shown, want both records withdrawn", id)
			}
			if want := live[testutil.RepDirectOrderLabel(pkgs)+id]; f.Status != want.Status || f.MatchReason != want.MatchReason {
				t.Fatalf("%s: verdict %s/%s, want the live baseline %s/%s", id, f.Status, f.MatchReason, want.Status, want.MatchReason)
			}
			if id == "row-v" && slices.Contains(f.EvidenceFactIDs, testutil.RepDirectOtherID) {
				t.Fatalf("versioned row carries the fact that cannot join: %v", f.EvidenceFactIDs)
			}
		}
	}
}
