// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	chain "github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// RED for the live-record-with-consumer limit tracked in #10034: a live
// record whose only anchor is a consuming repository takes the whole group,
// so a host row the retracted record joins reads no finding. The consumer
// says the package is depended upon, but it does not speak to the scanned
// row: against a retracted record that joins the row, the row wins and the
// finding is the retracted record's, with the retraction shown. (The
// retracted side already counts only a joined row or an SBOM path; the live
// side must not count more.)

// TestLiveConsumerDoesNotBeatARetractedRowJoin pins the limit: the withdrawn
// USN joins the host row, the live DEBIAN record joins nothing but carries a
// consuming repository. The host reads the retracted USN with its retraction,
// in every fact order.
func TestLiveConsumerDoesNotBeatARetractedRowJoin(t *testing.T) {
	t.Parallel()
	// The live record shares the CVE and the package id, so one group holds
	// both records; its affected fact names the Debian vendor and joins no
	// Ubuntu row, and its only anchor is the consuming repository.
	liveCVEFact := func() facts.Envelope {
		return testutil.VulnerabilityCVEFactWithProvenance("cve-live", testutil.RecordCVE, "debian", "DSA-9990-1", 7.5, "", "HIGH", "2026-10-01T00:00Z")
	}
	liveAffected := func() facts.Envelope {
		return facts.Envelope{FactID: "affected-live", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
			"cve_id": testutil.RecordCVE, "advisory_id": "DSA-9990-1", "source": "debian",
			"ecosystem": "deb", "package_id": testutil.RecordPackage, "package_name": "curl",
			"purl":              "pkg:deb/debian/curl?arch=amd64&distro=debian-12",
			"affected_versions": []any{"7.88.1-10"},
		}}
	}
	consumer := func() facts.Envelope {
		return testutil.PackageConsumptionFactWithRange("use-live", testutil.RecordPackage, "repository:r_live", "7.88.1-10")
	}
	row := func() []facts.Envelope {
		return []facts.Envelope{
			testutil.RecordWithdrawn("cve-own", "ubuntu", testutil.RecordVendor),
			liveCVEFact(), liveAffected(), consumer(),
			testutil.RecordHost(),
			testutil.RecordVendorFact("a", testutil.RecordHostLine, testutil.RecordVersion, "1.0-5"),
			testutil.RecordVendorFact("b", testutil.RecordHostLine, testutil.RecordVersion, "1.0-6"),
		}
	}
	var first []scfinding.SupplyChainImpactFinding
	for _, order := range testutil.EveryOrder(row()) {
		findings := scevaluate.BuildSupplyChainImpactFindings(order)
		got := findingtest.OneRecordFinding(t, findings)
		findingtest.AssertRetractedOffersNoFix(t, findings)
		if first == nil {
			first = findings
		} else if findingtest.RepDirectSummary(findings) != findingtest.RepDirectSummary(first) {
			t.Fatalf("order %s reads %s, want %s", testutil.RepDirectOrderLabel(order), findingtest.RepDirectSummary(findings), findingtest.RepDirectSummary(first))
		}
		if got.AdvisoryID != testutil.RecordVendor || got.AdvisoryRetraction == nil {
			t.Fatalf("order %s: advisory/retraction = %q/%#v, want %q with a retraction",
				testutil.RepDirectOrderLabel(order), got.AdvisoryID, got.AdvisoryRetraction, testutil.RecordVendor)
		}
	}
}
