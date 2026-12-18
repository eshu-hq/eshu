// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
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
		cloud.SSMHostApplicationFactKind,
		cloud.SSMHostPlatformFactKind,
		cicdrun.CICDRunCorrelationFactKind,
		reducercontract.PlatformMaterializationFactKind,
		reducercontract.WorkloadIdentityFactKind,
		reducercontract.ServiceCatalogCorrelationFactKind,
		facts.RuntimeDeclarationVersionFactKind,
		factload.FactKindFile,
	}
}

// supplyChainImpactFactKindsWithoutFiles returns supplyChainImpactFactKinds()
// minus factload.FactKindFile for stores that delegate JS/TS, Python, and JVM
// reachability file reads to dedicated ecosystem-gated loaders (#13009).
func supplyChainImpactFactKindsWithoutFiles() []string {
	kinds := supplyChainImpactFactKinds()
	out := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		if kind != factload.FactKindFile {
			out = append(out, kind)
		}
	}
	return out
}

type authorizedStaticSeedIndex struct {
	manifestExact map[authorizedEcoLookup]struct{}
	manifestNoEco map[string]struct{}
	pkgIDs        map[string]struct{}
	purlKeys      map[string]struct{}
	osLookups     map[authorizedEcoLookup]struct{}
	cpeProducts   map[string]struct{}
	matchedIDs    map[string]struct{}
}

type authorizedEcoLookup struct{ eco, key string }

func buildAuthorizedStaticSeedIndex(seeds []facts.Envelope) authorizedStaticSeedIndex {
	depKeys, cpeKeys := ExtractAssetKeys(seeds)
	seedFilter := supplyChainImpactFilter(seeds)
	idx := authorizedStaticSeedIndex{
		manifestExact: make(map[authorizedEcoLookup]struct{}, len(depKeys)),
		manifestNoEco: make(map[string]struct{}),
		pkgIDs:        make(map[string]struct{}, len(depKeys)+len(seedFilter.PackageIDs)),
		purlKeys:      make(map[string]struct{}, len(depKeys)+len(seedFilter.PURLs)),
		osLookups:     make(map[authorizedEcoLookup]struct{}, len(depKeys)),
		cpeProducts:   make(map[string]struct{}, len(cpeKeys)+len(seedFilter.ProductCriteria)),
		matchedIDs:    make(map[string]struct{}),
	}
	for _, dk := range depKeys {
		switch dk.KeyKind {
		case CatalogAssetKeyKindManifestName:
			idx.manifestExact[authorizedEcoLookup{dk.Ecosystem, dk.LookupKey}] = struct{}{}
			if dk.Ecosystem == "" {
				idx.manifestNoEco[dk.LookupKey] = struct{}{}
			}
		case CatalogAssetKeyKindPackageID:
			idx.pkgIDs[dk.LookupKey] = struct{}{}
		case CatalogAssetKeyKindPURLKey:
			idx.purlKeys[dk.LookupKey] = struct{}{}
		case CatalogAssetKeyKindOSLookup:
			idx.osLookups[authorizedEcoLookup{dk.Ecosystem, dk.LookupKey}] = struct{}{}
		}
	}
	for _, id := range append(slices.Clone(seedFilter.PackageIDs), seedFilter.SeedPackageIDs...) {
		if id != "" {
			idx.pkgIDs[id] = struct{}{}
		}
	}
	for _, rawPURL := range append(slices.Clone(seedFilter.PURLs), seedFilter.SeedPURLs...) {
		if pk := purlPackageKey(rawPURL); pk != "" {
			idx.purlKeys[pk] = struct{}{}
		}
	}
	for _, ck := range cpeKeys {
		if ck.CPEProductKey != "" {
			idx.cpeProducts[ck.CPEProductKey] = struct{}{}
		}
	}
	for _, crit := range append(slices.Clone(seedFilter.ProductCriteria), seedFilter.SeedProductCriteria...) {
		if parsed, ok := parseCPE23(crit); ok {
			idx.cpeProducts[cpe23ProductKey(parsed)] = struct{}{}
		}
	}
	idx.addMatchedIDs(seedFilter.CVEIDs, seedFilter.UpstreamCVEIDs, seedFilter.AliasIDs, seedFilter.AdvisoryIDs)
	return idx
}

func (idx *authorizedStaticSeedIndex) addMatchedIDs(groups ...[]string) bool {
	changed := false
	for _, group := range groups {
		for _, id := range group {
			if id == "" {
				continue
			}
			if _, seen := idx.matchedIDs[id]; !seen {
				idx.matchedIDs[id] = struct{}{}
				changed = true
			}
		}
	}
	return changed
}

func (idx *authorizedStaticSeedIndex) matchesEnvelope(af SupplyChainImpactFactFilter, pkgK []VulnCatalogPackageKey, cpeK []VulnCatalogCPEKey) bool {
	for _, pk := range pkgK {
		switch pk.KeyKind {
		case CatalogAssetKeyKindManifestName:
			if _, ok := idx.manifestExact[authorizedEcoLookup{pk.Ecosystem, pk.LookupKey}]; ok {
				return true
			}
			if pk.Ecosystem == "" {
				for ek := range idx.manifestExact {
					if ek.key == pk.LookupKey {
						return true
					}
				}
			} else if _, ok := idx.manifestNoEco[pk.LookupKey]; ok {
				return true
			}
		case CatalogAssetKeyKindPackageID:
			if _, ok := idx.pkgIDs[pk.LookupKey]; ok {
				return true
			}
		case CatalogAssetKeyKindPURLKey:
			if _, ok := idx.purlKeys[pk.LookupKey]; ok {
				return true
			}
		case CatalogAssetKeyKindOSLookup:
			if _, ok := idx.osLookups[authorizedEcoLookup{pk.Ecosystem, pk.LookupKey}]; ok {
				return true
			}
		}
	}
	for _, ck := range cpeK {
		if _, ok := idx.cpeProducts[ck.CPEProductKey]; ok {
			return true
		}
	}
	for _, id := range af.PackageIDs {
		if _, ok := idx.pkgIDs[id]; ok {
			return true
		}
	}
	for _, p := range af.PURLs {
		if pk := purlPackageKey(p); pk != "" {
			if _, ok := idx.purlKeys[pk]; ok {
				return true
			}
		}
	}
	for _, crit := range af.ProductCriteria {
		if parsed, ok := parseCPE23(crit); ok {
			if _, ok := idx.cpeProducts[cpe23ProductKey(parsed)]; ok {
				return true
			}
		}
	}
	return false
}

func filterMatchingAuthorizedStaticAdvisories(seeds []facts.Envelope, advisories []facts.Envelope) []facts.Envelope {
	if len(advisories) == 0 {
		return nil
	}
	idx := buildAuthorizedStaticSeedIndex(seeds)
	advIDs := make([][]string, len(advisories))
	selected := make([]bool, len(advisories))
	for i, env := range advisories {
		af := supplyChainImpactFilter([]facts.Envelope{env})
		pkgK, cpeK, cves := ExtractVulnCatalogKeys([]facts.Envelope{env})
		ids := append(cves, af.CVEIDs...)
		ids = append(ids, af.UpstreamCVEIDs...)
		ids = append(ids, af.AliasIDs...)
		ids = append(ids, af.AdvisoryIDs...)
		if aid := payloadcore.PayloadStr(env.Payload, "advisory_id"); aid != "" {
			ids = append(ids, aid)
		}
		advIDs[i] = ids
		if idx.matchesEnvelope(af, pkgK, cpeK) {
			selected[i] = true
			idx.addMatchedIDs(ids)
		}
	}
	for {
		progressed := false
		for i := range advisories {
			if selected[i] {
				continue
			}
			for _, id := range advIDs[i] {
				if _, ok := idx.matchedIDs[id]; ok {
					selected[i] = true
					if idx.addMatchedIDs(advIDs[i]) {
						progressed = true
					}
					break
				}
			}
		}
		if !progressed {
			break
		}
	}
	var out []facts.Envelope
	for i, env := range advisories {
		if selected[i] {
			out = append(out, env)
		}
	}
	return out
}

func (h SupplyChainImpactHandler) appendMatchedPreLoadAuthorizedAdvisories(envelopes []facts.Envelope, assetOwned bool) []facts.Envelope {
	if !h.authorizedStaticOnly || !assetOwned {
		return envelopes
	}
	return appendUniqueSupplyChainImpactFacts(envelopes, filterMatchingAuthorizedStaticAdvisories(envelopes, h.authorizedStaticAdvisories)...)
}

func (h SupplyChainImpactHandler) finalizeAssetOwnedPostLoadEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
	truncation *supplyChainImpactTruncation,
	scoped *scopedSupplyChainImpactScope,
) ([]facts.Envelope, error) {
	if h.authorizedStaticOnly {
		var err error
		envelopes, err = h.appendAndFollowPostLoadAuthorizedAdvisories(ctx, intent, envelopes, budget, truncation, scoped)
		if err != nil {
			return nil, err
		}
	}
	return h.syncOCIAttachedAssetKeysAndCatalog(ctx, intent, envelopes, budget, truncation, scoped)
}

func (h SupplyChainImpactHandler) appendAndFollowPostLoadAuthorizedAdvisories(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
	truncation *supplyChainImpactTruncation,
	scoped *scopedSupplyChainImpactScope,
) ([]facts.Envelope, error) {
	if len(h.authorizedStaticAdvisories) == 0 {
		return envelopes, nil
	}
	before := len(envelopes)
	matched := filterMatchingAuthorizedStaticAdvisories(envelopes, h.authorizedStaticAdvisories)
	envelopes = appendUniqueSupplyChainImpactFacts(envelopes, matched...)
	if len(envelopes) == before {
		return envelopes, nil
	}
	followFilter := supplyChainImpactFilter(envelopes[before:])
	followFilter.PackageIDs, followFilter.SeedPackageIDs = nil, nil
	followFilter.PURLs, followFilter.SeedPURLs = nil, nil
	followFilter.ProductCriteria, followFilter.SeedProductCriteria = nil, nil
	followFilter.AssetOwnedOnly = true
	followFilter.OwnerScopeID = intent.ScopeID
	if followFilter.empty() {
		return envelopes, nil
	}
	if budget.exhausted() {
		truncation.budget = true
		return envelopes, nil
	}
	followLoaded, followTrunc, _, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
		ctx, nil, followFilter, budget, scoped, intent.ScopeID,
	)
	if err != nil {
		return nil, err
	}
	mergeSupplyChainImpactTruncation(truncation, followTrunc)
	return appendUniqueSupplyChainImpactFacts(envelopes, followLoaded...), nil
}

func mergeSupplyChainImpactTruncation(dst *supplyChainImpactTruncation, src supplyChainImpactTruncation) {
	dst.rounds = dst.rounds || src.rounds
	dst.budget = dst.budget || src.budget
	dst.suppressionTail = dst.suppressionTail || src.suppressionTail
	dst.manifestRefused = dst.manifestRefused || src.manifestRefused
	if !dst.roundsCut.cut() && src.roundsCut.cut() {
		dst.roundsCut = src.roundsCut
	}
}

func unionComparable[T comparable](a, b []T) []T {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	seen := make(map[T]struct{}, len(a)+len(b))
	out := make([]T, 0, len(a)+len(b))
	for _, slice := range [][]T{a, b} {
		for _, item := range slice {
			if _, ok := seen[item]; !ok {
				seen[item] = struct{}{}
				out = append(out, item)
			}
		}
	}
	return out
}
