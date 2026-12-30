// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestRepresentativeBuilders(t *testing.T) {
	t.Parallel()

	if len(MixedDigestA) != len("sha256:")+64 || !strings.HasPrefix(MixedDigestA, "sha256:") {
		t.Fatalf("MixedDigestA = %q, want a sha256 digest", MixedDigestA)
	}
	if MixedDigestA == MixedDigestB || MixedDigestB == MixedDigestC {
		t.Fatal("mixed digests must be distinct")
	}
	if got := MixedHexDigest('f'); !strings.Contains(got, "ffff") {
		t.Fatalf("MixedHexDigest('f') = %q", got)
	}
	if len(MixedTopologies) == 0 {
		t.Fatal("MixedTopologies is empty")
	}
	rows := []MixedRow{{ID: "row-1", Ver: RepJoinVersion, Scope: "a", Digest: MixedDigestA}}
	envs, analyses := MixedEnvs(rows)
	if len(envs) == 0 {
		t.Fatal("MixedEnvs returned no fact envelopes")
	}
	_ = analyses

	own := RepJoinOwnFact("deb")
	if own.FactID == "" || own.Payload["affected_versions"] == nil {
		t.Fatalf("RepJoinOwnFact = %+v, want an affected-versions fixture", own)
	}
	vendorFix := RepJoinVendorFixFact("deb")
	if vendorFix.FactID == "" || vendorFix.Payload["fixed_versions"] == nil {
		t.Fatalf("RepJoinVendorFixFact = %+v, want a fixed-versions fixture", vendorFix)
	}
	other := RepJoinOtherFact(RepDirectOtherID, "osv", "deb")
	if other.FactID != RepDirectOtherID {
		t.Fatalf("RepJoinOtherFact FactID = %q, want %q", other.FactID, RepDirectOtherID)
	}
	noPURL := RepJoinNoPURLFact(RepJoinPackageID)
	if noPURL.FactKind == "" {
		t.Fatalf("RepJoinNoPURLFact incomplete: %+v", noPURL)
	}

	perms := RepJoinPermutations([]facts.Envelope{{FactID: "a"}, {FactID: "b"}})
	if len(perms) != 2 {
		t.Fatalf("RepJoinPermutations(2) = %d, want 2", len(perms))
	}
	if label := RepDirectOrderLabel([]facts.Envelope{{FactID: "a"}}); label == "" {
		t.Fatal("RepDirectOrderLabel returned empty")
	}
}
