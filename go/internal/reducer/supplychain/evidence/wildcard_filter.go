// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// ApplyWildcardAffectedProductFilter gates wildcard vulnerability.affected_product
// rows before Round 2 (#11098): a wildcard row widens CVEIDs/AdvisoryIDs only
// when it belongs to the pass's own scope/initial facts, its CVE/advisory is
// already seeded by non-wildcard evidence, or it is non-negated, vulnerable,
// and matches at least one owned SBOM component's CPE version range.
func ApplyWildcardAffectedProductFilter(
	envelopes []facts.Envelope,
	wildcardProducts []facts.Envelope,
	ownScopeID string,
	initialIDs map[string]struct{},
	cveIDs, advisoryIDs, aliasIDs, upstreamKeys, productCriteria []string,
	stats *ProductRangeFilterStats,
	boundEnabled bool,
) ([]string, []string, []string) {
	stats.ObserveOwnedWildcardProbes(envelopes, ownScopeID)
	if len(wildcardProducts) == 0 {
		return cveIDs, advisoryIDs, productCriteria
	}
	seeded := make(map[string]struct{}, len(cveIDs)+len(advisoryIDs)+len(aliasIDs)+len(upstreamKeys))
	for _, list := range [][]string{cveIDs, advisoryIDs, aliasIDs, upstreamKeys} {
		for _, id := range list {
			if id != "" {
				seeded[id] = struct{}{}
			}
		}
	}
	ownDocs := OwnedDocuments(envelopes, ownScopeID)
	hostMavenMatcher := evaluate.NewOwnedHostMavenWildcardMatcher(envelopes, ownScopeID, boundEnabled)
	byIdentity := map[string][]supplychainmodel.SBOMComponent{}
	var nonCPE23Components []supplychainmodel.SBOMComponent
	componentCount := 0
	for _, env := range envelopes {
		if env.FactKind != chain.SBOMComponentFactKind {
			continue
		}
		if ownScopeID != "" && boundEnabled {
			if _, ok := ownDocs[payloadcore.PayloadStr(env.Payload, "document_id")]; env.ScopeID != ownScopeID && !ok {
				continue
			}
		}
		comp, err := evaluate.SupplyChainSBOMComponentFromEnvelope(env)
		if err != nil {
			continue
		}
		componentCount++
		if parsed, ok := version.ParseCPE23(comp.CPE); ok {
			key := parsed.IdentityKey()
			byIdentity[key] = append(byIdentity[key], comp)
		} else if comp.CPE != "" {
			nonCPE23Components = append(nonCPE23Components, comp)
		}
	}
	for _, env := range wildcardProducts {
		cveID := suppress.SupplyChainCVEID(env.Payload)
		advID := payloadcore.PayloadStr(env.Payload, "advisory_id")
		criteria := payloadcore.PayloadStr(env.Payload, "criteria")
		_, isInitial := initialIDs[env.FactID]
		isOwn := (ownScopeID != "" && env.ScopeID == ownScopeID) ||
			(env.FactID != "" && isInitial) ||
			(ownScopeID == "" && initialIDs == nil && componentCount == 0)
		_, cveSeeded := seeded[cveID]
		_, advSeeded := seeded[advID]
		if isOwn || cveSeeded || (advID != "" && advSeeded) {
			cveIDs = append(cveIDs, cveID)
			advisoryIDs = append(advisoryIDs, advID)
			if finding.PayloadBool(env.Payload, "vulnerable") {
				productCriteria = append(productCriteria, criteria)
			}
			continue
		}
		product, err := advisory.SupplyChainAffectedProductFromEnvelope(env)
		matched := false
		sawUnbounded := false
		if err == nil && !product.Negated() && product.Vulnerable {
			var candidates []supplychainmodel.SBOMComponent
			if parsed, ok := version.ParseCPE23(product.Criteria); ok {
				candidates = byIdentity[parsed.IdentityKey()]
			} else {
				candidates = nonCPE23Components
			}
			for _, comp := range candidates {
				switch version.EvaluateCPEProductMatch(comp, product) {
				case version.CpeMatchExact, version.CpeMatchRange:
					matched = true
				case version.CpeMatchUnboundedWildcardSkipped:
					sawUnbounded = true
				case version.CpeMatchNone:
				}
				if matched {
					break
				}
			}
			if !matched && hostMavenMatcher.MatchesProduct(product) {
				matched = true
			}
		}
		if matched {
			cveIDs = append(cveIDs, cveID)
			advisoryIDs = append(advisoryIDs, advID)
			productCriteria = append(productCriteria, criteria)
			continue
		}
		if stats != nil {
			if key := payloadcore.FirstNonBlank(cveID, advID, env.FactID); key != "" {
				stats.filtered[key] = struct{}{}
			}
			if sawUnbounded {
				if key := payloadcore.FirstNonBlank(env.FactID, cveID, advID); key != "" {
					stats.unbounded[key] = struct{}{}
				}
			}
		}
	}
	if stats != nil {
		for _, id := range cveIDs {
			delete(stats.filtered, id)
		}
		for _, id := range advisoryIDs {
			delete(stats.filtered, id)
		}
	}
	return cveIDs, advisoryIDs, productCriteria
}
