// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// emitOSAdvisoryUpstreamGroups records one counter point per non-zero
// (source, result) cell.
func (h SupplyChainImpactHandler) emitOSAdvisoryUpstreamGroups(ctx context.Context, cells map[evaluate.OsUpstreamGroupKey]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSAdvisoryUpstreamGroups == nil {
		return
	}
	for key, count := range cells {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSAdvisoryUpstreamGroups.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(key.Source),
			telemetry.AttrResult(key.Result),
		))
	}
}

func (h SupplyChainImpactHandler) emitAffectedProductDiff(ctx context.Context, intent reducercontract.Intent, rep writer.AffectedProductDiffReport) {
	if !rep.Decided() || rep.Action == writer.SuppressionDiffSkipKind || h.Logger == nil {
		return
	}
	h.Logger.InfoContext(ctx, "supply chain impact affected product diff",
		slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
		slog.String("scope_id", intent.ScopeID),
		slog.String("generation_id", intent.GenerationID),
		slog.String("intent_id", intent.IntentID),
		slog.String("action", string(rep.Action)),
		slog.String("baseline", rep.Baseline),
		slog.Int("diff_rows", rep.Rows),
		slog.Int("changed_cve_ids", len(rep.CveIDs)),
		slog.Int("walk_truncated", rep.WalkTruncated),
		slog.Int("statements", rep.Statements),
		slog.String("duration", rep.Duration.String()),
	)
}

// emitOSAdvisoryReleaseSelections records one counter point per non-zero
// joined (vendor, release result) cell. Not-joined cells carry no result and
// are left to the join counter.
func (h SupplyChainImpactHandler) emitOSAdvisoryReleaseSelections(ctx context.Context, joins map[evaluate.OsAdvisoryJoinKey]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSAdvisoryReleaseSelections == nil {
		return
	}
	for key, count := range joins {
		if count == 0 || key.Outcome != evaluate.OsAdvisoryJoinOutcomeJoined || key.Release == "" {
			continue
		}
		h.Instruments.SupplyChainImpactOSAdvisoryReleaseSelections.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(key.Vendor),
			telemetry.AttrResult(key.Release),
		))
	}
}

// emitSeverityDecisions records one severity outcome per finding. It runs once
// per reducer pass after the write, beside the other per-finding counters, and
// adds at most four series.
func (h SupplyChainImpactHandler) emitSeverityDecisions(ctx context.Context, findings []scfinding.SupplyChainImpactFinding) {
	if h.Instruments == nil || h.Instruments.SupplyChainSeverityDecisions == nil {
		return
	}
	counts := make(map[string]int64, 4)
	for _, finding := range findings {
		counts[scfinding.SupplyChainSeverityOutcome(finding)]++
	}
	for outcome, count := range counts {
		h.Instruments.SupplyChainSeverityDecisions.Add(ctx, count, metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
			telemetry.AttrOutcome(outcome),
		))
	}
}

// emitRekey records one pass's re-key outcome and its suppression carry
// magnitudes, and merges the re-key sub-signals into the pass result. It
// runs at the pass dispatcher, next to the suppression carry tally, and
// follows the emitFanOut pattern: one counter add per re-key pass with the
// closed outcome label, conditional adds for the carried/orphaned
// magnitudes, magnitudes as result sub-signals. A pass with no genuine
// group-identity change counts nothing and reports zero magnitudes,
// unless it dropped suppression coverage (split plus the orphan
// magnitude). Bounded
// labels only: the outcome is the closed four-set; no group, CVE, or
// advisory id ever reaches a metric attribute.
func (h SupplyChainImpactHandler) emitRekey(ctx context.Context, writeResult writer.SupplyChainImpactWriteResult, carry suppress.SuppressionCarryTally, subSignals map[string]float64) {
	outcome, count := writer.ClassifyRekeyOutcome(writeResult.Rekey, carry.Orphaned)
	subSignals[writer.RekeyGroupsTouchedSubSignal] = float64(len(writeResult.Rekey.Groups))
	subSignals[writer.RekeyFindingsRekeyedSubSignal] = float64(writeResult.Rekey.Findings)
	subSignals[writer.RekeyRowsTombstonedSubSignal] = float64(writeResult.Rekey.Tombstoned)
	if !count {
		return
	}
	if h.Instruments == nil || h.Instruments.SupplyChainImpactRekeyTotal == nil {
		return
	}
	h.Instruments.SupplyChainImpactRekeyTotal.Add(ctx, 1,
		metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
			telemetry.AttrOutcome(string(outcome)),
		),
	)
	if carry.Carried > 0 && h.Instruments.SupplyChainImpactSuppressionCarriedViaMember != nil {
		h.Instruments.SupplyChainImpactSuppressionCarriedViaMember.Add(ctx, int64(carry.Carried),
			metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				telemetry.AttrOutcome(string(outcome)),
			),
		)
	}
	if carry.Orphaned > 0 && h.Instruments.SupplyChainImpactSuppressionOrphanedBySplit != nil {
		h.Instruments.SupplyChainImpactSuppressionOrphanedBySplit.Add(ctx, int64(carry.Orphaned),
			metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				telemetry.AttrOutcome(string(outcome)),
			),
		)
	}
}

// emitStaleCopyRepairs counts one pass's retraction-state flips by closed
// transition on eshu_dp_supply_chain_impact_stale_copy_repairs_total. It runs
// right after the writer commit, before the projection enqueue and the holder
// fan-out that can still fail the pass: a retry finds the copy already in its
// new state and repairs nothing, so a count deferred past those steps would be
// lost. A pass whose transaction rolled back returns an error first and counts
// nothing. Labels are the two-valued transition; no scope, CVE, finding, or
// fact id ever reaches a metric attribute.
func (h SupplyChainImpactHandler) emitStaleCopyRepairs(ctx context.Context, repairs writer.StaleCopyRepairs) {
	h.Instruments.RecordSupplyChainImpactStaleCopyRepairs(ctx, telemetry.SupplyChainImpactStaleCopyTransitionActiveToRetracted, int64(repairs.ActiveToRetracted))
	h.Instruments.RecordSupplyChainImpactStaleCopyRepairs(ctx, telemetry.SupplyChainImpactStaleCopyTransitionRetractedToActive, int64(repairs.RetractedToActive))
}

// recordOSRepresentativeOutcomes emits one counter point per non-zero cell and
// writes the outcome totals into the pass's result sub-signals.
func (h SupplyChainImpactHandler) recordOSRepresentativeOutcomes(
	ctx context.Context,
	stats evaluate.SupplyChainImpactBuildStats,
	subSignals map[string]float64,
) {
	subSignals[evaluate.OsRepresentativesJoinedSubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeJoined))
	subSignals[evaluate.OsRepresentativesReselectedSubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeReselected))
	subSignals[evaluate.OsRepresentativesOtherAnchorSubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeOtherAnchor))
	subSignals[evaluate.OsRepresentativesNoJoinableSubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeNoJoinable))
	subSignals[evaluate.OsRepresentativesNoInstalledRowSubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeNoInstalledRow))
	subSignals[evaluate.OsRepresentativesNoJoinableIdentitySubSignal] = float64(stats.OsRepresentativesWithOutcome(evaluate.OsRepresentativeNoJoinableIdentity))
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSRepresentativeJoins == nil {
		return
	}
	for key, count := range stats.OsRepresentativeOutcomes {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSRepresentativeJoins.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(key.Vendor),
			telemetry.AttrOutcome(key.Outcome),
		))
	}
}

// emitOSReleaseNotInAdvisory records one counter point per non-zero vendor
// cell.
func (h SupplyChainImpactHandler) emitOSReleaseNotInAdvisory(ctx context.Context, counts map[string]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSReleaseNotInAdvisory == nil {
		return
	}
	for vendor, count := range counts {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSReleaseNotInAdvisory.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(vendor),
		))
	}
}

// emitOSAdvisoryJoins records one counter point per non-zero (vendor,
// outcome) cell.
func (h SupplyChainImpactHandler) emitOSAdvisoryJoins(ctx context.Context, joins map[evaluate.OsAdvisoryJoinKey]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSAdvisoryJoins == nil {
		return
	}
	for key, count := range joins {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSAdvisoryJoins.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(key.Vendor),
			telemetry.AttrOutcome(key.Outcome),
		))
	}
}

// recordBuildStats emits the OS advisory join counter and writes the build
// counts into the pass's result sub-signals.
func (h SupplyChainImpactHandler) recordBuildStats(
	ctx context.Context,
	stats evaluate.SupplyChainImpactBuildStats,
	subSignals map[string]float64,
) {
	h.emitOSAdvisoryJoins(ctx, stats.OsAdvisoryJoins)
	h.emitOSAdvisoryReleaseSelections(ctx, stats.OsAdvisoryJoins)
	h.emitOSReleaseNotInAdvisory(ctx, stats.OsReleaseNotInAdvisory)
	h.emitOSAdvisoryUpstreamGroups(ctx, stats.OsUpstreamGroups)
	h.emitAliasAdvisoryGroups(ctx, stats)
	subSignals[evaluate.OsAdvisoriesGroupedSubSignal] = float64(stats.OsAdvisoriesWithGrouping(evaluate.OsUpstreamGrouped))
	subSignals[evaluate.OsAdvisoriesUngroupedSubSignal] = float64(stats.OsAdvisoriesWithGrouping(evaluate.OsUpstreamUngrouped))
	subSignals[evaluate.AliasAdvisoryGroupsSubSignal] = float64(stats.AliasGroupsGrouped())
	subSignals[evaluate.AliasAdvisoryGroupsQuarantinedSubSignal] = float64(stats.AliasGroupsQuarantined())
	h.recordOSRepresentativeOutcomes(ctx, stats, subSignals)
	subSignals[evaluate.NegatedProductsExcludedSubSignal] = float64(stats.NegatedProductsExcluded)
	subSignals[evaluate.ProductsDroppedByNewestCopySubSignal] = float64(stats.ProductsDroppedByNewestCopy)
	subSignals[evaluate.OsAdvisoriesConsideredSubSignal] = float64(stats.OsAdvisoriesConsidered())
	subSignals[evaluate.OsAdvisoriesJoinedSubSignal] = float64(stats.OsAdvisoriesJoined())
	subSignals[evaluate.OsAdvisoriesJoinedViaSourceSubSignal] = float64(stats.OsAdvisoriesJoinedViaSource)
	subSignals[evaluate.OsAdvisoriesReleaseMatchedSubSignal] = float64(stats.OsAdvisoriesWithRelease(evaluate.OsAdvisoryReleaseMatched))
	subSignals[evaluate.OsAdvisoriesReleaseUnlistedSubSignal] = float64(stats.OsAdvisoriesWithRelease(evaluate.OsAdvisoryReleaseUnlisted))
	subSignals[evaluate.OsAdvisoriesReleaseUntaggedSubSignal] = float64(stats.OsAdvisoriesWithRelease(evaluate.OsAdvisoryReleaseUntagged))
	subSignals[evaluate.OsAdvisoriesVendorLineMismatchSubSignal] = float64(stats.OsAdvisoriesWithRelease(evaluate.OsAdvisoryReleaseVendorLineMismatch))
	subSignals[evaluate.OsAdvisoriesVendorLineUnknownSubSignal] = float64(stats.OsAdvisoriesWithRelease(evaluate.OsAdvisoryReleaseVendorLineUnknown))
	subSignals[evaluate.OsReleaseNotInAdvisorySubSignal] = float64(stats.OsReleaseNotInAdvisoryTotal())
	subSignals[evaluate.MultiVersionRepositoryGroupsSubSignal] = float64(stats.MultiVersionRepositoryGroups)
	subSignals[evaluate.CpeConsumptionMatchesSubSignal] = float64(stats.CpeConsumptionMatches)
}

func (h SupplyChainImpactHandler) postWriteFanOutAndInvalidate(
	ctx context.Context,
	intent reducercontract.Intent,
	loaded evidence.SupplyChainImpactLoadedEvidence,
	envelopes []facts.Envelope,
	writeResult writer.SupplyChainImpactWriteResult,
	fencingToken int64,
	inFlightAtLoad fanout.InFlightAtLoadEnd,
) (fanout.FanOutResult, error) {
	cutoverReady := false
	if h.CatalogAssetIndex != nil &&
		h.VulnIntelCutoverEnabled &&
		h.AssetOwnedEvaluationEnabled &&
		h.AssetIndexBackfillEnabled &&
		!strings.HasPrefix(strings.TrimSpace(intent.ScopeID), evidence.VulnIntelScopePrefix) {
		ready, readyErr := h.CatalogAssetIndex.IsCutoverReady(ctx)
		if readyErr != nil {
			return fanout.FanOutResult{}, fmt.Errorf("check cutover readiness post-write: %w", factload.ClassifyFactLoadError(readyErr))
		}
		cutoverReady = ready
	}
	writeWithState := fanout.WithFanOutSkipVulnIntelHolders(
		fanout.WithFanOutAffectedProducts(writer.WithFanOutOriginToken(writer.WithFanOutOrigin(withFullPassMarker(writeResult, intent, loaded), loaded.ScopeFactKinds), fencingToken), intent.ScopeID, loaded.Envelopes),
		cutoverReady && h.isAssetOwnedPass(intent),
	)
	// Under active cutover no holder holds a stale copy of this pass's
	// rewrite (postWriteCutoverBypass), so skip the holder reads and reopens
	// entirely and keep only this pass's own state bookkeeping — except for
	// SBOM scopes. An sbom:// or sbom-attestation: pass retracting
	// components must still reopen its attached oci_registry: holder: the
	// attachment Ack (attachment_wait.go) only wakes deferred passes of the
	// same (scope, generation) and never dirty-triggers an
	// already-succeeded OCI scope on a later component retraction.
	// writeWithState already skips vuln-intel:// holders under cutover, so
	// legacy holds converge through retraction while asset holders reopen.
	if cutoverReady {
		// SBOM scopes are asset dirty-trigger scopes, for which
		// invalidateOperatorSuppressionAssets is a documented no-op, so
		// the arm is just the legacy holder fan-out with the error
		// contract of fanOutHolders.
		if fanout.IsSBOMScopeID(intent.ScopeID) {
			return h.fanOutHolders(ctx, intent, writeWithState, fanout.FanOutCause(loaded.ScopeFactKinds), inFlightAtLoad)
		}
		fanOut, err := h.postWriteCutoverBypass(ctx, intent, writeWithState, fanout.FanOutCause(loaded.ScopeFactKinds))
		if err != nil {
			return fanout.FanOutResult{}, err
		}
		if err := h.invalidateOperatorSuppressionAssets(ctx, intent, envelopes, writeResult, cutoverReady); err != nil {
			return fanOut, err
		}
		return fanOut, nil
	}
	fanOut, err := h.fanOutHolders(ctx, intent, writeWithState, fanout.FanOutCause(loaded.ScopeFactKinds), inFlightAtLoad)
	if err != nil {
		return fanout.FanOutResult{}, err
	}
	if err := h.invalidateOperatorSuppressionAssets(ctx, intent, envelopes, writeResult, cutoverReady); err != nil {
		return fanOut, err
	}
	return fanOut, nil
}

// The cutover fan-out bypass (#11943 Stage 2B-3 PR1) closes the last runtime
// gap before retiring FindHolderScopes: under active cutover every pass that
// reaches postWriteFanOutAndInvalidate owns its findings exclusively, so no
// holder read can name a scope this pass made stale.
//
// Why the bypass is safe (the accuracy case the bypass must keep proving):
//   - Advisory changes arrive at every impacted asset directly: the
//     vuln-intel:// cutover pass syncs the catalog index and runs
//     InvalidateImpactedAssets over prior-plus-current keys, CVEs, and the
//     winners_cve_owner_idx arm before any asset pass runs, so each asset
//     re-derives from set-based dirty triggers instead of holder reopens.
//   - Operator-suppression changes invalidate the same way: the operator pass
//     still calls invalidateOperatorSuppressionAssets, which joins
//     winners_cve_owner_idx and coalesces asset dirty triggers.
//   - Asset-to-asset SBOM coupling (an sbom:// or sbom-attestation: pass
//     whose components an oci_registry: scope attached) keeps the legacy
//     holder fan-out with vuln-intel:// holders skipped: the attachment Ack
//     (attachment_wait.go) only wakes deferred passes of the same
//     (scope, generation) and never dirty-triggers an already-succeeded OCI
//     scope on a later component retraction, so the fan-out reopen is what
//     re-derives it. Every other asset re-derives from its own generation
//     plus the catalog, never from a sibling asset's rows
//     (isolateAssetOwnedEnvelopes).
//   - Legacy vuln-intel:// holder copies are retracted, not reopened: the
//     cutover vuln-intel:// pass writes Findings: nil for its own scope and
//     the quiescent-scope retraction sweep drains the rest, so reopening them
//     would only re-pend tombstoned scopes.
//
// The bypass therefore performs only the durable bookkeeping a pass owes its
// own item — consume the origin stamp, drain continuation debt, clear the owed
// marker, clear the replay flag when the pass proved disjoint — with zero
// holder reads and zero reopens. UpdateFanOutState, ClearReplayFlagIfStampSeen,
// and invalidateOperatorSuppressionAssets keep their exact legacy contracts.
// The bypass emits no fan-out counters (there was no fan-out); suppression
// invalidation keeps its own.
func (h SupplyChainImpactHandler) postWriteCutoverBypass(
	ctx context.Context,
	intent reducercontract.Intent,
	write writer.SupplyChainImpactWriteResult,
	cause string,
) (fanout.FanOutResult, error) {
	result := fanout.FanOutResult{Cause: cause}
	if h.FanOut == nil {
		return result, nil
	}
	stamped := evidence.FanOutOriginStamped(intent)
	owed := evidence.FanOutOwed(intent)
	state := fanout.NewFanOutState(intent, write)
	stampCVEs := evidence.FanOutStampCVEIDs(intent)
	// Pre-existing continuation debt always drains: a pass that changed
	// nothing, owes nothing, and carries no stamp must still clear
	// fanout_remaining / fanout_sbom_remaining recorded by an earlier
	// claim, or the item re-pends on every claim without ever draining.
	if !stamped && !owed && len(write.ChangedCVEIDs) == 0 && len(write.TouchedGroupIDs) == 0 &&
		len(scfinding.FanOutRemaining(intent)) == 0 && len(scfinding.FanOutSBOMRemaining(intent)) == 0 {
		return result, nil
	}
	// Drain continuation debt instead of carrying it: under cutover every
	// holder the list names converges without fan-out (asset scopes via
	// catalog dirty triggers, vuln-intel scopes via retraction), so carrying
	// the list would re-pend this item on every claim without ever draining.
	state.ReplaceRemaining = true
	state.Remaining = nil
	state.SBOMRemaining = nil
	// The clear condition mirrors fanOutHolders exactly: a commit that
	// changed rows or touched an advisory group owes the marker, and an
	// owed rerun clears what its earlier attempt recorded.
	state.ClearOwed = owed || len(write.ChangedCVEIDs) > 0 || len(write.TouchedGroupIDs) > 0
	decision := fanout.DecideReplayClear(write, stampCVEs, state.ExpectedOrigin)
	state.ExpectedOriginIgnoresToken = decision.IgnoreToken
	result.StampCompare = fanout.StampCompareMode(decision.IgnoreToken)
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("stamp_compare", result.StampCompare))
	clear, err := h.clearReplayFlag(ctx, intent, decision, state.ExpectedOrigin)
	if err != nil {
		return fanout.FanOutResult{Cause: cause}, err
	}
	result.ReplayCleared = clear
	if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
		return fanout.FanOutResult{Cause: cause}, scfinding.FanOutError{Err: err}
	}
	return result, nil
}

// emitAliasAdvisoryGroups records one counter point per non-zero (result)
// cell, one group-size histogram point per grouped component, and the pass
// compute duration.
func (h SupplyChainImpactHandler) emitAliasAdvisoryGroups(ctx context.Context, stats evaluate.SupplyChainImpactBuildStats) {
	if h.Instruments == nil {
		return
	}
	if h.Instruments.SupplyChainImpactOSAdvisoryAliasGroups != nil {
		for key, count := range stats.AliasGroups {
			if count == 0 {
				continue
			}
			h.Instruments.SupplyChainImpactOSAdvisoryAliasGroups.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrResult(key.Result),
			))
		}
	}
	if h.Instruments.SupplyChainImpactAdvisoryGroupSize != nil {
		for _, size := range stats.AliasGroupSizes {
			h.Instruments.SupplyChainImpactAdvisoryGroupSize.Record(ctx, float64(size))
		}
	}
	if h.Instruments.SupplyChainImpactAdvisoryGroupComputeDuration != nil && stats.AliasGroupCompute > 0 {
		h.Instruments.SupplyChainImpactAdvisoryGroupComputeDuration.Record(ctx, stats.AliasGroupCompute.Seconds())
	}
}

// requireSupportsReady runs the entry gate when the fan-out port carries one. A
// handler with no fan-out port, or a port with no gate, reads no supports.
func (h SupplyChainImpactHandler) requireSupportsReady(ctx context.Context) error {
	gate, ok := h.FanOut.(scfinding.SupplyChainImpactSupportsGate)
	if !ok || h.FanOut == nil {
		return nil
	}
	return gate.RequireSupportsReady(ctx)
}

// countGoEvidenceRecheckAbort counts a write the go-evidence recheck or its shared
// lock refused, by closed reason (#11327). Any other error counts nothing.
func (h SupplyChainImpactHandler) countGoEvidenceRecheckAbort(ctx context.Context, err error) {
	var changed *writer.SupplyChainImpactGoEvidenceChangedError
	if errors.As(err, &changed) {
		h.Instruments.RecordSupplyChainImpactGoEvidenceRecheckAbort(ctx, changed.Cause)
	}
}
