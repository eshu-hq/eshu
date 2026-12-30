// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"testing"

	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

func TestMergedFacadeForwardsMatchSiblings(t *testing.T) {
	t.Parallel()

	if AdvisoryRetractionRejected != scadvisory.AdvisoryRetractionRejected {
		t.Fatalf("AdvisoryRetractionRejected = %q, want %q", AdvisoryRetractionRejected, scadvisory.AdvisoryRetractionRejected)
	}
	if AdvisoryRetractionWithdrawn != scadvisory.AdvisoryRetractionWithdrawn {
		t.Fatalf("AdvisoryRetractionWithdrawn = %q, want %q", AdvisoryRetractionWithdrawn, scadvisory.AdvisoryRetractionWithdrawn)
	}
	if CatalogAssetKeyKindManifestName != scevaluate.CatalogAssetKeyKindManifestName {
		t.Fatalf("CatalogAssetKeyKindManifestName = %q, want %q", CatalogAssetKeyKindManifestName, scevaluate.CatalogAssetKeyKindManifestName)
	}

	assertAlias := func(a *scfinding.AdvisoryAuthorityDependency, p *scadvisory.AdvisoryProvenanceObservation, r *scfinding.AdvisoryRetraction) {
		_, _, _ = a, p, r
	}
	assertAlias((*AdvisoryAuthorityDependency)(nil), (*AdvisoryProvenanceObservation)(nil), (*AdvisoryRetraction)(nil))
}
