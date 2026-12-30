// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	kubernetescorrelation "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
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
func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactFactsUntilStable(
	ctx context.Context,
	envelopes []facts.Envelope,
	initialFilter evidence.SupplyChainImpactFactFilter,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	scoped *evidence.ScopedSupplyChainImpactScope,
	ownScopeID string,
) ([]facts.Envelope, evidence.SupplyChainImpactTruncation, evidence.SupplyChainImpactCriteriaBoundOutcome, error) {
	loaded, truncation, bounds, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
		ctx, envelopes, initialFilter, budget, scoped, ownScopeID,
	)
	return loaded, truncation, bounds.Criteria, err
}

func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactFactsUntilStableBounded(
	ctx context.Context,
	envelopes []facts.Envelope,
	initialFilter evidence.SupplyChainImpactFactFilter,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	scoped *evidence.ScopedSupplyChainImpactScope,
	ownScopeID string,
) ([]facts.Envelope, evidence.SupplyChainImpactTruncation, evidence.SupplyChainImpactBoundsOutcome, error) {
	requested := evidence.SupplyChainImpactFactFilter{}
	next := initialFilter
	var truncation evidence.SupplyChainImpactTruncation
	initialIDs := make(map[string]struct{}, len(envelopes))
	for _, env := range envelopes {
		if env.FactID != "" {
			initialIDs[env.FactID] = struct{}{}
		}
	}
	rangeStats := evidence.NewProductRangeFilterStats()
	rangeStats.ObserveOwnedWildcardProbes(envelopes, ownScopeID)
	// The #11087 and #11097 provenance bounds are independent loop-local
	// states: nil keeps each arm byte-for-byte on the prior semantics.
	var criteriaBound *evidence.CriteriaExpansionBoundState
	if h.CriteriaExpansionBound != nil {
		criteriaBound = evidence.NewCriteriaExpansionBoundState(initialFilter, scoped, ownScopeID)
		next, _ = criteriaBound.Apply(next, envelopes, envelopes, requested)
	}
	var packageBound *evidence.PackageExpansionBoundState
	if h.PackageExpansionBound != nil {
		packageBound = evidence.NewPackageExpansionBoundState(initialFilter, scoped, ownScopeID)
		next, _ = packageBound.Apply(next, envelopes, envelopes, requested)
	}
	outcome := func() evidence.SupplyChainImpactBoundsOutcome {
		return evidence.SupplyChainImpactBoundsOutcome{
			Criteria:     criteriaBound.Outcome(),
			Pkg:          packageBound.Outcome(),
			ProductRange: rangeStats.Outcome(),
		}
	}
	// Parser file envelopes are folded, not kept (#9781): the one digest
	// envelope goes where the files would have gone, after the pass's earlier
	// files and before any file a later stage loads.
	fold := reach.NewFileReachabilityFold(envelopes)
	withDigest := func(out []facts.Envelope) []facts.Envelope {
		if digest, ok := fold.DigestEnvelope(); ok {
			return append(out, digest)
		}
		return out
	}
	for loads := 0; !next.Empty(); loads++ {
		if loads >= maxSupplyChainImpactActiveEvidenceLoads {
			truncation.Rounds = true
			// next is what the round after the cap would have requested.
			truncation.RoundsCut = evidence.NewRoundsCutFrontier(next, loads, len(envelopes))
			return withDigest(envelopes), truncation, outcome(), nil
		}
		next.FileFold = fold
		if criteriaBound != nil {
			criteriaBound.Loads = loads + 1
		}
		if packageBound != nil {
			packageBound.Loads = loads + 1
		}
		active, roundSuppressionTail, err := h.loadActiveSupplyChainImpactFacts(ctx, next, budget)
		if err != nil {
			return nil, evidence.SupplyChainImpactTruncation{}, outcome(), err
		}
		// A single round's own per-call suppression cap is independent of the
		// round cap above (#5466 round-7 review P1-B).
		truncation.SuppressionTail = truncation.SuppressionTail || roundSuppressionTail
		requested = evidence.MergeSupplyChainImpactFactFilters(requested, next)
		before := len(envelopes)
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, active...)
		if !budget.Charge(len(envelopes) - before) {
			// Keep what this round loaded, load nothing more.
			truncation.Budget = true
			return withDigest(envelopes), truncation, outcome(), nil
		}
		next = evidence.SupplyChainImpactFollowUpFilter(requested, evidence.SupplyChainImpactFilterForProductRange(envelopes, ownScopeID, initialIDs, rangeStats, h.CriteriaExpansionBound != nil))
		// The provenance bounds apply before the scoped restrict so the
		// restrict still sees the full derived arms.
		next, _ = criteriaBound.Apply(next, envelopes, active, requested)
		next, _ = packageBound.Apply(next, envelopes, active, requested)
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
		kubernetescorrelation.KubernetesCorrelationFactKind,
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
	depKeys, cpeKeys := evidence.ExtractAssetKeys(seeds)
	seedFilter := evidence.SupplyChainImpactFilter(seeds)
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
		case evaluate.CatalogAssetKeyKindManifestName:
			idx.manifestExact[authorizedEcoLookup{dk.Ecosystem, dk.LookupKey}] = struct{}{}
			if dk.Ecosystem == "" {
				idx.manifestNoEco[dk.LookupKey] = struct{}{}
			}
		case evaluate.CatalogAssetKeyKindPackageID:
			idx.pkgIDs[dk.LookupKey] = struct{}{}
		case evaluate.CatalogAssetKeyKindPURLKey:
			idx.purlKeys[dk.LookupKey] = struct{}{}
		case evidence.CatalogAssetKeyKindOSLookup:
			idx.osLookups[authorizedEcoLookup{dk.Ecosystem, dk.LookupKey}] = struct{}{}
		}
	}
	for _, id := range append(slices.Clone(seedFilter.PackageIDs), seedFilter.SeedPackageIDs...) {
		if id != "" {
			idx.pkgIDs[id] = struct{}{}
		}
	}
	for _, rawPURL := range append(slices.Clone(seedFilter.PURLs), seedFilter.SeedPURLs...) {
		if pk := version.PurlPackageKey(rawPURL); pk != "" {
			idx.purlKeys[pk] = struct{}{}
		}
	}
	for _, ck := range cpeKeys {
		if ck.CPEProductKey != "" {
			idx.cpeProducts[ck.CPEProductKey] = struct{}{}
		}
	}
	for _, crit := range append(slices.Clone(seedFilter.ProductCriteria), seedFilter.SeedProductCriteria...) {
		if parsed, ok := version.ParseCPE23(crit); ok {
			idx.cpeProducts[evaluate.Cpe23ProductKey(parsed)] = struct{}{}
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

func (idx *authorizedStaticSeedIndex) matchesEnvelope(af evidence.SupplyChainImpactFactFilter, pkgK []evidence.VulnCatalogPackageKey, cpeK []evidence.VulnCatalogCPEKey) bool {
	for _, pk := range pkgK {
		switch pk.KeyKind {
		case evaluate.CatalogAssetKeyKindManifestName:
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
		case evaluate.CatalogAssetKeyKindPackageID:
			if _, ok := idx.pkgIDs[pk.LookupKey]; ok {
				return true
			}
		case evaluate.CatalogAssetKeyKindPURLKey:
			if _, ok := idx.purlKeys[pk.LookupKey]; ok {
				return true
			}
		case evidence.CatalogAssetKeyKindOSLookup:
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
		if pk := version.PurlPackageKey(p); pk != "" {
			if _, ok := idx.purlKeys[pk]; ok {
				return true
			}
		}
	}
	for _, crit := range af.ProductCriteria {
		if parsed, ok := version.ParseCPE23(crit); ok {
			if _, ok := idx.cpeProducts[evaluate.Cpe23ProductKey(parsed)]; ok {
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
		af := evidence.SupplyChainImpactFilter([]facts.Envelope{env})
		pkgK, cpeK, cves := evidence.ExtractVulnCatalogKeys([]facts.Envelope{env})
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
	return evidence.AppendUniqueSupplyChainImpactFacts(envelopes, filterMatchingAuthorizedStaticAdvisories(envelopes, h.authorizedStaticAdvisories)...)
}

func (h SupplyChainImpactHandler) finalizeAssetOwnedPostLoadEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	scoped *evidence.ScopedSupplyChainImpactScope,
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
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	scoped *evidence.ScopedSupplyChainImpactScope,
) ([]facts.Envelope, error) {
	if len(h.authorizedStaticAdvisories) == 0 {
		return envelopes, nil
	}
	before := len(envelopes)
	matched := filterMatchingAuthorizedStaticAdvisories(envelopes, h.authorizedStaticAdvisories)
	envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, matched...)
	if len(envelopes) == before {
		return envelopes, nil
	}
	followFilter := evidence.SupplyChainImpactFilter(envelopes[before:])
	followFilter.PackageIDs, followFilter.SeedPackageIDs = nil, nil
	followFilter.PURLs, followFilter.SeedPURLs = nil, nil
	followFilter.ProductCriteria, followFilter.SeedProductCriteria = nil, nil
	followFilter.AssetOwnedOnly = true
	followFilter.OwnerScopeID = intent.ScopeID
	if followFilter.Empty() {
		return envelopes, nil
	}
	if budget.Exhausted() {
		truncation.Budget = true
		return envelopes, nil
	}
	followLoaded, followTrunc, _, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
		ctx, nil, followFilter, budget, scoped, intent.ScopeID,
	)
	if err != nil {
		return nil, err
	}
	mergeSupplyChainImpactTruncation(truncation, followTrunc)
	return evidence.AppendUniqueSupplyChainImpactFacts(envelopes, followLoaded...), nil
}

func mergeSupplyChainImpactTruncation(dst *evidence.SupplyChainImpactTruncation, src evidence.SupplyChainImpactTruncation) {
	dst.Rounds = dst.Rounds || src.Rounds
	dst.Budget = dst.Budget || src.Budget
	dst.SuppressionTail = dst.SuppressionTail || src.SuppressionTail
	dst.ManifestRefused = dst.ManifestRefused || src.ManifestRefused
	if !dst.RoundsCut.Cut() && src.RoundsCut.Cut() {
		dst.RoundsCut = src.RoundsCut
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
