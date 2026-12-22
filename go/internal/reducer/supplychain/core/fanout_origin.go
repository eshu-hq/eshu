// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

const (
	// TriggerReasonStage2B1Backfill identifies coalesced dirty triggers and
	// reopened reducer work items scheduled by Stage 2B-1 convergence backfill.
	TriggerReasonStage2B1Backfill = "stage2b1_backfill"
	// PayloadKeyStage2B1Backfill marks fact_work_items reopened or enqueued by
	// a Stage 2B-1 backfill dirty trigger until that evaluation completes.
	PayloadKeyStage2B1Backfill = "stage2b1_backfill"
)

// The accessors the fan-out reads off the claiming item's payload: its origin
// stamp, its owed marker, and the one-hop decision they imply. Split out of
// fanout.go to keep that file under the repo's 500-line cap.

// fanOutOriginStamped reports whether the intent's item carries a fan-out
// origin stamp.
func fanOutOriginStamped(intent reducercontract.Intent) bool {
	value, ok := intent.Payload[PayloadKeyFanOutOrigin]
	return ok && value != nil
}

// fanOutOwed reports whether the intent's item carries the owed marker: a
// commit of this item changed rows and its fan-out has not finished.
func fanOutOwed(intent reducercontract.Intent) bool {
	owed, _ := intent.Payload[PayloadKeyFanOutOwed].(bool)
	return owed
}

// fanOutOneHop reports whether this pass is the single re-derivation a fan-out
// asked for, which re-derives its copy and stops. That is the attempt the replay
// created: a reopen of a succeeded item and the replay of a flagged one both
// leave attempt_count at 0, so the claim is attempt 1. A stamp that reaches a
// later attempt was written while a genuine pass was running and that pass then
// failed or crashed, so the retry is a genuine pass again. An owed marker means
// this item committed changes it has not finished fanning out, so it is genuine
// too, whatever stamp it carries.
func fanOutOneHop(intent reducercontract.Intent) bool {
	return fanOutOriginStamped(intent) && intent.AttemptCount <= 1 && !fanOutOwed(intent)
}

// fanOutOriginOf returns the stamp map the intent carries, or nil.
func fanOutOriginOf(intent reducercontract.Intent) map[string]any {
	stamp, _ := intent.Payload[PayloadKeyFanOutOrigin].(map[string]any)
	return stamp
}

// owedRecorder returns the recorder the writer runs inside its transaction,
// or nil when there is no port. A one-hop re-derivation records too: it fans
// out nothing of its own rewrite, but since #10411 it owes the advisory-group
// enqueue that runs after the commit, and the marker is the only durable
// record that the commit happened if the enqueue (or the process) fails
// first. The fan-out's clear conditions mirror the writer's set condition,
// so a completed one-hop pass leaves no marker behind.
func (h SupplyChainImpactHandler) owedRecorder(intent reducercontract.Intent) FanOutOwedRecorder {
	if h.FanOut == nil {
		return nil
	}
	return h.FanOut.OwedRecorder(intent)
}

// ScopedPassCVEIDs returns the sorted CVE ids the findings pass for intent
// re-derives when it runs scoped (#9779), or nil when it runs full. It is the
// Go rule the Postgres queued-holder prefilter mirrors in SQL (#10972): a
// holder may be dropped for a change only when the pass its queued item runs
// is full or scoped on a superset of that change. The storage lockstep proof
// reads it through a real claim, so the SQL and Go rules cannot drift apart
// unnoticed.
func ScopedPassCVEIDs(intent reducercontract.Intent) []string {
	return scopedPassCVEIDs(intent)
}

func withFanOutSkipVulnIntelHolders(write SupplyChainImpactWriteResult, skip bool) SupplyChainImpactWriteResult {
	write.skipVulnIntelHolders = skip
	return write
}

// isSBOMScopeID reports whether scopeID names an SBOM component scope
// (sbom://) or an SBOM-attestation document scope (sbom_attestation: or
// sbom-attestation:). SBOM passes keep the legacy holder fan-out under
// cutover so an attached oci_registry: holder still reopens on a later
// component retraction.
func isSBOMScopeID(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, sbomScopePrefix) ||
		strings.HasPrefix(s, sbomAttestationScopePrefix) ||
		strings.HasPrefix(s, sbomAttestationDashPrefix)
}

func dropVulnIntelHolders(scopes []string) []string {
	if len(scopes) == 0 {
		return scopes
	}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if strings.HasPrefix(strings.TrimSpace(s), vulnIntelScopePrefix) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// TriggerReasonSuppression marks dirty triggers emitted when an operator
// suppression pass mutates suppression state for one or more CVEs.
const TriggerReasonSuppression = "suppression"

// IsSuppressionInvalidationScope reports whether scopeID may be reopened by an
// operator suppression pass. Every owned asset scope qualifies, along with
// non-asset non-catalog scopes (such as legacy or fixture
// vulnerability_intelligence:* scopes) that hold finding supports; shared
// vuln-intel:// feeds, derived images, and operator scopes remain excluded.
func IsSuppressionInvalidationScope(scopeID string) bool {
	if IsAssetDirtyTriggerScope(scopeID) {
		return true
	}
	s := strings.TrimSpace(scopeID)
	if s == "" ||
		strings.HasPrefix(s, vulnIntelScopePrefix) ||
		strings.HasPrefix(s, derivedImageScopePrefix) ||
		strings.HasPrefix(s, "operator:") {
		return false
	}
	return true
}

func (h SupplyChainImpactHandler) postWriteFanOutAndInvalidate(
	ctx context.Context,
	intent reducercontract.Intent,
	loaded supplyChainImpactLoadedEvidence,
	envelopes []facts.Envelope,
	writeResult SupplyChainImpactWriteResult,
	fencingToken int64,
	inFlightAtLoad inFlightAtLoadEnd,
) (fanOutResult, error) {
	cutoverReady := false
	if h.CatalogAssetIndex != nil &&
		h.VulnIntelCutoverEnabled &&
		h.AssetOwnedEvaluationEnabled &&
		h.AssetIndexBackfillEnabled &&
		!strings.HasPrefix(strings.TrimSpace(intent.ScopeID), vulnIntelScopePrefix) {
		ready, readyErr := h.CatalogAssetIndex.IsCutoverReady(ctx)
		if readyErr != nil {
			return fanOutResult{}, fmt.Errorf("check cutover readiness post-write: %w", factload.ClassifyFactLoadError(readyErr))
		}
		cutoverReady = ready
	}
	writeWithState := withFanOutSkipVulnIntelHolders(
		withFanOutAffectedProducts(withFanOutOriginToken(withFanOutOrigin(withFullPassMarker(writeResult, intent, loaded), loaded.scopeFactKinds), fencingToken), intent.ScopeID, loaded.envelopes),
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
		if isSBOMScopeID(intent.ScopeID) {
			return h.fanOutHolders(ctx, intent, writeWithState, fanOutCause(loaded.scopeFactKinds), inFlightAtLoad)
		}
		fanOut, err := h.postWriteCutoverBypass(ctx, intent, writeWithState, fanOutCause(loaded.scopeFactKinds))
		if err != nil {
			return fanOutResult{}, err
		}
		if err := h.invalidateOperatorSuppressionAssets(ctx, intent, envelopes, writeResult, cutoverReady); err != nil {
			return fanOut, err
		}
		return fanOut, nil
	}
	fanOut, err := h.fanOutHolders(ctx, intent, writeWithState, fanOutCause(loaded.scopeFactKinds), inFlightAtLoad)
	if err != nil {
		return fanOutResult{}, err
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
	write SupplyChainImpactWriteResult,
	cause string,
) (fanOutResult, error) {
	result := fanOutResult{cause: cause}
	if h.FanOut == nil {
		return result, nil
	}
	stamped := fanOutOriginStamped(intent)
	owed := fanOutOwed(intent)
	state := newFanOutState(intent, write)
	stampCVEs := fanOutStampCVEIDs(intent)
	// Pre-existing continuation debt always drains: a pass that changed
	// nothing, owes nothing, and carries no stamp must still clear
	// fanout_remaining / fanout_sbom_remaining recorded by an earlier
	// claim, or the item re-pends on every claim without ever draining.
	if !stamped && !owed && len(write.ChangedCVEIDs) == 0 && len(write.TouchedGroupIDs) == 0 &&
		len(fanOutRemaining(intent)) == 0 && len(fanOutSBOMRemaining(intent)) == 0 {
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
	decision := decideReplayClear(write, stampCVEs, state.ExpectedOrigin)
	state.ExpectedOriginIgnoresToken = decision.ignoreToken
	result.stampCompare = stampCompareMode(decision.ignoreToken)
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("stamp_compare", result.stampCompare))
	clear, err := h.clearReplayFlag(ctx, intent, decision, state.ExpectedOrigin)
	if err != nil {
		return fanOutResult{cause: cause}, err
	}
	result.replayCleared = clear
	if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
		return fanOutResult{cause: cause}, fanOutError{err}
	}
	return result, nil
}
