// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"maps"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	chain "github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// RED for #10034 item 3: the join needs an outcome for an identity that can
// meet no installed row. An os:// package id with no purl names no purl key,
// and rows key by purl, so the identity can never meet a row. That is not
// "the package is not on any scanned host" (no_installed_row): the row could
// exist and the identity still could not meet it. The group yields no finding
// either way, but the outcome tells the operator which one it was.

// TestUnmeetableIdentityCountsItsOwnOutcome is the RED proof: an os://
// identity with no purl against purl-keyed rows counts no_joinable_identity,
// not no_installed_row.
func TestUnmeetableIdentityCountsItsOwnOutcome(t *testing.T) {
	t.Parallel()
	findings, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5),
		testutil.RepJoinNoPURLFact("os://ubuntu/curl"),
		testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope(),
	})
	if err != nil {
		t.Fatalf("build findings: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %d, want 0: %#v", len(findings), findings)
	}
	want := map[evaluate.OsRepresentativeOutcomeKey]int{{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeNoJoinableIdentity}: 1}
	if !maps.Equal(stats.OsRepresentativeOutcomes, want) {
		t.Fatalf("outcomes = %v, want %v", stats.OsRepresentativeOutcomes, want)
	}
}

// TestKeylessIdentityCountsItsOwnOutcome pins the degenerate end: a fact with
// neither package id nor purl names no lookup key at all, so it counts the
// same outcome.
func TestKeylessIdentityCountsItsOwnOutcome(t *testing.T) {
	t.Parallel()
	keyless := facts.Envelope{FactID: "affected-keyless", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
		"cve_id": testutil.VendorLineCVE, "advisory_id": "USN-9990-1", "source": "ubuntu",
		"ecosystem": "os", "package_name": "curl",
	}}
	findings, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5),
		keyless,
		testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope(),
	})
	if err != nil {
		t.Fatalf("build findings: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %d, want 0: %#v", len(findings), findings)
	}
	want := map[evaluate.OsRepresentativeOutcomeKey]int{{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeNoJoinableIdentity}: 1}
	if !maps.Equal(stats.OsRepresentativeOutcomes, want) {
		t.Fatalf("outcomes = %v, want %v", stats.OsRepresentativeOutcomes, want)
	}
}
