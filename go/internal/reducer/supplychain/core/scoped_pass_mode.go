// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// Pass-mode counter labels: how one findings pass ran (#9779). The set is
// closed so the mode never explodes the series.
const (
	// passModeFull ran the whole finding set: no stamp, an uncapped stamp,
	// a genuine pass, or a scope that resolved to nothing seedable.
	passModeFull = "full"
	// passModeScoped re-derived the stamped CVEs only.
	passModeScoped = "scoped"
	// passModeScopedFallbackSentinel would have scoped but the stamp names
	// an unbounded change, so it ran full.
	passModeScopedFallbackSentinel = "scoped_fallback_sentinel"
	// passModeScopedFallbackOutOfStamp qualified for a scoped re-derivation
	// but ran full: the holder carried active finding rows outside the
	// stamp, so the pass reaped them instead of leaving them to linger
	// (#10415).
	passModeScopedFallbackOutOfStamp = "scoped_fallback_out_of_stamp"
)

// scopedWriteCVEIDs echoes the load's scope for the writer: the stamped CVEs
// when the evidence load scoped, empty for a full pass.
func scopedWriteCVEIDs(loaded supplyChainImpactLoadedEvidence) []string {
	if loaded.scoped == nil {
		return nil
	}
	return append([]string(nil), loaded.scoped.cves...)
}

// supplyChainImpactPassMode names one pass's mode for the pass-total
// counter: scoped when the evidence load scoped, sentinel-fallback when a
// one-hop pass carried the unbounded marker, full otherwise.
func supplyChainImpactPassMode(intent reducercontract.Intent, loaded supplyChainImpactLoadedEvidence) string {
	if loaded.scoped != nil {
		return passModeScoped
	}
	if loaded.scopedFallbackOutOfStamp {
		return passModeScopedFallbackOutOfStamp
	}
	if fanOutOneHop(intent) && fanOutStampSentinel(fanOutStampCVEIDs(intent)) {
		return passModeScopedFallbackSentinel
	}
	return passModeFull
}

// supplyChainImpactCrossScopeInterest derives the consumer targeting record
// persisted on fact_work_items at Ack (#11920):
//   - Partial passes fail open to unbounded.
//   - #9779 scoped passes union their keys into existing stored keys so keys
//     outside the stamp are never dropped.
//   - Full complete passes replace stored keys; pure vulnerability_intelligence
//     passes with zero digest/image_ref/repository_id keys record
//     ProducerRelevant=false so completion fanout skips them.
func supplyChainImpactCrossScopeInterest(
	intent reducercontract.Intent,
	loaded supplyChainImpactLoadedEvidence,
) *reducercontract.CrossScopeInterest {
	mode := reducercontract.CrossScopeInterestModeReplace
	if supplyChainImpactPassMode(intent, loaded) == passModeScoped {
		mode = reducercontract.CrossScopeInterestModeUnion
	}
	if loaded.securityAlertScopingApplied || isSecurityAlertScopeID(intent.ScopeID) {
		// Security-alert scopes join container_image_identity and
		// ci_cd_run_correlation strictly by canonical repository_id (#13244),
		// so carrying digest/image_ref keys only risks overflowing
		// MaxCrossScopeTargetingKeys into an unbounded replay loop.
		canonicalRepos := make([]string, 0, len(loaded.filter.RepositoryIDs))
		for _, id := range loaded.filter.RepositoryIDs {
			if securityAlertRepositoryIDIsCanonical(id) {
				canonicalRepos = append(canonicalRepos, id)
			}
		}
		return reducercontract.BuildCrossScopeInterest(
			mode,
			nil,
			nil,
			canonicalRepos,
			loaded.truncation.partial(),
		)
	}
	return reducercontract.BuildCrossScopeInterest(
		mode,
		loaded.filter.SubjectDigests,
		loaded.filter.ImageRefs,
		loaded.filter.RepositoryIDs,
		loaded.truncation.partial(),
	)
}
