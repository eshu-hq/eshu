// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// RED for the #9914 dpkg-spelling limit tracked in #10034: OS spellings
// outside the vendor-class set ("dpkg") get neither the 9914-r5
// retraction-anchor rule nor the N1/N2 record rules, because
// osPackageClassEcosystem does not know the spelling. A "dpkg"-ecosystem
// group must read exactly as its "os" twin: the withdrawn record names the
// finding with its retraction shown.

// dpkgRecordFact is recordOSFact spelled "dpkg".
func dpkgRecordFact(id, source, advisory, line, version string, fix ...any) facts.Envelope {
	envelope := testutil.RecordOSFact(id, source, advisory, line, version, fix...)
	envelope.Payload["ecosystem"] = "dpkg"
	return envelope
}

// TestDpkgSpellingReadsTheOSRetractionRule pins the limit: a withdrawn USN
// beside a live NVD cve-only record, all facts spelled dpkg, reads the N2
// answer (vendor naming with retraction), not the language-class answer.
func TestDpkgSpellingReadsTheOSRetractionRule(t *testing.T) {
	t.Parallel()
	dpkg := func(id string, fix ...any) facts.Envelope {
		return dpkgRecordFact(id, "ubuntu", testutil.RecordVendor, testutil.RecordHostLine, testutil.RecordVersion, fix...)
	}
	withdrawn := testutil.RecordWithdrawn("cve-own", "ubuntu", testutil.RecordVendor)
	liveNVD := testutil.RecordLive("nvd", "nvd", testutil.RecordCVE)
	row := []facts.Envelope{withdrawn, liveNVD, testutil.RecordHost(), dpkg("a", "1.0-5"), dpkg("b", "1.0-6")}
	twin := []facts.Envelope{withdrawn, liveNVD, testutil.RecordHost(), testutil.RecordVendorFact("a", testutil.RecordHostLine, testutil.RecordVersion, "1.0-5")}

	control := findingtest.OneRecordFinding(t, scevaluate.BuildSupplyChainImpactFindings(slices.Clone(twin)))
	if control.AdvisoryID != testutil.RecordVendor || control.AdvisoryRetraction == nil {
		t.Fatalf("control = %q retraction %#v, want %q with a retraction", control.AdvisoryID, control.AdvisoryRetraction, testutil.RecordVendor)
	}
	for _, order := range testutil.EveryOrder(row) {
		got := findingtest.OneRecordFinding(t, scevaluate.BuildSupplyChainImpactFindings(order))
		findingtest.AssertRetractedOffersNoFix(t, []scfinding.SupplyChainImpactFinding{got})
		if got.AdvisoryID != testutil.RecordVendor || got.AdvisoryRetraction == nil {
			t.Fatalf("order %s: advisory/retraction = %q/%#v, want %q with a retraction",
				testutil.RepDirectOrderLabel(order), got.AdvisoryID, got.AdvisoryRetraction, testutil.RecordVendor)
		}
		if got.Status != control.Status || got.MatchReason != control.MatchReason {
			t.Errorf("order %s: status/reason = %s/%s, control %s/%s", testutil.RepDirectOrderLabel(order),
				got.Status, got.MatchReason, control.Status, control.MatchReason)
		}
	}
}

// TestDpkgSpellingKeepsTheRetractionAnchor pins the r5 half: when only the
// retracted record anchors the finding, the dpkg group reads the retracted
// record's finding with the retraction shown, as the "os" twin does.
func TestDpkgSpellingKeepsTheRetractionAnchor(t *testing.T) {
	t.Parallel()
	liveExt := testutil.RecordLive("cve-other", "nvd", "EXT-1")
	livePkg := dpkgRecordFact("affected-other", "nvd", "EXT-1", testutil.RecordHostLine, testutil.RecordVersion, "1.0-2")
	livePkg.Payload["ecosystem"] = "os"
	row := []facts.Envelope{
		testutil.RecordWithdrawn("cve-own", "ubuntu", testutil.RecordVendor), liveExt, livePkg, testutil.RecordHost(),
		dpkgRecordFact("a", "ubuntu", testutil.RecordVendor, testutil.RecordHostLine, testutil.RecordVersion, "1.0-5"),
		dpkgRecordFact("b", "ubuntu", testutil.RecordVendor, testutil.RecordHostLine, testutil.RecordVersion, "1.0-6"),
	}
	var first []scfinding.SupplyChainImpactFinding
	for _, order := range testutil.EveryOrder(row) {
		findings := scevaluate.BuildSupplyChainImpactFindings(order)
		got := findingtest.OneRecordFinding(t, findings)
		findingtest.AssertRetractedOffersNoFix(t, findings)
		if first == nil {
			first = findings
		}
		if got.AdvisoryID != testutil.RecordVendor || got.AdvisoryRetraction == nil {
			t.Fatalf("order %s: advisory/retraction = %q/%#v, want %q with a retraction",
				testutil.RepDirectOrderLabel(order), got.AdvisoryID, got.AdvisoryRetraction, testutil.RecordVendor)
		}
	}
}
