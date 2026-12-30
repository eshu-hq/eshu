// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// loadManifestDependencyEvidence runs the manifest-dependency load stage:
// the manifest rows one pass matches against, whether the read refused a
// reached delta-active scope's base, and the stage duration on timing. A
// refusal is incomplete evidence, not a failed load — refused reports true
// with no rows and no error, and the caller marks the pass partial (#10109).
func (h SupplyChainImpactHandler) loadManifestDependencyEvidence(
	ctx context.Context,
	envelopes []facts.Envelope,
	filterEnvelopes []facts.Envelope,
	scoped *evidence.ScopedSupplyChainImpactScope,
	timing *evidence.SupplyChainImpactTiming,
) ([]facts.Envelope, bool, error) {
	started := time.Now()
	dependencies, refused, err := h.loadScopedPackageManifestDependencyFacts(ctx, envelopes, filterEnvelopes, scoped)
	timing.LoadManifestDependenciesDuration = time.Since(started)
	if err != nil {
		return nil, false, fmt.Errorf("load active package manifest dependency facts: %w", err)
	}
	return dependencies, refused, nil
}

// applySupplyChainImpactSecurityAlertScope runs the security-alert scoping
// tail of loadSupplyChainImpactEvidence as one timed step: when the pass
// carries provider alerts, evidence outside their scope is dropped and the
// scoped-out count is reported. It returns the scoped evidence, whether
// scoping applied, how many envelopes it removed, and the post-scope count.
func applySupplyChainImpactSecurityAlertScope(
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	timing *evidence.SupplyChainImpactTiming,
) ([]facts.Envelope, bool, int, int) {
	preCount := len(envelopes)
	started := time.Now()
	applied := evidence.SupplyChainImpactUsesSecurityAlertScope(intent, envelopes)
	if applied {
		envelopes = evidence.ScopeSupplyChainImpactEvidenceToSecurityAlerts(envelopes)
	}
	timing.SecurityAlertScopingDuration = time.Since(started)
	postCount := len(envelopes)
	scopedOut := 0
	if applied && preCount > postCount {
		scopedOut = preCount - postCount
	}
	return envelopes, applied, scopedOut, postCount
}

func (h SupplyChainImpactHandler) isAssetOwnedPass(intent reducercontract.Intent) bool {
	return h.AssetOwnedEvaluationEnabled && h.CatalogAssetIndex != nil && evidence.IsAssetDirtyTriggerScope(intent.ScopeID)
}

func isOCIRegistryScopeID(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, evidence.OciRegistryScopePrefix) ||
		strings.HasPrefix(s, evidence.OciRegistryDashPrefix) ||
		strings.HasPrefix(s, evidence.OciURIScopePrefix)
}

func (h SupplyChainImpactHandler) requireCatalogAssetIndexReady(ctx context.Context, intent reducercontract.Intent) error {
	if !h.isAssetOwnedPass(intent) {
		return nil
	}
	ready, err := h.CatalogAssetIndex.IsAssetOwnedEvalReady(ctx)
	if err != nil {
		return fmt.Errorf("check supply chain impact catalog/asset index readiness: %w", factload.ClassifyFactLoadError(err))
	}
	if !ready {
		return &finding.SupplyChainImpactCatalogAssetIndexNotReadyError{ScopeID: intent.ScopeID}
	}
	return nil
}

// loadAssetOwnedScopeSeeds loads an owned asset scope's own manifest or OS
// package facts, atomically replaces its asset_dependency_keys / asset_cpe_keys,
// and fetches matching active advisories via vuln_catalog_*_index (#11943 Stage 2B-1).
func (h SupplyChainImpactHandler) loadAssetOwnedScopeSeeds(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
) ([]facts.Envelope, bool, error) {
	var manifestRefused bool
	if evidence.IsGitRepositoryScopeID(intent.ScopeID) {
		manifestRows, refused, err := h.CatalogAssetIndex.LoadEffectiveAssetManifestEnvelopes(ctx, intent.ScopeID, intent.GenerationID)
		if err != nil {
			return nil, false, fmt.Errorf("load effective asset manifest envelopes: %w", factload.ClassifyFactLoadError(err))
		}
		manifestRefused = refused
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, manifestRows...)
	}
	if evidence.IsNonDerivedScannerWorkerScope(intent.ScopeID) {
		osFacts, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, []string{
			chain.VulnerabilityOSPackageFactKind,
			facts.ScannerWorkerAnalysisFactKind,
		})
		if err != nil {
			return nil, false, fmt.Errorf("load non-derived scanner worker os package facts: %w", factload.ClassifyFactLoadError(err))
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, osFacts...)
	}
	if h.authorizedStaticOnly {
		return envelopes, manifestRefused, nil
	}
	depKeys, cpeKeys := evidence.ExtractAssetKeys(envelopes)
	if !manifestRefused && !isOCIRegistryScopeID(intent.ScopeID) {
		if _, _, err := h.CatalogAssetIndex.SyncAssetKeys(ctx, intent.ScopeID, intent.GenerationID, depKeys, cpeKeys); err != nil {
			return nil, false, fmt.Errorf("sync asset dependency/cpe keys: %w", factload.ClassifyFactLoadError(err))
		}
	}
	if len(depKeys) > 0 || len(cpeKeys) > 0 {
		catalogEnvelopes, err := h.CatalogAssetIndex.LoadMatchingCatalogEnvelopes(ctx, depKeys, cpeKeys)
		if err != nil {
			return nil, false, fmt.Errorf("load matching catalog advisories: %w", factload.ClassifyFactLoadError(err))
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, catalogEnvelopes...)
	}
	return envelopes, manifestRefused, nil
}

// syncOCIAttachedAssetKeysAndCatalog runs after active evidence loads attached
// SBOM components for an OCI scope so its asset keys stay indexed and matching
// catalog advisories are pulled in before classification.
func (h SupplyChainImpactHandler) syncOCIAttachedAssetKeysAndCatalog(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	scoped *evidence.ScopedSupplyChainImpactScope,
) ([]facts.Envelope, error) {
	if h.authorizedStaticOnly || !h.isAssetOwnedPass(intent) || !isOCIRegistryScopeID(intent.ScopeID) {
		return envelopes, nil
	}
	isolated := isolateAssetOwnedEnvelopes(intent.ScopeID, envelopes)
	depKeys, cpeKeys := evidence.ExtractAssetKeys(isolated)
	if !truncation.Rounds && !truncation.Budget && !truncation.ManifestRefused {
		if _, _, err := h.CatalogAssetIndex.SyncAssetKeys(ctx, intent.ScopeID, intent.GenerationID, depKeys, cpeKeys); err != nil {
			return nil, fmt.Errorf("sync oci attached asset keys: %w", factload.ClassifyFactLoadError(err))
		}
	}
	if len(depKeys) == 0 && len(cpeKeys) == 0 {
		return envelopes, nil
	}
	catalogEnvelopes, err := h.CatalogAssetIndex.LoadMatchingCatalogEnvelopes(ctx, depKeys, cpeKeys)
	if err != nil {
		return nil, fmt.Errorf("load matching catalog advisories for oci scope: %w", factload.ClassifyFactLoadError(err))
	}
	before := len(envelopes)
	envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, catalogEnvelopes...)
	if len(envelopes) == before {
		return envelopes, nil
	}
	// Follow transitive CVE/alias/EPSS/KEV/suppression chains for newly
	// discovered catalog CVEs through the bounded multi-hop loop.
	followFilter := evidence.SupplyChainImpactFilter(catalogEnvelopes)
	followFilter.PackageIDs, followFilter.SeedPackageIDs = nil, nil
	followFilter.PURLs, followFilter.SeedPURLs = nil, nil
	followFilter.ProductCriteria, followFilter.SeedProductCriteria = nil, nil
	followFilter.AssetOwnedOnly = true
	followFilter.OwnerScopeID = intent.ScopeID
	if !followFilter.Empty() {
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
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, followLoaded...)
	}
	return envelopes, nil
}

// isolateAssetOwnedEnvelopes drops consumer facts owned by foreign asset scopes
// so an asset-owned pass classifies strictly its own packages, components, OS
// packages, and alerts against the complete catalog/enrichment graph.
func isolateAssetOwnedEnvelopes(ownScopeID string, envelopes []facts.Envelope) []facts.Envelope {
	ownScopeID = strings.TrimSpace(ownScopeID)
	if ownScopeID == "" || !evidence.IsAssetDirtyTriggerScope(ownScopeID) {
		return envelopes
	}
	ownRepos := make(map[string]struct{})
	attachedDocs := make(map[string]struct{})
	ociScope := isOCIRegistryScopeID(ownScopeID)
	alertScope := evidence.IsSecurityAlertScopeID(ownScopeID)
	if ociScope {
		ownDigests := make(map[string]struct{})
		for _, env := range envelopes {
			if strings.TrimSpace(env.ScopeID) != ownScopeID {
				continue
			}
			for _, key := range []string{"digest", "resolved_digest", "subject_digest", "referrer_digest"} {
				if d := payloadcore.PayloadStr(env.Payload, key); d != "" {
					ownDigests[d] = struct{}{}
				}
			}
		}
		for _, env := range envelopes {
			if env.FactKind != reducercontract.SBOMAttestationAttachmentFactKind {
				continue
			}
			if _, ok := ownDigests[payloadcore.PayloadStr(env.Payload, "subject_digest")]; ok {
				if doc := payloadcore.PayloadStr(env.Payload, "document_id"); doc != "" {
					attachedDocs[doc] = struct{}{}
				}
			}
		}
	}
	var alertRepoNames map[string]struct{}
	if evidence.IsGitRepositoryScopeID(ownScopeID) || alertScope {
		for _, env := range envelopes {
			if strings.TrimSpace(env.ScopeID) != ownScopeID {
				continue
			}
			for _, key := range []string{"repo_id", "repository_id"} {
				if r := payloadcore.PayloadStr(env.Payload, key); r != "" {
					ownRepos[r] = struct{}{}
				}
			}
		}
		if alertScope {
			alertRepoNames = evidence.SecurityAlertOwnedRepositories(envelopes, ownRepos)
		}
	}
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, env := range envelopes {
		envScope := strings.TrimSpace(env.ScopeID)
		switch env.FactKind {
		case factload.FactKindContentEntity:
			if envScope == ownScopeID || (alertScope && evidence.SecurityAlertEnvelopeOwned(env, ownRepos, alertRepoNames)) {
				out = append(out, env)
			}
		case correlation.PackageConsumptionFactKind:
			if envScope == ownScopeID {
				out = append(out, env)
				continue
			}
			if evidence.IsGitRepositoryScopeID(ownScopeID) {
				if _, ok := ownRepos[payloadcore.PayloadStr(env.Payload, "repository_id")]; ok {
					out = append(out, env)
				}
			} else if alertScope && evidence.SecurityAlertEnvelopeOwned(env, ownRepos, alertRepoNames) {
				out = append(out, env)
			}
		case chain.SBOMComponentFactKind:
			if envScope == ownScopeID {
				out = append(out, env)
				continue
			}
			if ociScope {
				if _, ok := attachedDocs[payloadcore.PayloadStr(env.Payload, "document_id")]; ok {
					out = append(out, env)
				}
			}
		case chain.VulnerabilityOSPackageFactKind, facts.ScannerWorkerAnalysisFactKind,
			chain.PackageRegistryPackageFactKind, facts.SecurityAlertRepositoryAlertFactKind:
			if envScope == ownScopeID {
				out = append(out, env)
			}
		default:
			out = append(out, env)
		}
	}
	return out
}

// handleVulnIntelStage2B synchronizes vuln_catalog_*_index, runs set-based
// catalog->asset dirty invalidation, and enforces the fail-closed Stage 2B
// cutover gate on vuln-intel:// scopes (#11943 Stage 2B-1).
// Returns handled=true when cutover is active (skipping legacy finding writes
// and FindHolderScopes/tokens_v4 fan-out).
func (h SupplyChainImpactHandler) handleVulnIntelStage2B(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, bool, error) {
	if h.CatalogAssetIndex == nil || !strings.HasPrefix(strings.TrimSpace(intent.ScopeID), evidence.VulnIntelScopePrefix) {
		return reducercontract.Result{}, false, nil
	}
	if !h.AssetIndexBackfillEnabled && !h.AssetOwnedEvaluationEnabled && !h.VulnIntelCutoverEnabled {
		return reducercontract.Result{}, false, nil
	}
	ownEnvelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, supplyChainImpactFactKinds())
	if err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("load vuln-intel catalog facts: %w", factload.ClassifyFactLoadError(err))
	}
	pkgKeys, cpeKeys, cveIDs := evidence.ExtractVulnCatalogKeys(ownEnvelopes)
	cveIDs = finding.UnionSortedStrings(cveIDs, evidence.ExtractVulnInvalidationCVEIDs(ownEnvelopes))
	scopeKinds := make([]string, 0, len(ownEnvelopes))
	for _, env := range ownEnvelopes {
		scopeKinds = append(scopeKinds, env.FactKind)
	}
	cause := fanout.FanOutCause(scopeKinds)

	// Snapshot prior catalog keys before committing SyncVulnCatalogIndex so:
	// 1. Any asset pass running LoadMatchingCatalogEnvelopes after Sync commits sees the new catalog keys, AND
	// 2. Any asset pass whose SyncAssetKeys committed before InvalidateImpactedAssets sees a dirty trigger over prior ∪ new keys (no lost wake).
	priorPkgKeys, priorCPEKeys, priorCVEs, err := h.CatalogAssetIndex.SnapshotPriorCatalogKeys(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("snapshot prior vuln catalog keys: %w", factload.ClassifyFactLoadError(err))
	}
	if _, _, err := h.CatalogAssetIndex.SyncVulnCatalogIndex(ctx, intent.ScopeID, intent.GenerationID, pkgKeys, cpeKeys); err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("sync vuln catalog index: %w", factload.ClassifyFactLoadError(err))
	}
	invPkgKeys := unionComparable(priorPkgKeys, pkgKeys)
	invCPEKeys := unionComparable(priorCPEKeys, cpeKeys)
	invCVEs := finding.UnionSortedStrings(priorCVEs, cveIDs)
	invResult, err := h.CatalogAssetIndex.InvalidateImpactedAssets(ctx, intent.ScopeID, intent.GenerationID, cause, invCVEs, invPkgKeys, invCPEKeys)
	if err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("invalidate impacted assets for vuln-intel scope: %w", factload.ClassifyFactLoadError(err))
	}

	if !h.VulnIntelCutoverEnabled {
		return reducercontract.Result{}, false, nil
	}
	// Fail-closed cutover gate: requires BOTH companion flags AND converged
	// supply_chain_impact_catalog_asset_index_state.
	cutoverAllowed := false
	refusalReason := ""
	switch {
	case !h.AssetIndexBackfillEnabled:
		refusalReason = "asset_index_backfill_disabled"
	case !h.AssetOwnedEvaluationEnabled:
		refusalReason = "asset_owned_evaluation_disabled"
	default:
		ready, readyErr := h.CatalogAssetIndex.IsCutoverReady(ctx)
		if readyErr != nil {
			return reducercontract.Result{}, true, fmt.Errorf("check vuln-intel cutover readiness: %w", factload.ClassifyFactLoadError(readyErr))
		}
		if !ready {
			refusalReason = "catalog_asset_index_state_not_converged"
		} else {
			cutoverAllowed = true
		}
	}
	if !cutoverAllowed {
		h.Instruments.RecordSupplyChainImpactEvaluationMode(ctx, telemetry.SupplyChainImpactEvalModeVulnIntelCutoverRefused)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact vuln-intel cutover refused: preconditions unmet",
				slog.String("scope_id", intent.ScopeID),
				slog.String("generation_id", intent.GenerationID),
				slog.String("reason", refusalReason),
			)
		}
		return reducercontract.Result{}, false, nil
	}

	// Cutover active: stop vuln-intel:// finding writes (retract any pre-cutover
	// legacy rows on this vuln-intel:// scope) and skip legacy FindHolderScopes
	// / tokens_v4 / HolderMassEstimator fan-out completely.
	h.Instruments.RecordSupplyChainImpactEvaluationMode(ctx, telemetry.SupplyChainImpactEvalModeVulnIntelCutover)
	fencingToken, err := h.FencingTokenIssuer.NextSupplyChainImpactFencingToken(ctx)
	if err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("issue supply chain impact fencing token for cutover: %w", err)
	}
	writeRes, err := h.Writer.WriteSupplyChainImpactFindings(ctx, writer.SupplyChainImpactWrite{
		IntentID:       intent.IntentID,
		ScopeID:        intent.ScopeID,
		GenerationID:   intent.GenerationID,
		SourceSystem:   intent.SourceSystem,
		Cause:          intent.Cause,
		Findings:       nil,
		ScopeFactKinds: scopeKinds,
		FencingToken:   fencingToken,
	})
	if err != nil {
		h.emitWriteSuperseded(ctx, intent, fencingToken, err)
		return reducercontract.Result{}, true, err
	}
	// Clear any leftover legacy fan-out state without invoking FindHolderScopes.
	if h.FanOut != nil && (evidence.FanOutOriginStamped(intent) || evidence.FanOutOwed(intent) || len(finding.FanOutRemaining(intent)) > 0) {
		state := fanout.FanOutState{
			ReplaceRemaining: true,
			Remaining:        nil,
			ConsumeOrigin:    evidence.FanOutOriginStamped(intent),
			ExpectedOrigin:   fanout.FanOutOriginOf(intent),
			ClearOwed:        true,
		}
		if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
			return reducercontract.Result{}, true, finding.FanOutError{Err: fmt.Errorf("clear cutover vuln-intel fan-out state: %w", err)}
		}
	}
	signals := map[string]float64{
		"eval_mode_vuln_intel_cutover": 1,
		"catalog_pkg_keys":             float64(len(pkgKeys)),
		"catalog_cpe_keys":             float64(len(cpeKeys)),
		"asset_invalidation_targets":   float64(invResult.TotalTargets),
		"asset_dirty_inserted":         float64(invResult.Inserted),
		"asset_dirty_coalesced":        float64(invResult.Coalesced),
		"facts_retracted":              float64(writeRes.FactsRetracted),
	}
	summary := fmt.Sprintf("vuln-intel cutover: pkg_keys=%d cpe_keys=%d invalidated=%d retracted=%d",
		len(pkgKeys), len(cpeKeys), invResult.TotalTargets, writeRes.FactsRetracted)
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainSupplyChainImpact,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: summary,
		CanonicalWrites: writeRes.CanonicalWrites,
		SubSignals:      signals,
		// #13175/#11920: clear unbounded interest (ProducerRelevant=false) so
		// Ack skips migration 382's legacy trigger and completion fanout skips this row.
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, false),
	}, true, nil
}

// invalidateOperatorSuppressionAssets enqueues asset dirty triggers via
// supply_chain_impact_winners_cve_owner_idx when an operator suppression pass
// commits under Stage 2B-1 so owned asset scopes recompute suppression state.
func (h SupplyChainImpactHandler) invalidateOperatorSuppressionAssets(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	write writer.SupplyChainImpactWriteResult,
	cutoverActive bool,
) error {
	if h.CatalogAssetIndex == nil || (!h.AssetOwnedEvaluationEnabled && !h.VulnIntelCutoverEnabled) {
		return nil
	}
	scopeID := strings.TrimSpace(intent.ScopeID)
	if evidence.IsAssetDirtyTriggerScope(scopeID) || strings.HasPrefix(scopeID, evidence.VulnIntelScopePrefix) {
		return nil
	}
	if !strings.HasPrefix(scopeID, "operator:") &&
		len(write.SuppressionCVEIDs) == 0 &&
		!hasVulnerabilitySuppressionEnvelope(envelopes) {
		return nil
	}
	cveIDs := finding.UnionSortedStrings(evidence.ExtractVulnInvalidationCVEIDs(envelopes), write.SuppressionCVEIDs)
	cveIDs = finding.UnionSortedStrings(cveIDs, write.ChangedCVEIDs)
	if len(cveIDs) == 0 {
		return nil
	}
	if _, err := h.CatalogAssetIndex.InvalidateImpactedAssets(ctx, intent.ScopeID, intent.GenerationID, fanout.FanOutCauseSuppression, cveIDs, nil, nil); err != nil {
		if cutoverActive {
			return fmt.Errorf("invalidate operator suppression assets: %w", factload.ClassifyFactLoadError(err))
		}
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact operator suppression asset invalidation failed",
				slog.String("scope_id", intent.ScopeID),
				slog.String("error", err.Error()),
			)
		}
	}
	return nil
}

func hasVulnerabilitySuppressionEnvelope(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.FactKind == chain.VulnerabilitySuppressionFactKind {
			return true
		}
	}
	return false
}

func (h SupplyChainImpactHandler) recordImpactEvaluationMode(ctx context.Context, intent reducercontract.Intent) {
	if h.isAssetOwnedPass(intent) {
		h.Instruments.RecordSupplyChainImpactEvaluationMode(ctx, telemetry.SupplyChainImpactEvalModeAssetOwned)
		return
	}
	h.Instruments.RecordSupplyChainImpactEvaluationMode(ctx, telemetry.SupplyChainImpactEvalModeLegacy)
}
