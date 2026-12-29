// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// AuthorizedStaticSupplyChainImpactLoad is the existing static expansion
// evaluated inside the protected loader's read-only snapshot. Complete is
// false when any core evidence branch was bounded before it reached a full
// static set; suppression-only truncation remains separately fail-open.
type AuthorizedStaticSupplyChainImpactLoad struct {
	Envelopes            []facts.Envelope
	SuppressionEnvelopes []facts.Envelope
	Complete             bool
	CoverageReason       string
}

// AuthorizedStaticSupplyChainImpactExpansion runs the existing static impact
// expansion over the loader's authority-filtered fact store while its single
// repeatable-read snapshot remains open. A nil publicAdvisories selects the
// full legacy expansion for stores where protection was never onboarded
// (byte-identical to the unwired path, including the os-package advisory
// stage); a non-nil slice, even empty, selects the static-only snapshot
// the engaged path merges with its receipt-backed advisories, so legacy
// target-specific expansion cannot double-count the authorized target load.
// Callers must preserve the distinction: the loader passes literal nil only
// on the disengaged branch and the cloned advisory set on the engaged one.
type AuthorizedStaticSupplyChainImpactExpansion func(
	context.Context, factload.FactLoader, []facts.Envelope,
) (AuthorizedStaticSupplyChainImpactLoad, error)

// AuthorizedSupplyChainImpactEvidenceLoader loads static and target-local
// evidence under one current protected authority snapshot before any limit.
type AuthorizedSupplyChainImpactEvidenceLoader interface {
	ListAuthorizedSupplyChainImpactEvidence(
		context.Context, reducercontract.Intent, AuthorizedStaticSupplyChainImpactExpansion,
	) (evidence.AuthorizedSupplyChainImpactLoad, error)
}

const authorizedImpactCoverageIncompleteFailureClass = "authorized_impact_coverage_incomplete"

type authorizedImpactCoverageIncompleteError struct {
	reason string
}

func (e authorizedImpactCoverageIncompleteError) Error() string {
	return fmt.Sprintf("authorized supply chain impact coverage incomplete: %s", e.reason)
}

func (authorizedImpactCoverageIncompleteError) Retryable() bool { return true }

func (authorizedImpactCoverageIncompleteError) FailureClass() string {
	return authorizedImpactCoverageIncompleteFailureClass
}

func boundedAuthorizedImpactCoverageReason(reason string) string {
	switch reason {
	case "source_unavailable", "authority_revoked", "partial_snapshot", "cardinality_limit", "policy_unavailable":
		return reason
	default:
		return "unclassified"
	}
}

func (h SupplyChainImpactHandler) loadAuthorizedSupplyChainImpactEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
) (evidence.SupplyChainImpactLoadedEvidence, evidence.SupplyChainImpactTiming, error) {
	started := time.Now()
	var staticLoaded evidence.SupplyChainImpactLoadedEvidence
	var staticTiming evidence.SupplyChainImpactTiming
	var staticDuration time.Duration
	staticCalled := false
	staticExpansion := func(ctx context.Context, loader factload.FactLoader, publicAdvisories []facts.Envelope) (AuthorizedStaticSupplyChainImpactLoad, error) {
		if staticCalled {
			return AuthorizedStaticSupplyChainImpactLoad{}, fmt.Errorf("authorized static expansion called more than once")
		}
		staticCalled = true
		staticStarted := time.Now()
		defer func() { staticDuration = time.Since(staticStarted) }()
		staticHandler := h
		staticHandler.AuthorizedEvidenceLoader = nil
		staticHandler.RequireAuthorizedEvidenceLoader = false
		staticHandler.FactLoader = loader
		staticHandler.authorizedStaticOnly = publicAdvisories != nil
		staticHandler.authorizedStaticAdvisories = publicAdvisories
		loaded, timing, err := staticHandler.loadSupplyChainImpactEvidence(ctx, intent)
		if err != nil {
			return AuthorizedStaticSupplyChainImpactLoad{}, err
		}
		staticLoaded, staticTiming = loaded, timing
		return AuthorizedStaticSupplyChainImpactLoad{
			Envelopes: loaded.Envelopes, SuppressionEnvelopes: loaded.Envelopes,
			Complete: !loaded.Truncation.Partial(), CoverageReason: "cardinality_limit",
		}, nil
	}
	snapshot, err := h.AuthorizedEvidenceLoader.ListAuthorizedSupplyChainImpactEvidence(ctx, intent, staticExpansion)
	timing := staticTiming
	timing.LoadAuthorizedTargetsDuration = time.Since(started) - staticDuration
	if err != nil {
		return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("load authorized supply chain impact evidence: %w", factload.ClassifyFactLoadError(err))
	}
	if !staticCalled {
		return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("authorized impact loader skipped static expansion")
	}
	if !snapshot.Complete {
		reason := boundedAuthorizedImpactCoverageReason(snapshot.CoverageReason)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "authorized impact coverage incomplete",
				slog.String("failure_class", authorizedImpactCoverageIncompleteFailureClass),
				slog.String("scope_id", intent.ScopeID),
				slog.String("coverage_reason", reason))
		}
		return evidence.SupplyChainImpactLoadedEvidence{}, timing, authorizedImpactCoverageIncompleteError{reason: reason}
	}
	if !snapshot.ProtectionEngaged {
		// Protection was never onboarded: the nil advisory set above
		// selected the full legacy expansion, so the plain load already
		// carries the os-package advisory evidence the unwired path
		// carries, and the build derives the same findings. The writer
		// never sees a protected set it cannot authorize.
		return staticLoaded, timing, nil
	}
	if len(snapshot.Targets) != len(snapshot.ScanPublications) {
		return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("authorized scan targets and publication witnesses differ")
	}
	publications := make(map[string]writer.ScanImpactPublicationWitness, len(snapshot.ScanPublications))
	for _, witness := range snapshot.ScanPublications {
		if _, duplicate := publications[witness.ScanTargetID]; duplicate {
			return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("duplicate scan publication witness for %q", witness.ScanTargetID)
		}
		publications[witness.ScanTargetID] = witness
	}
	for _, target := range snapshot.Targets {
		witness, exists := publications[target.ScanTargetID]
		if !exists || witness.ScanGenerationID != target.ScanGenerationID {
			return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("authorized scan target %q lacks current publication witness", target.ScanTargetID)
		}
	}
	for _, envelope := range snapshot.StaticEnvelopes {
		if strings.HasPrefix(envelope.ScopeID, "image://derived/") {
			return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("derived fact %q entered static authorized evidence", envelope.FactID)
		}
	}
	for _, envelope := range snapshot.SuppressionEnvelopes {
		if strings.HasPrefix(envelope.ScopeID, "image://derived/") {
			return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("derived suppression %q entered static authorized evidence", envelope.FactID)
		}
	}
	assetOwned := h.isAssetOwnedPass(intent)
	if assetOwned && !strings.HasPrefix(strings.TrimSpace(intent.ScopeID), evidence.DerivedImageScopePrefix) {
		snapshot.Targets, snapshot.ScanPublications = filterAuthorizedTargetsForScope(
			strings.TrimSpace(intent.ScopeID), snapshot.Targets, snapshot.ScanPublications,
		)
	}
	hasMatchingTarget := slices.ContainsFunc(snapshot.Targets, func(target evaluate.AuthorizedScanImpactEvidence) bool {
		return target.ScanTargetID == strings.TrimSpace(intent.ScopeID)
	})
	if evidence.IsNonDerivedScannerWorkerScope(intent.ScopeID) && !hasMatchingTarget && hasRawUnreceiptedScannerEvidence(staticLoaded.Envelopes) {
		return evidence.SupplyChainImpactLoadedEvidence{}, timing, authorizedImpactCoverageIncompleteError{reason: "policy_unavailable"}
	}
	derivedFacts := 0
	advisoryFacts := 0
	analysisFacts := 0
	targetFilters := make([]evidence.SupplyChainImpactFactFilter, 0, len(snapshot.Targets)*2+2)
	targetFilters = append(targetFilters, staticLoaded.Filter, evidence.SupplyChainImpactFilter(snapshot.StaticEnvelopes))
	for _, target := range snapshot.Targets {
		derivedFacts += len(target.OSPackages) + len(target.Analyses) + len(target.Advisories)
		advisoryFacts += len(target.Advisories)
		analysisFacts += len(target.Analyses)
		targetFilters = append(targetFilters, evidence.SupplyChainImpactFilter(target.Analyses), evidence.SupplyChainImpactFilter(target.OSPackages))
	}
	staticLoaded.Envelopes = snapshot.StaticEnvelopes
	staticLoaded.AsAuthorized = &snapshot
	staticLoaded.Filter = evidence.MergeSupplyChainImpactFactFilters(targetFilters...)
	staticLoaded.ExpansionEnvelopes += derivedFacts
	staticLoaded.OsPackageAdvisoryFacts += advisoryFacts
	staticLoaded.ScannerAnalysisScopeFacts += analysisFacts
	if h.CatalogAssetIndex != nil && assetOwned && !staticLoaded.Truncation.ManifestRefused &&
		(!isOCIRegistryScopeID(intent.ScopeID) || (!staticLoaded.Truncation.Rounds && !staticLoaded.Truncation.Budget)) &&
		(hasMatchingTarget || isVerifiedStaticAssetScope(intent.ScopeID)) {
		keySeeds := make([]facts.Envelope, 0, len(snapshot.StaticEnvelopes))
		keySeeds = append(keySeeds, snapshot.StaticEnvelopes...)
		for _, target := range snapshot.Targets {
			for _, env := range target.OSPackages {
				if env.ScopeID == intent.ScopeID {
					keySeeds = append(keySeeds, env)
				}
			}
		}
		depKeys, cpeKeys := evidence.ExtractAssetKeys(isolateAssetOwnedEnvelopes(intent.ScopeID, keySeeds))
		if _, _, syncErr := h.CatalogAssetIndex.SyncAssetKeys(ctx, intent.ScopeID, intent.GenerationID, depKeys, cpeKeys); syncErr != nil {
			return evidence.SupplyChainImpactLoadedEvidence{}, timing, fmt.Errorf("sync authorized asset keys: %w", factload.ClassifyFactLoadError(syncErr))
		}
	}
	return staticLoaded, timing, nil
}

func buildAuthorizedSupplyChainImpactFindings(
	loaded evidence.SupplyChainImpactLoadedEvidence,
) ([]finding.SupplyChainImpactFinding, []factdecode.QuarantinedFact, evaluate.SupplyChainImpactBuildStats, error) {
	return buildAuthorizedSupplyChainImpactFindingsAt(loaded, time.Time{})
}

func buildAuthorizedSupplyChainImpactFindingsAt(
	loaded evidence.SupplyChainImpactLoadedEvidence,
	asOf time.Time,
) ([]finding.SupplyChainImpactFinding, []factdecode.QuarantinedFact, evaluate.SupplyChainImpactBuildStats, error) {
	// A truncated load may hold a partial alias graph: the grouping pass
	// stays disabled so no finding is keyed off a component a later, fuller
	// pass would rename (#10407 D2).
	config := loaded.AliasGroupConfig
	config.Disabled = loaded.Truncation.Partial()
	staticFindings, quarantined, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusionsWithNow(loaded.Envelopes, asOf, config)
	if err != nil || loaded.AsAuthorized == nil {
		return staticFindings, quarantined, stats, err
	}
	joins := maps.Clone(stats.OsAdvisoryJoins)
	if joins == nil {
		joins = make(map[evaluate.OsAdvisoryJoinKey]int)
	}
	representatives := maps.Clone(stats.OsRepresentativeOutcomes)
	findings, targetQuarantined, targetDropped, err := evaluate.BuildAuthorizedScanImpactFindingsWithQuarantine(
		staticFindings, loaded.AsAuthorized.Targets, joins, representatives,
	)
	stats.OsAdvisoryJoins = joins
	stats.OsRepresentativeOutcomes = representatives
	stats.ProductsDroppedByNewestCopy += targetDropped
	// Recompute over the final set: target findings settle through the same
	// selection, so their unmatched-release verdicts count beside static.
	stats.OsReleaseNotInAdvisory = evaluate.CountOSReleaseNotInAdvisory(findings)
	stats.MultiVersionRepositoryGroups = evaluate.CountMultiVersionRepositoryGroups(findings)
	stats.OsAdvisoriesJoinedViaSource = evaluate.CountOSAdvisoriesJoinedViaSource(findings)
	return findings, append(quarantined, targetQuarantined...), stats, err
}

func isVerifiedStaticAssetScope(scopeID string) bool {
	return evidence.IsAssetDirtyTriggerScope(scopeID) && !evidence.IsNonDerivedScannerWorkerScope(scopeID)
}

func hasRawUnreceiptedScannerEvidence(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		switch env.FactKind {
		case chain.VulnerabilityOSPackageFactKind, facts.ScannerWorkerAnalysisFactKind,
			facts.ScannerWorkerWarningFactKind:
			if !env.IsTombstone {
				return true
			}
		}
	}
	return false
}

func filterAuthorizedTargetsForScope(
	scopeID string,
	targets []evaluate.AuthorizedScanImpactEvidence,
	publications []writer.ScanImpactPublicationWitness,
) ([]evaluate.AuthorizedScanImpactEvidence, []writer.ScanImpactPublicationWitness) {
	var filteredTargets []evaluate.AuthorizedScanImpactEvidence
	for _, target := range targets {
		if target.ScanTargetID == scopeID {
			filteredTargets = append(filteredTargets, target)
		}
	}
	var filteredPubs []writer.ScanImpactPublicationWitness
	for _, pub := range publications {
		if pub.ScanTargetID == scopeID {
			filteredPubs = append(filteredPubs, pub)
		}
	}
	return filteredTargets, filteredPubs
}
