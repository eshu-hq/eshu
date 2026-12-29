// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// loadSupplyChainImpactPostActiveEvidence runs the post-active-evidence
// pipeline for one pass: the expansion stages for general passes; the
// asset-owned post-load pipeline (authorized-static follow-ups, OCI asset
// sync, and the cross-scope SSM host stage sbom-scope AMI SBOMs need) for
// asset-owned passes, which skip expansion; the cross-scope SSM host stage
// alone for authorized-static passes, which skip expansion and the
// asset-owned pipeline; and the authorized-static follow-ups
// (finalizeAssetOwnedPostLoadEvidence, which re-matches the cloned public
// advisories against the fully loaded envelope set the pre-load append
// cannot see yet) for authorized-static asset-owned passes, which skip
// everything else. Split out of loadSupplyChainImpactEvidence to keep that
// function under the package's function-length limit.
func (h SupplyChainImpactHandler) loadSupplyChainImpactPostActiveEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	assetOwned bool,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	scoped *evidence.ScopedSupplyChainImpactScope,
	timing *evidence.SupplyChainImpactTiming,
) ([]facts.Envelope, supplyChainImpactExpansionCounts, error) {
	var expansion supplyChainImpactExpansionCounts
	if assetOwned {
		if h.authorizedStaticOnly {
			// An authorized-static asset-owned pass still runs the
			// authorized-static follow-ups: finalize re-matches the
			// cloned public advisories against the fully loaded
			// envelope set, which the pre-load append cannot see yet.
			var ferr error
			envelopes, ferr = h.finalizeAssetOwnedPostLoadEvidence(ctx, intent, envelopes, budget, truncation, scoped)
			if ferr != nil {
				return nil, expansion, ferr
			}
			return envelopes, expansion, nil
		}
		var err error
		var ssmAdded, ssmSkipped int
		envelopes, ssmAdded, ssmSkipped, err = h.loadSupplyChainImpactAssetOwnedEvidence(ctx, intent, envelopes, budget, truncation, scoped, timing)
		if err != nil {
			return nil, expansion, err
		}
		expansion.ssmHost, expansion.ssmHostSkipped = ssmAdded, ssmSkipped
		return envelopes, expansion, nil
	}
	if h.authorizedStaticOnly {
		if budget.Exhausted() {
			return envelopes, expansion, nil
		}
		phaseStarted := time.Now()
		ssmEnvelopes, ssmSkipped, ssmTruncated, err := h.loadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
		timing.LoadSSMHostDuration = time.Since(phaseStarted)
		if err != nil {
			return nil, expansion, fmt.Errorf("load supply chain impact SSM host facts: %w", err)
		}
		before := len(envelopes)
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, ssmEnvelopes...)
		expansion.ssmHost = len(envelopes) - before
		expansion.ssmHostSkipped = ssmSkipped
		truncation.Budget = truncation.Budget || ssmTruncated || budget.Exhausted()
		return envelopes, expansion, nil
	}
	var err error
	envelopes, expansion, err = h.loadSupplyChainImpactExpansionEvidence(ctx, envelopes, budget, truncation, timing)
	if err != nil {
		return nil, expansion, err
	}
	return envelopes, expansion, nil
}

// loadSupplyChainImpactAssetOwnedEvidence runs the asset-owned post-load
// pipeline for one pass: the authorized-static follow-ups, the OCI asset
// sync, and the cross-scope SSM host stage sbom-scope AMI SBOMs need.
// Expansion never runs for asset-owned passes, so this is the only place
// their host evidence loads. It returns the SSM host counts for the pass's
// diagnostic sub-signals alongside the envelopes.
func (h SupplyChainImpactHandler) loadSupplyChainImpactAssetOwnedEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	scoped *evidence.ScopedSupplyChainImpactScope,
	timing *evidence.SupplyChainImpactTiming,
) ([]facts.Envelope, int, int, error) {
	var err error
	envelopes, err = h.finalizeAssetOwnedPostLoadEvidence(ctx, intent, envelopes, budget, truncation, scoped)
	if err != nil {
		return nil, 0, 0, err
	}
	if h.authorizedStaticOnly || budget.Exhausted() {
		return envelopes, 0, 0, nil
	}
	phaseStarted := time.Now()
	loaded, skipped, ssmTruncated, err := h.loadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
	timing.LoadSSMHostDuration = time.Since(phaseStarted)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("load supply chain impact SSM host facts: %w", err)
	}
	before := len(envelopes)
	envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, loaded...)
	truncation.Budget = truncation.Budget || ssmTruncated
	return envelopes, len(envelopes) - before, skipped, nil
}
