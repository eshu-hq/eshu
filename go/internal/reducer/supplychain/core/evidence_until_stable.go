// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

// loadActiveSupplyChainImpactFactsUntilStable takes its FIRST-round filter from
// the caller rather than deriving it again from envelopes. The #5709 readiness
// floor decides whether this pass can reach a producer fact by inspecting that
// same filter before the load runs (crossScopeProducerLookupPlanned). Sharing
// one value keeps the floor and the load from disagreeing about what this pass
// asked for, and keeps the pre-load envelope set scanned once rather than twice
// on a hot path. Follow-up rounds are still derived here from whatever the
// previous round returned.
//
// The returned truncation names why the loop stopped short: the round cap
// (rounds), a spent evidence budget (budget), or a bounded suppression tail
// (suppressionTail) -- the causes stay apart because only the first two make
// the finding set incomplete (#7154).
// loadActiveSupplyChainImpactFactsUntilStable is the until-stable loop with
// an optional #9779 scope: when set, every follow-up round intersects its
// CVE- and package-bearing arms with the scope, so the loop converges on the
// stamped subgraph instead of re-widening to the whole scope. Arms without
// CVE or package linkage flow through, bounded by discovery like the full
// pass. A follow-up the scope empties ends the loop: nothing reachable
// remains unrequested.
//
// ownScopeID is the intent scope: under the #11087 bound a component bears
// component-origin criteria only when the pass owns it, by its scope or by a
// document attached to a digest its own scope holds (the own-digest rule in
// criteria_bound.go).
// supplyChainImpactBoundsOutcome bundles the per-pass outcomes of both
// provenance bounds (#11087 criteria and #11097 package) from the until-stable
// loop. Each field stays zero when its own switch is nil.
type supplyChainImpactBoundsOutcome struct {
	criteria     supplyChainImpactCriteriaBoundOutcome
	pkg          supplyChainImpactPackageBoundOutcome
	productRange supplyChainImpactProductRangeOutcome
}

func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactFactsUntilStable(
	ctx context.Context,
	envelopes []facts.Envelope,
	initialFilter SupplyChainImpactFactFilter,
	budget *supplyChainImpactEvidenceBudget,
	scoped *scopedSupplyChainImpactScope,
	ownScopeID string,
) ([]facts.Envelope, supplyChainImpactTruncation, supplyChainImpactCriteriaBoundOutcome, error) {
	loaded, truncation, bounds, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
		ctx, envelopes, initialFilter, budget, scoped, ownScopeID,
	)
	return loaded, truncation, bounds.criteria, err
}

func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactFactsUntilStableBounded(
	ctx context.Context,
	envelopes []facts.Envelope,
	initialFilter SupplyChainImpactFactFilter,
	budget *supplyChainImpactEvidenceBudget,
	scoped *scopedSupplyChainImpactScope,
	ownScopeID string,
) ([]facts.Envelope, supplyChainImpactTruncation, supplyChainImpactBoundsOutcome, error) {
	requested := SupplyChainImpactFactFilter{}
	next := initialFilter
	var truncation supplyChainImpactTruncation
	initialIDs := make(map[string]struct{}, len(envelopes))
	for _, env := range envelopes {
		if env.FactID != "" {
			initialIDs[env.FactID] = struct{}{}
		}
	}
	rangeStats := newProductRangeFilterStats()
	rangeStats.observeOwnedWildcardProbes(envelopes, ownScopeID)
	// The #11087 and #11097 provenance bounds are independent loop-local
	// states: nil keeps each arm byte-for-byte on the prior semantics.
	var criteriaBound *criteriaExpansionBoundState
	if h.CriteriaExpansionBound != nil {
		criteriaBound = newCriteriaExpansionBoundState(initialFilter, scoped, ownScopeID)
		next, _ = criteriaBound.apply(next, envelopes, envelopes, requested)
	}
	var packageBound *packageExpansionBoundState
	if h.PackageExpansionBound != nil {
		packageBound = newPackageExpansionBoundState(initialFilter, scoped, ownScopeID)
		next, _ = packageBound.apply(next, envelopes, envelopes, requested)
	}
	outcome := func() supplyChainImpactBoundsOutcome {
		return supplyChainImpactBoundsOutcome{
			criteria:     criteriaBound.outcome(),
			pkg:          packageBound.outcome(),
			productRange: rangeStats.outcome(),
		}
	}
	// Parser file envelopes are folded, not kept (#9781): the one digest
	// envelope goes where the files would have gone, after the pass's earlier
	// files and before any file a later stage loads.
	fold := NewFileReachabilityFold(envelopes)
	withDigest := func(out []facts.Envelope) []facts.Envelope {
		if digest, ok := fold.DigestEnvelope(); ok {
			return append(out, digest)
		}
		return out
	}
	for loads := 0; !next.empty(); loads++ {
		if loads >= maxSupplyChainImpactActiveEvidenceLoads {
			truncation.rounds = true
			// next is what the round after the cap would have requested.
			truncation.roundsCut = newRoundsCutFrontier(next, loads, len(envelopes))
			return withDigest(envelopes), truncation, outcome(), nil
		}
		next.FileFold = fold
		if criteriaBound != nil {
			criteriaBound.loads = loads + 1
		}
		if packageBound != nil {
			packageBound.loads = loads + 1
		}
		active, roundSuppressionTail, err := h.loadActiveSupplyChainImpactFacts(ctx, next, budget)
		if err != nil {
			return nil, supplyChainImpactTruncation{}, outcome(), err
		}
		// A single round's own per-call suppression cap is independent of the
		// round cap above (#5466 round-7 review P1-B).
		truncation.suppressionTail = truncation.suppressionTail || roundSuppressionTail
		requested = mergeSupplyChainImpactFactFilters(requested, next)
		before := len(envelopes)
		envelopes = appendUniqueSupplyChainImpactFacts(envelopes, active...)
		if !budget.charge(len(envelopes) - before) {
			// Keep what this round loaded, load nothing more.
			truncation.budget = true
			return withDigest(envelopes), truncation, outcome(), nil
		}
		next = supplyChainImpactFollowUpFilter(requested, supplyChainImpactFilterForProductRange(envelopes, ownScopeID, initialIDs, rangeStats, h.CriteriaExpansionBound != nil))
		// The provenance bounds apply before the scoped restrict so the
		// restrict still sees the full derived arms.
		next, _ = criteriaBound.apply(next, envelopes, active, requested)
		next, _ = packageBound.apply(next, envelopes, active, requested)
		if scoped != nil {
			next = restrictSupplyChainImpactFilter(next, scoped)
		}
	}
	return withDigest(envelopes), truncation, outcome(), nil
}

// supplyChainImpactFactKinds is the set of fact kinds loaded from the intent's
// OWN scope/generation via factload.LoadFactsForKinds. It intentionally OMITS
// chain.VulnerabilityOSPackageFactKind and facts.ScannerWorkerAnalysisFactKind
// (loaded cross-scope by dedicated stages in loadSupplyChainImpactEvidence).
func supplyChainImpactFactKinds() []string {
	return []string{
		chain.VulnerabilityCVEFactKind,
		chain.VulnerabilityAffectedPackageFactKind,
		chain.VulnerabilityAffectedProductFactKind,
		chain.VulnerabilityEPSSScoreFactKind,
		chain.VulnerabilityKnownExploitedFactKind,
		chain.VulnerabilitySuppressionFactKind,
		chain.VulnerabilityGoModuleEvidenceFactKind,
		chain.VulnerabilityGoCallReachabilityFactKind,
		facts.SecurityAlertRepositoryAlertFactKind,
		chain.PackageRegistryPackageFactKind,
		chain.SBOMComponentFactKind,
		chain.OCIImageManifestFactKind,
		chain.OCIImageIndexFactKind,
		chain.OCIImageTagObservationFactKind,
		chain.OCIImageReferrerFactKind,
		reducercontract.SBOMAttestationAttachmentFactKind,
		reducercontract.ContainerImageIdentityFactKind,
		correlation.PackageConsumptionFactKind,
		cicdrun.CICDRunCorrelationFactKind,
		reducercontract.PlatformMaterializationFactKind,
		reducercontract.WorkloadIdentityFactKind,
		reducercontract.ServiceCatalogCorrelationFactKind,
		factload.FactKindFile,
	}
}
