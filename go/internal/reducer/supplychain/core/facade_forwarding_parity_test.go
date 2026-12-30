// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"testing"

	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scevidence "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scwinners "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func TestMergedFacadeForwardsMatchSiblings(t *testing.T) {
	t.Parallel()

	// Declarations originally in facade_consts_1.go.
	if AdvisoryRetractionRejected != scadvisory.AdvisoryRetractionRejected {
		t.Fatalf("AdvisoryRetractionRejected = %q, want %q", AdvisoryRetractionRejected, scadvisory.AdvisoryRetractionRejected)
	}
	if AdvisoryRetractionWithdrawn != scadvisory.AdvisoryRetractionWithdrawn {
		t.Fatalf("AdvisoryRetractionWithdrawn = %q, want %q", AdvisoryRetractionWithdrawn, scadvisory.AdvisoryRetractionWithdrawn)
	}
	if CatalogAssetKeyKindManifestName != scevaluate.CatalogAssetKeyKindManifestName {
		t.Fatalf("CatalogAssetKeyKindManifestName = %q, want %q", CatalogAssetKeyKindManifestName, scevaluate.CatalogAssetKeyKindManifestName)
	}

	// Declarations merged from deleted facade_consts_2.go.
	if SupplyChainImpactWinnersDomain != scwinners.SupplyChainImpactWinnersDomain {
		t.Fatalf("SupplyChainImpactWinnersDomain = %q, want %q", SupplyChainImpactWinnersDomain, scwinners.SupplyChainImpactWinnersDomain)
	}
	if SupplyChainImpactNotAffectedKnownFixed != scfinding.SupplyChainImpactNotAffectedKnownFixed {
		t.Fatalf("SupplyChainImpactNotAffectedKnownFixed = %q, want %q", SupplyChainImpactNotAffectedKnownFixed, scfinding.SupplyChainImpactNotAffectedKnownFixed)
	}
	if SupplyChainReachabilityReachable != scfinding.SupplyChainReachabilityReachable {
		t.Fatalf("SupplyChainReachabilityReachable = %q, want %q", SupplyChainReachabilityReachable, scfinding.SupplyChainReachabilityReachable)
	}
	if SupplyChainImpactWriteSupersededFailureClass != scwriter.SupplyChainImpactWriteSupersededFailureClass {
		t.Fatalf("SupplyChainImpactWriteSupersededFailureClass = %q, want %q", SupplyChainImpactWriteSupersededFailureClass, scwriter.SupplyChainImpactWriteSupersededFailureClass)
	}

	// Type aliases covering both facade_types_1.go and merged facade_types_2.go declarations.
	assertAlias := func(
		a *scfinding.AdvisoryAuthorityDependency,
		p *scadvisory.AdvisoryProvenanceObservation,
		r *scfinding.AdvisoryRetraction,
		wr *scwriter.SupplyChainImpactWriteResult,
		rs *scfinding.SupplyChainReachabilityState,
		sd *scfinding.SupplyChainSuppressionDecision,
		wd *scwinners.WinnersDirtyIdentifier,
		vp *scevidence.VulnCatalogPackageKey,
	) {
		_, _, _, _, _, _, _, _ = a, p, r, wr, rs, sd, wd, vp
	}
	assertAlias(
		(*AdvisoryAuthorityDependency)(nil),
		(*AdvisoryProvenanceObservation)(nil),
		(*AdvisoryRetraction)(nil),
		(*SupplyChainImpactWriteResult)(nil),
		(*SupplyChainReachabilityState)(nil),
		(*SupplyChainSuppressionDecision)(nil),
		(*WinnersDirtyIdentifier)(nil),
		(*VulnCatalogPackageKey)(nil),
	)
}
