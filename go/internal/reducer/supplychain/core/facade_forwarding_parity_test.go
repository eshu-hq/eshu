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

	var _ *AdvisoryAuthorityDependency = (*scfinding.AdvisoryAuthorityDependency)(nil)
	var _ *AdvisoryProvenanceObservation = (*scadvisory.AdvisoryProvenanceObservation)(nil)
	var _ *AdvisoryRetraction = (*scfinding.AdvisoryRetraction)(nil)
}
