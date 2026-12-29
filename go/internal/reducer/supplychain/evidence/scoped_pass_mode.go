// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// PassModeFull defines a supply-chain domain constant in the evidence package.
const

// passModeFull ran the whole finding set: no stamp, an uncapped stamp,
// a genuine pass, or a scope that resolved to nothing seedable.
PassModeFull = "full"

// PassModeScoped defines a supply-chain domain constant in the evidence package.
const

// passModeScoped re-derived the stamped CVEs only.
PassModeScoped = "scoped"

// PassModeScopedFallbackSentinel defines a supply-chain domain constant in the evidence package.
const

// passModeScopedFallbackSentinel would have scoped but the stamp names
// an unbounded change, so it ran full.
PassModeScopedFallbackSentinel = "scoped_fallback_sentinel"

// PassModeScopedFallbackOutOfStamp defines a supply-chain domain constant in the evidence package.
const

// passModeScopedFallbackOutOfStamp qualified for a scoped re-derivation
// but ran full: the holder carried active finding rows outside the
// stamp, so the pass reaped them instead of leaving them to linger
// (#10415).
PassModeScopedFallbackOutOfStamp = "scoped_fallback_out_of_stamp"

// ScopedWriteCVEIDs echoes the load's scope for the writer: the stamped CVEs
// when the evidence load scoped, empty for a full pass.
func ScopedWriteCVEIDs(loaded SupplyChainImpactLoadedEvidence) []string {
	if loaded.Scoped == nil {
		return nil
	}
	return append([]string(nil), loaded.Scoped.Cves...)
}

// SupplyChainImpactPassMode names one pass's mode for the pass-total
// counter: scoped when the evidence load scoped, sentinel-fallback when a
// one-hop pass carried the unbounded marker, full otherwise.
func SupplyChainImpactPassMode(intent reducercontract.Intent, loaded SupplyChainImpactLoadedEvidence) string {
	if loaded.Scoped != nil {
		return PassModeScoped
	}
	if loaded.ScopedFallbackOutOfStamp {
		return PassModeScopedFallbackOutOfStamp
	}
	if FanOutOneHop(intent) && FanOutStampSentinelExported(FanOutStampCVEIDs(intent)) {
		return PassModeScopedFallbackSentinel
	}
	return PassModeFull
}

// SupplyChainImpactCrossScopeInterest derives the consumer targeting record
// persisted on fact_work_items at Ack (#11920):
//   - Partial passes fail open to unbounded.
//   - #9779 scoped passes union their keys into existing stored keys so keys
//     outside the stamp are never dropped.
//   - Full complete passes replace stored keys; pure vulnerability_intelligence
//     passes with zero digest/image_ref/repository_id keys record
//     ProducerRelevant=false so completion fanout skips them.
func SupplyChainImpactCrossScopeInterest(
	intent reducercontract.Intent,
	loaded SupplyChainImpactLoadedEvidence,
) *reducercontract.CrossScopeInterest {
	mode := reducercontract.CrossScopeInterestModeReplace
	if SupplyChainImpactPassMode(intent, loaded) == PassModeScoped {
		mode = reducercontract.CrossScopeInterestModeUnion
	}
	if loaded.SecurityAlertScopingApplied || IsSecurityAlertScopeID(intent.ScopeID) {
		// Security-alert scopes join container_image_identity and
		// ci_cd_run_correlation strictly by canonical repository_id (#13244),
		// so carrying digest/image_ref keys only risks overflowing
		// MaxCrossScopeTargetingKeys into an unbounded replay loop.
		canonicalRepos := make([]string, 0, len(loaded.Filter.RepositoryIDs))
		for _, id := range loaded.Filter.RepositoryIDs {
			if securityAlertRepositoryIDIsCanonical(id) {
				canonicalRepos = append(canonicalRepos, id)
			}
		}
		return reducercontract.BuildCrossScopeInterest(
			mode,
			nil,
			nil,
			canonicalRepos,
			loaded.Truncation.Partial(),
		)
	}
	return reducercontract.BuildCrossScopeInterest(
		mode,
		loaded.Filter.SubjectDigests,
		loaded.Filter.ImageRefs,
		loaded.Filter.RepositoryIDs,
		loaded.Truncation.Partial(),
	)
}
