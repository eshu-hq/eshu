// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestSupplyChainImageIdentityFromEnvelopeAndSingleSourceRepository(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:   "img-fact-1",
		FactKind: reducercontract.ContainerImageIdentityFactKind,
		Payload: map[string]any{
			"digest":                          "sha256:abcd",
			"image_ref":                       "ghcr.io/org/app:v1",
			"repository_id":                   "oci-registry://ghcr.io/org/app",
			"source_repository_ids":           []any{"repository:r_deploy", "repository:r_build"},
			"build_provenance_repository_ids": []any{"repository:r_build"},
			"outcome":                         "canonical",
			"canonical_writes":                2,
		},
	}
	got := SupplyChainImageIdentityFromEnvelope(env)
	if got.FactID != "img-fact-1" || got.Digest != "sha256:abcd" || got.ImageRef != "ghcr.io/org/app:v1" {
		t.Fatalf("decoded identity header = %+v", got)
	}
	if got.RepositoryID != "oci-registry://ghcr.io/org/app" || got.Outcome != "canonical" || got.CanonicalWrites != 2 {
		t.Fatalf("decoded identity metadata = %+v", got)
	}
	if !slices.Equal(got.SourceRepositoryIDs, []string{"repository:r_deploy", "repository:r_build"}) {
		t.Fatalf("SourceRepositoryIDs = %v", got.SourceRepositoryIDs)
	}
	// Single build-provenance repository resolves row-locally even when SourceRepositoryIDs has two entries.
	if repo := SingleSupplyChainImageSourceRepositoryID(got); repo != "repository:r_build" {
		t.Fatalf("SingleSupplyChainImageSourceRepositoryID = %q, want repository:r_build", repo)
	}

	// Ambiguous build provenance falls back to SourceRepositoryIDs when SourceRepositoryIDs is singleton,
	// and resolves to "" when SourceRepositoryIDs is also empty or ambiguous.
	fallbackToSource := SupplyChainImageIdentity{
		SourceRepositoryIDs:          []string{"repository:r_only"},
		buildProvenanceRepositoryIDs: []string{"repository:r_b1", "repository:r_b2"},
	}
	if repo := SingleSupplyChainImageSourceRepositoryID(fallbackToSource); repo != "repository:r_only" {
		t.Fatalf("fallback SingleSupplyChainImageSourceRepositoryID = %q, want repository:r_only", repo)
	}
	bothAmbiguous := SupplyChainImageIdentity{
		SourceRepositoryIDs:          []string{"repository:r_s1", "repository:r_s2"},
		buildProvenanceRepositoryIDs: []string{"repository:r_b1", "repository:r_b2"},
	}
	if repo := SingleSupplyChainImageSourceRepositoryID(bothAmbiguous); repo != "" {
		t.Fatalf("ambiguous SingleSupplyChainImageSourceRepositoryID = %q, want empty", repo)
	}
	if repo := SingleSupplyChainImageSourceRepositoryID(SupplyChainImageIdentity{}); repo != "" {
		t.Fatalf("empty SingleSupplyChainImageSourceRepositoryID = %q, want empty", repo)
	}
}

func TestSupplyChainImageIdentityAnchorTierAndPreferOrder(t *testing.T) {
	t.Parallel()

	tierASmall := SupplyChainImageIdentity{
		FactID:              "a-tier0",
		SourceRepositoryIDs: []string{"repository:r_source"},
	}
	tierALarge := SupplyChainImageIdentity{
		FactID:              "z-tier0",
		SourceRepositoryIDs: []string{"repository:r_source"},
	}
	tierBSmall := SupplyChainImageIdentity{
		FactID:                       "a-tier1",
		SourceRepositoryIDs:          []string{"repository:r_source", "repository:r_other"},
		buildProvenanceRepositoryIDs: []string{"repository:r_source"},
	}
	tierBLarge := SupplyChainImageIdentity{
		FactID:                       "z-tier1",
		buildProvenanceRepositoryIDs: []string{"repository:r_only_build"},
	}
	tierCSmall := SupplyChainImageIdentity{
		FactID:              "a-tier2",
		SourceRepositoryIDs: []string{"repository:r_one", "repository:r_two"},
	}
	tierCLarge := SupplyChainImageIdentity{
		FactID: "z-tier2",
	}

	if got := SupplyChainImageIdentityAnchorTier(tierASmall); got != 0 {
		t.Fatalf("Tier A row anchor tier = %d, want 0", got)
	}
	if got := SupplyChainImageIdentityAnchorTier(tierBSmall); got != 1 {
		t.Fatalf("Tier B (ambiguous source + single build) anchor tier = %d, want 1", got)
	}
	if got := SupplyChainImageIdentityAnchorTier(tierBLarge); got != 1 {
		t.Fatalf("Tier B (empty source + single build) anchor tier = %d, want 1", got)
	}
	if got := SupplyChainImageIdentityAnchorTier(tierCSmall); got != 2 {
		t.Fatalf("Tier C (ambiguous source) anchor tier = %d, want 2", got)
	}
	if got := SupplyChainImageIdentityAnchorTier(tierCLarge); got != 2 {
		t.Fatalf("Tier C (empty) anchor tier = %d, want 2", got)
	}

	// Cross-tier precedence: Tier A (even with "z-" FactID) beats Tier B ("a-" FactID),
	// and Tier B ("z-" FactID) beats Tier C ("a-" FactID), in both argument orders.
	if got := PreferSupplyChainImageIdentity(tierBSmall, tierALarge); got.FactID != tierALarge.FactID {
		t.Fatalf("Prefer(tierB, tierA) = %q, want %q", got.FactID, tierALarge.FactID)
	}
	if got := PreferSupplyChainImageIdentity(tierALarge, tierBSmall); got.FactID != tierALarge.FactID {
		t.Fatalf("Prefer(tierA, tierB) = %q, want %q", got.FactID, tierALarge.FactID)
	}
	if got := PreferSupplyChainImageIdentity(tierCSmall, tierBLarge); got.FactID != tierBLarge.FactID {
		t.Fatalf("Prefer(tierC, tierB) = %q, want %q", got.FactID, tierBLarge.FactID)
	}
	if got := PreferSupplyChainImageIdentity(tierBLarge, tierCSmall); got.FactID != tierBLarge.FactID {
		t.Fatalf("Prefer(tierB, tierC) = %q, want %q", got.FactID, tierBLarge.FactID)
	}

	// Same-tier tie-breaks: smaller FactID must win across every tier in both orders.
	sameTierPairs := []struct {
		name         string
		small, large SupplyChainImageIdentity
	}{
		{"tier A", tierASmall, tierALarge},
		{"tier B", tierBSmall, tierBLarge},
		{"tier C", tierCSmall, tierCLarge},
	}
	for _, tc := range sameTierPairs {
		if got := PreferSupplyChainImageIdentity(tc.large, tc.small); got.FactID != tc.small.FactID {
			t.Fatalf("%s Prefer(large, small) = %q, want %q", tc.name, got.FactID, tc.small.FactID)
		}
		if got := PreferSupplyChainImageIdentity(tc.small, tc.large); got.FactID != tc.small.FactID {
			t.Fatalf("%s Prefer(small, large) = %q, want %q", tc.name, got.FactID, tc.small.FactID)
		}
	}
}

func TestBestSupplyChainImageIdentitiesByDigestSkipsBlankAndFoldsDeterministically(t *testing.T) {
	t.Parallel()

	const (
		digestOne = "sha256:aaaa000000000000000000000000000000000000000000000000000000000001"
		digestTwo = "sha256:bbbb000000000000000000000000000000000000000000000000000000000002"
		repoMajor = "repository:r_majority"
		repoMinor = "repository:r_minority"
		v2Format  = identity.ContainerImageIdentityFormatImageRef
	)

	envelopes := []facts.Envelope{
		{
			FactID:   "ignored-kind",
			FactKind: "vulnerability.os_package",
			Payload:  map[string]any{"digest": digestOne},
		},
		testImageIdentityEnvelope("blank-digest", "scope:blank", "gen:1", "", "ghcr.io/org/app:blank", v2Format, []string{repoMajor}, nil),
		testImageIdentityEnvelope("a-minor", "scope:minor", "gen:1", digestOne, "ghcr.io/org/app:1", v2Format, []string{repoMinor}, nil),
		testImageIdentityEnvelope("m-major-1", "scope:maj1", "gen:1", digestOne, "ghcr.io/org/app:2", v2Format, []string{repoMajor}, nil),
		testImageIdentityEnvelope("z-major-2", "scope:maj2", "gen:1", digestOne, "ghcr.io/org/app:3", v2Format, []string{repoMajor}, nil),
		testImageIdentityEnvelope("only-two", "scope:two", "gen:1", digestTwo, "ghcr.io/org/other:1", v2Format, []string{repoMinor}, nil),
	}

	reversed := slices.Clone(envelopes)
	slices.Reverse(reversed)

	for idx, batch := range [][]facts.Envelope{envelopes, reversed} {
		winners := BestSupplyChainImageIdentitiesByDigest(batch)
		if _, hasBlank := winners[""]; hasBlank {
			t.Fatalf("order %d: blank digest must be skipped, got %+v", idx, winners[""])
		}
		if len(winners) != 2 {
			t.Fatalf("order %d: len(winners) = %d, want 2 (%+v)", idx, len(winners), winners)
		}
		if got := SingleSupplyChainImageSourceRepositoryID(winners[digestOne]); got != repoMajor {
			t.Fatalf("order %d: digestOne winner repo = %q, want %q", idx, got, repoMajor)
		}
		if winners[digestOne].FactID != "m-major-1" {
			t.Fatalf("order %d: digestOne winner FactID = %q, want m-major-1", idx, winners[digestOne].FactID)
		}
		if winners[digestTwo].FactID != "only-two" {
			t.Fatalf("order %d: digestTwo winner FactID = %q, want only-two", idx, winners[digestTwo].FactID)
		}
	}
}
