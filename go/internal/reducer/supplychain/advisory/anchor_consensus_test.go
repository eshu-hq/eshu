// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func testImageIdentityEnvelope(
	factID string,
	scopeID string,
	generationID string,
	digest string,
	imageRef string,
	identityFormat string,
	sourceRepoIDs []string,
	buildRepoIDs []string,
) facts.Envelope {
	payload := map[string]any{
		"digest":        digest,
		"image_ref":     imageRef,
		"repository_id": "oci-registry://ghcr.io/example/service",
	}
	if identityFormat != "" {
		payload["identity_format"] = identityFormat
	}
	if len(sourceRepoIDs) > 0 {
		raw := make([]any, len(sourceRepoIDs))
		for i, id := range sourceRepoIDs {
			raw[i] = id
		}
		payload["source_repository_ids"] = raw
	}
	if len(buildRepoIDs) > 0 {
		raw := make([]any, len(buildRepoIDs))
		for i, id := range buildRepoIDs {
			raw[i] = id
		}
		payload["build_provenance_repository_ids"] = raw
	}
	return facts.Envelope{
		FactID:       factID,
		FactKind:     reducercontract.ContainerImageIdentityFactKind,
		ScopeID:      scopeID,
		GenerationID: generationID,
		Payload:      payload,
	}
}

func TestBuildSupplyChainImageIdentityConsensusSkipsIneligibleAndCountsTiers(t *testing.T) {
	t.Parallel()

	const (
		digest   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		repoA    = "repository:r_alpha"
		repoB    = "repository:r_beta"
		v2Format = containerimage.ContainerImageIdentityFormatImageRef
	)

	envelopes := []facts.Envelope{
		{
			FactID:   "unrelated-kind",
			FactKind: "vulnerability.cve",
			Payload: map[string]any{
				"digest":                digest,
				"source_repository_ids": []any{repoA},
			},
		},
		testImageIdentityEnvelope("empty-digest", "scope:empty", "gen:1", "", "ghcr.io/example/service:1", v2Format, []string{repoA}, nil),
		testImageIdentityEnvelope("ambiguous-tier-c", "scope:ambig", "gen:1", digest, "ghcr.io/example/service:2", v2Format, []string{repoA, repoB}, nil),
		testImageIdentityEnvelope("tier-a-1", "scope:a1", "gen:1", digest, "ghcr.io/example/service:3", v2Format, []string{repoA}, nil),
		testImageIdentityEnvelope("tier-a-2", "scope:a2", "gen:1", digest, "ghcr.io/example/service:4", v2Format, []string{repoA}, nil),
		testImageIdentityEnvelope("tier-b-1", "scope:b1", "gen:1", digest, "ghcr.io/example/service:5", v2Format, []string{repoA, repoB}, []string{repoB}),
	}

	counts := BuildSupplyChainImageIdentityConsensus(envelopes)
	if len(counts) != 2 {
		t.Fatalf("consensus bucket count = %d, want 2 (got %+v)", len(counts), counts)
	}
	for key := range counts {
		if key.digest == "" {
			t.Fatalf("empty digest must never enter consensus map: %+v", counts)
		}
	}
	if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 0, repositoryID: repoA}]; got != 2 {
		t.Fatalf("tier A count for %s = %d, want 2", repoA, got)
	}
	if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 1, repositoryID: repoB}]; got != 1 {
		t.Fatalf("tier B count for %s = %d, want 1", repoB, got)
	}
}

func TestBuildSupplyChainImageIdentityConsensusLogicalDedupePrefersV2AndSmallerFactID(t *testing.T) {
	t.Parallel()

	const (
		digest    = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
		repoV2    = "repository:r_v2"
		repoOld   = "repository:r_legacy"
		repoSmall = "repository:r_small_fact"
		repoLarge = "repository:r_large_fact"
		v2Format  = containerimage.ContainerImageIdentityFormatImageRef
	)

	// Legacy has the smaller FactID ("a-legacy") while v2 has "z-v2": v2 must
	// still win for the shared logical key (scope:cutover, gen:1, ref, digest).
	legacy := testImageIdentityEnvelope("a-legacy", "scope:cutover", "gen:1", digest, "ghcr.io/example/cutover:1", "", []string{repoOld}, nil)
	v2 := testImageIdentityEnvelope("z-v2", "scope:cutover", "gen:1", digest, "ghcr.io/example/cutover:1", v2Format, []string{repoV2}, nil)

	// Same-format duplicate for one logical key: smaller FactID must win
	// regardless of envelope arrival order.
	sameFormatSmall := testImageIdentityEnvelope("fact-a", "scope:tie", "gen:1", digest, "ghcr.io/example/tie:1", v2Format, []string{repoSmall}, nil)
	sameFormatLarge := testImageIdentityEnvelope("fact-z", "scope:tie", "gen:1", digest, "ghcr.io/example/tie:1", v2Format, []string{repoLarge}, nil)

	// Standalone legacy row with no v2 counterpart must be retained.
	legacyOnly := testImageIdentityEnvelope("legacy-only", "scope:legacy-only", "gen:1", digest, "ghcr.io/example/legacy:1", "", []string{repoV2}, nil)

	orders := [][]facts.Envelope{
		{legacy, v2, sameFormatSmall, sameFormatLarge, legacyOnly},
		{v2, legacy, sameFormatLarge, sameFormatSmall, legacyOnly},
	}
	for idx, batch := range orders {
		counts := BuildSupplyChainImageIdentityConsensus(batch)
		if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 0, repositoryID: repoV2}]; got != 2 {
			t.Fatalf("order %d: repoV2 count = %d, want 2 (v2 cutover winner + legacy-only row)", idx, got)
		}
		if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 0, repositoryID: repoOld}]; got != 0 {
			t.Fatalf("order %d: superseded legacy repo count = %d, want 0", idx, got)
		}
		if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 0, repositoryID: repoSmall}]; got != 1 {
			t.Fatalf("order %d: smaller-FactID repo count = %d, want 1", idx, got)
		}
		if got := counts[SupplyChainImageIdentityConsensusKey{digest: digest, tier: 0, repositoryID: repoLarge}]; got != 0 {
			t.Fatalf("order %d: larger-FactID repo count = %d, want 0", idx, got)
		}
	}
}

func TestPreferSupplyChainImageIdentityConsensusAllBranches(t *testing.T) {
	t.Parallel()

	const (
		digest    = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
		repoAlpha = "repository:r_alpha"
		repoBeta  = "repository:r_beta"
	)

	// 1. Cross-tier: Tier A beats Tier B even when Tier B has smaller FactID and higher count.
	tierA := SupplyChainImageIdentity{FactID: "z-tier-a", Digest: digest, SourceRepositoryIDs: []string{repoBeta}}
	tierB := SupplyChainImageIdentity{
		FactID:                       "a-tier-b",
		Digest:                       digest,
		SourceRepositoryIDs:          []string{repoAlpha, repoBeta},
		buildProvenanceRepositoryIDs: []string{repoAlpha},
	}
	crossConsensus := map[SupplyChainImageIdentityConsensusKey]int{
		{digest: digest, tier: 0, repositoryID: repoBeta}:  1,
		{digest: digest, tier: 1, repositoryID: repoAlpha}: 10,
	}
	if got := PreferSupplyChainImageIdentityConsensus(tierA, tierB, crossConsensus); got.FactID != tierA.FactID {
		t.Fatalf("cross-tier (A, B) = %q, want %q", got.FactID, tierA.FactID)
	}
	if got := PreferSupplyChainImageIdentityConsensus(tierB, tierA, crossConsensus); got.FactID != tierA.FactID {
		t.Fatalf("cross-tier (B, A) = %q, want %q", got.FactID, tierA.FactID)
	}

	// 2. Same tier, same repository: defers to smaller FactID.
	sameRepoSmall := SupplyChainImageIdentity{FactID: "a-same", Digest: digest, SourceRepositoryIDs: []string{repoAlpha}}
	sameRepoLarge := SupplyChainImageIdentity{FactID: "z-same", Digest: digest, SourceRepositoryIDs: []string{repoAlpha}}
	if got := PreferSupplyChainImageIdentityConsensus(sameRepoLarge, sameRepoSmall, nil); got.FactID != "a-same" {
		t.Fatalf("same-repo (large, small) = %q, want a-same", got.FactID)
	}
	if got := PreferSupplyChainImageIdentityConsensus(sameRepoSmall, sameRepoLarge, nil); got.FactID != "a-same" {
		t.Fatalf("same-repo (small, large) = %q, want a-same", got.FactID)
	}

	// 3. Same tier (Tier C), unresolved repositories: defers to smaller FactID.
	unresolvedSmall := SupplyChainImageIdentity{FactID: "a-unresolved", Digest: digest}
	unresolvedLarge := SupplyChainImageIdentity{FactID: "z-unresolved", Digest: digest}
	if got := PreferSupplyChainImageIdentityConsensus(unresolvedLarge, unresolvedSmall, nil); got.FactID != "a-unresolved" {
		t.Fatalf("unresolved = %q, want a-unresolved", got.FactID)
	}

	// 4. Same tier, distinct repositories, unequal corroboration count: higher count wins
	// even against both smaller FactID and smaller repository ID.
	minorityAlpha := SupplyChainImageIdentity{FactID: "a-minority", Digest: digest, SourceRepositoryIDs: []string{repoAlpha}}
	majorityBeta := SupplyChainImageIdentity{FactID: "z-majority", Digest: digest, SourceRepositoryIDs: []string{repoBeta}}
	majorityConsensus := map[SupplyChainImageIdentityConsensusKey]int{
		{digest: digest, tier: 0, repositoryID: repoAlpha}: 1,
		{digest: digest, tier: 0, repositoryID: repoBeta}:  3,
	}
	if got := PreferSupplyChainImageIdentityConsensus(minorityAlpha, majorityBeta, majorityConsensus); got.FactID != majorityBeta.FactID {
		t.Fatalf("consensus count (minority, majority) = %q, want %q", got.FactID, majorityBeta.FactID)
	}
	if got := PreferSupplyChainImageIdentityConsensus(majorityBeta, minorityAlpha, majorityConsensus); got.FactID != majorityBeta.FactID {
		t.Fatalf("consensus count (majority, minority) = %q, want %q", got.FactID, majorityBeta.FactID)
	}

	// 5. Same tier, distinct repositories, tied corroboration count: lexicographically
	// smaller repository ID wins even when it carries the larger FactID.
	alphaLargeFact := SupplyChainImageIdentity{FactID: "z-alpha", Digest: digest, SourceRepositoryIDs: []string{repoAlpha}}
	betaSmallFact := SupplyChainImageIdentity{FactID: "a-beta", Digest: digest, SourceRepositoryIDs: []string{repoBeta}}
	tiedConsensus := map[SupplyChainImageIdentityConsensusKey]int{
		{digest: digest, tier: 0, repositoryID: repoAlpha}: 2,
		{digest: digest, tier: 0, repositoryID: repoBeta}:  2,
	}
	if got := PreferSupplyChainImageIdentityConsensus(betaSmallFact, alphaLargeFact, tiedConsensus); got.FactID != alphaLargeFact.FactID {
		t.Fatalf("tied consensus (beta, alpha) = %q, want %q (smaller repository ID)", got.FactID, alphaLargeFact.FactID)
	}
	if got := PreferSupplyChainImageIdentityConsensus(alphaLargeFact, betaSmallFact, tiedConsensus); got.FactID != alphaLargeFact.FactID {
		t.Fatalf("tied consensus (alpha, beta) = %q, want %q (smaller repository ID)", got.FactID, alphaLargeFact.FactID)
	}
}
