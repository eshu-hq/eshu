// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import "testing"

func TestRetractionFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "RecordConsumer", RecordConsumer(), "use")
	host := RecordHost()
	if host.FactKind == "" || len(host.Payload) == 0 {
		t.Fatalf("RecordHost incomplete: %+v", host)
	}
	mustEnvelope(t, "RecordLive", RecordLive("live-1", "osv", RecordOSV), "live-1")
	mustEnvelope(t, "RecordRejected", RecordRejected("rej-1", "osv", RecordOSV), "rej-1")
	mustEnvelope(t, "RecordWithdrawn", RecordWithdrawn("wd-1", "osv", RecordOSV), "wd-1")
	mustEnvelope(t, "RecordNPMFact", RecordNPMFact("npm-1", RecordVendor, RecordVersion, "1.0-4"), "npm-1")
	mustEnvelope(t, "RecordOSFact", RecordOSFact("os-1", "ubuntu", RecordVendor, RecordHostLine, RecordVersion, "1.0-4"), "os-1")
	mustEnvelope(t, "RecordVendorFact", RecordVendorFact("ven-1", RecordHostLine, RecordVersion, "1.0-4"), "ven-1")
	mustEnvelope(t, "QuarantinedCVEFact", QuarantinedCVEFact("q-1", RecordCVE, "osv", RecordOSV), "q-1")
	mustEnvelope(t, "RetractionCVEFact",
		RetractionCVEFact("ret-1", RecordCVE, "nvd", RecordCVE, "rejected", RecordGHSA), "ret-1")
	mustEnvelope(t, "NewestCopyCVE",
		NewestCopyCVE("nc-1", "scope-1", RecordCVE, "osv", RecordOSV, 9.8,
			"2026-01-02T00:00:00Z", "", ""), "nc-1")
	mustEnvelope(t, "NewestCopyProduct",
		NewestCopyProduct("ncp-1", "scope-1", RecordCVE, ImpactProductCriteria, ImpactMatchCriteriaID), "ncp-1")

	evidence := RetractionPackageEvidence(RecordCVE, "osv", RecordOSV)
	if len(evidence) == 0 {
		t.Fatal("RetractionPackageEvidence returned no envelopes")
	}
	anchors := NewestCopyProductAnchors(ImpactProductCriteria)
	if len(anchors) == 0 {
		t.Fatal("NewestCopyProductAnchors returned no envelopes")
	}
}
