// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func (h SupplyChainImpactHandler) evidenceLoader() evidence.EvidenceLoader {
	return evidence.EvidenceLoader{
		FactLoader:                h.FactLoader,
		Instruments:               h.Instruments,
		Logger:                    h.Logger,
		AssetDirtyTriggers:        h.AssetDirtyTriggers,
		EvidenceBudget:            h.EvidenceBudget,
		EvidencePayloadBytesLimit: h.EvidencePayloadBytesLimit,
	}
}

func (h SupplyChainImpactHandler) fanoutRunner() fanout.FanoutRunner {
	return fanout.FanoutRunner{
		FanOut:                      h.FanOut,
		Instruments:                 h.Instruments,
		Logger:                      h.Logger,
		Tracer:                      h.Tracer,
		CatalogAssetIndex:           h.CatalogAssetIndex,
		AssetIndexBackfillEnabled:   h.AssetIndexBackfillEnabled,
		AssetOwnedEvaluationEnabled: h.AssetOwnedEvaluationEnabled,
		VulnIntelCutoverEnabled:     h.VulnIntelCutoverEnabled,
		IsAssetOwnedPass:            h.isAssetOwnedPass,
		EmitShadowAssetDirtyTriggers: func(ctx context.Context, intent reducercontract.Intent, batch []string, cause string) {
			h.emitShadowAssetDirtyTriggers(ctx, intent, batch, cause)
		},
	}
}

func (h SupplyChainImpactHandler) handleManifestTrigger(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, bool, error) {
	return h.fanoutRunner().HandleManifestTrigger(ctx, intent)
}

func (h SupplyChainImpactHandler) emitShadowAssetDirtyTriggers(ctx context.Context, intent reducercontract.Intent, holders []string, cause string) {
	h.evidenceLoader().EmitShadowAssetDirtyTriggers(ctx, intent, holders, cause)
}

func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactRepositoryFacts(ctx context.Context, envelopes []facts.Envelope) ([]facts.Envelope, error) {
	return h.evidenceLoader().LoadActiveSupplyChainImpactRepositoryFacts(ctx, envelopes)
}

func (h SupplyChainImpactHandler) loadPythonReachabilityEvidenceFacts(ctx context.Context, intent reducercontract.Intent, envelopes []facts.Envelope) (reach.PythonReachabilityLoad, error) {
	return h.evidenceLoader().LoadPythonReachabilityEvidenceFacts(ctx, intent, envelopes)
}

func (h SupplyChainImpactHandler) loadSupplyChainImpactOSPackageAdvisoryFacts(ctx context.Context, envelopes []facts.Envelope, budget *evidence.SupplyChainImpactEvidenceBudget) ([]facts.Envelope, int, error) {
	return h.evidenceLoader().LoadSupplyChainImpactOSPackageAdvisoryFacts(ctx, envelopes, budget)
}

func (h SupplyChainImpactHandler) loadActiveJVMReachabilityFacts(ctx context.Context, envelopes []facts.Envelope) ([]facts.Envelope, error) {
	return h.evidenceLoader().LoadActiveJVMReachabilityFacts(ctx, envelopes)
}

func (h SupplyChainImpactHandler) readInFlightAtLoadEnd(ctx context.Context, intent reducercontract.Intent, cause string) fanout.InFlightAtLoadEnd {
	return h.fanoutRunner().ReadInFlightAtLoadEnd(ctx, intent, cause)
}

func (h SupplyChainImpactHandler) loadScopedPackageManifestDependencyFacts(ctx context.Context, envelopes []facts.Envelope, filterEnvelopes []facts.Envelope, scoped *evidence.ScopedSupplyChainImpactScope) ([]facts.Envelope, bool, error) {
	return h.evidenceLoader().LoadScopedPackageManifestDependencyFacts(ctx, envelopes, filterEnvelopes, scoped)
}

func (h SupplyChainImpactHandler) emitRoundsCutFrontier(ctx context.Context, intent reducercontract.Intent, loaded evidence.SupplyChainImpactLoadedEvidence) {
	h.evidenceLoader().EmitRoundsCutFrontier(ctx, intent, loaded)
}

func (h SupplyChainImpactHandler) loadSupplyChainImpactSSMHostFactsWithStats(ctx context.Context, envelopes []facts.Envelope, budget *evidence.SupplyChainImpactEvidenceBudget) ([]facts.Envelope, int, bool, error) {
	return h.evidenceLoader().LoadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
}

func (h SupplyChainImpactHandler) owedRecorder(intent reducercontract.Intent) writer.FanOutOwedRecorder {
	return h.fanoutRunner().OwedRecorder(intent)
}

func (h SupplyChainImpactHandler) clearReplayFlag(ctx context.Context, intent reducercontract.Intent, decision fanout.ReplayClear, seen map[string]any) (bool, error) {
	return h.fanoutRunner().ClearReplayFlag(ctx, intent, decision, seen)
}

func (h SupplyChainImpactHandler) appendGoReachabilityEvidenceFacts(ctx context.Context, envelopes []facts.Envelope, budget *evidence.SupplyChainImpactEvidenceBudget, truncation *evidence.SupplyChainImpactTruncation, timing *evidence.SupplyChainImpactTiming) ([]facts.Envelope, int, []writer.GoEvidenceGeneration, error) {
	return h.evidenceLoader().AppendGoReachabilityEvidenceFacts(ctx, envelopes, budget, truncation, timing)
}

func (h SupplyChainImpactHandler) recordEvidenceHeadroom(intent reducercontract.Intent, loaded evidence.SupplyChainImpactLoadedEvidence) {
	h.evidenceLoader().RecordEvidenceHeadroom(intent, loaded)
}

func (h SupplyChainImpactHandler) evidenceBudgetLimit() int {
	return h.evidenceLoader().EvidenceBudgetLimit()
}

func (h SupplyChainImpactHandler) evidencePayloadBytesLimit() int64 {
	return h.evidenceLoader().EvidencePayloadBytesLimitMethod()
}

func (h SupplyChainImpactHandler) addHeadroomSubSignals(subSignals map[string]float64, loaded evidence.SupplyChainImpactLoadedEvidence) {
	h.evidenceLoader().AddHeadroomSubSignals(subSignals, loaded)
}

func (h SupplyChainImpactHandler) fanOutHolders(ctx context.Context, intent reducercontract.Intent, write writer.SupplyChainImpactWriteResult, cause string, early fanout.InFlightAtLoadEnd) (fanout.FanOutResult, error) {
	return h.fanoutRunner().FanOutHolders(ctx, intent, write, cause, early)
}

func (h SupplyChainImpactHandler) countSupplyChainImpactPass(ctx context.Context, mode string) {
	h.fanoutRunner().CountSupplyChainImpactPass(ctx, mode)
}
