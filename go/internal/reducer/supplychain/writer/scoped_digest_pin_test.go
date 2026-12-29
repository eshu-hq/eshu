// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// TestScopedWriteKeepsSameScopeDigests pins the D7 differential premise
// (#10972): for the same finding on the same scope, a scoped write and a full
// write build identical typed payloads, so both the content digest and the
// identity digest match. The stamp filters which findings reach the
// transaction but never rewrites a kept finding: writer.go computes both
// digests from supplyChainImpactTypedPayload, and neither digest zeroes the
// scope id, so changing only the scope id changes both digests — which is why
// the cross-scope live differential redacts both.
func TestScopedWriteKeepsSameScopeDigests(t *testing.T) {
	t.Parallel()

	kept := finding.SupplyChainImpactFinding{
		CVEID: "CVE-2026-9001", PackageID: "pkg-a",
		PURL: "pkg:npm/a@1.0.0", ObservedVersion: "1.0.0",
		Status: finding.SupplyChainImpactAffectedExact,
	}
	dropped := finding.SupplyChainImpactFinding{
		CVEID: "CVE-2026-9002", PackageID: "pkg-b",
		PURL: "pkg:npm/b@2.0.0", ObservedVersion: "2.0.0",
		Status: finding.SupplyChainImpactAffectedExact,
	}
	base := SupplyChainImpactWrite{
		IntentID: "intent-1", ScopeID: "scope:s", GenerationID: "gen",
		SourceSystem: "synthetic", Cause: "differential",
		Findings:     []finding.SupplyChainImpactFinding{kept, dropped},
		FencingToken: 7,
	}
	scoped := base
	scoped.ScopedCVEIDs = []string{"CVE-2026-9001"}

	filtered := FilterSupplyChainImpactFindingsForScope(scoped)
	if !reflect.DeepEqual(filtered, []finding.SupplyChainImpactFinding{kept}) {
		t.Fatalf("scoped filter kept %+v, want exactly the stamped finding unchanged", filtered)
	}

	fullPayload := SupplyChainImpactTypedPayload(base, kept)
	scopedPayload := SupplyChainImpactTypedPayload(scoped, kept)
	fullContent, scopedContent := ContentDigestOf(fullPayload), ContentDigestOf(scopedPayload)
	fullIdentity, scopedIdentity := IdentityDigestOf(fullPayload), IdentityDigestOf(scopedPayload)
	if fullContent == "" || fullIdentity == "" {
		t.Fatal("empty digest: the pin would pass vacuously")
	}
	if fullContent != scopedContent {
		t.Errorf("content digest differs for the same finding on the same scope: full=%s scoped=%s", fullContent, scopedContent)
	}
	if fullIdentity != scopedIdentity {
		t.Errorf("identity digest differs for the same finding on the same scope: full=%s scoped=%s", fullIdentity, scopedIdentity)
	}

	otherScope := scoped
	otherScope.ScopeID = "scope:other"
	moved := SupplyChainImpactTypedPayload(otherScope, kept)
	if ContentDigestOf(moved) == scopedContent {
		t.Error("changing only the scope id left the content digest unchanged: the live differential would compare pass identity as truth")
	}
	if IdentityDigestOf(moved) == scopedIdentity {
		t.Error("changing only the scope id left the identity digest unchanged: the live differential would compare pass identity as truth")
	}
}

// TestScopedDigestPinIsSensitiveToKeptFindingMutation is the seeded check for
// the pin above: a mutation of the scoped path that alters a kept finding
// must break the digest equality, so the pin cannot pass vacuously.
func TestScopedDigestPinIsSensitiveToKeptFindingMutation(t *testing.T) {
	t.Parallel()

	kept := finding.SupplyChainImpactFinding{
		CVEID: "CVE-2026-9001", PackageID: "pkg-a",
		PURL: "pkg:npm/a@1.0.0", ObservedVersion: "1.0.0",
		Status: finding.SupplyChainImpactAffectedExact,
	}
	write := SupplyChainImpactWrite{
		IntentID: "intent-1", ScopeID: "scope:s", GenerationID: "gen",
		SourceSystem: "synthetic", Cause: "differential",
		Findings:     []finding.SupplyChainImpactFinding{kept},
		ScopedCVEIDs: []string{"CVE-2026-9001"},
		FencingToken: 7,
	}
	want := SupplyChainImpactTypedPayload(write, kept)
	wantContent, wantIdentity := ContentDigestOf(want), IdentityDigestOf(want)

	mutated := kept
	mutated.ObservedVersion = "1.0.1"
	got := SupplyChainImpactTypedPayload(write, mutated)
	if ContentDigestOf(got) == wantContent {
		t.Error("mutating a kept finding left the content digest unchanged: the pin would miss a filter or payload-build mutation")
	}
	if IdentityDigestOf(got) == wantIdentity {
		t.Error("mutating a kept finding left the identity digest unchanged: the pin would miss a filter or payload-build mutation")
	}
}
