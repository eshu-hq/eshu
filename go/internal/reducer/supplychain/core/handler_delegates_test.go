// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
)

func (h SupplyChainImpactHandler) loadActivePackageManifestDependencyFacts(ctx context.Context, envelopes []facts.Envelope) ([]facts.Envelope, bool, error) {
	return h.evidenceLoader().LoadActivePackageManifestDependencyFacts(ctx, envelopes)
}

func (h SupplyChainImpactHandler) loadSupplyChainImpactSSMHostFacts(ctx context.Context, envelopes []facts.Envelope, budget *evidence.SupplyChainImpactEvidenceBudget) ([]facts.Envelope, bool, error) {
	return h.evidenceLoader().LoadSupplyChainImpactSSMHostFacts(ctx, envelopes, budget)
}

func (h SupplyChainImpactHandler) loadGoReachabilityEvidenceFacts(ctx context.Context, envelopes []facts.Envelope) ([]facts.Envelope, error) {
	return h.evidenceLoader().LoadGoReachabilityEvidenceFacts(ctx, envelopes)
}

func (h SupplyChainImpactHandler) loadGoReachabilityEvidence(ctx context.Context, envelopes []facts.Envelope) (evidence.GoReachabilityEvidence, error) {
	return h.evidenceLoader().LoadGoReachabilityEvidence(ctx, envelopes)
}

func (h SupplyChainImpactHandler) noteKeyRangeStatement(ctx context.Context, done fanout.HolderReadStatement, statements int, nonCVELookup, fallback bool) {
	h.fanoutRunner().NoteKeyRangeStatement(ctx, done, statements, nonCVELookup, fallback)
}

func (h SupplyChainImpactHandler) readHolderScopesSplit(ctx context.Context, cause string, ownScopeID string, chunk []string) (map[string]struct{}, fanout.FanOutSplitStats, error) {
	return h.fanoutRunner().ReadHolderScopesSplit(ctx, cause, ownScopeID, chunk)
}
