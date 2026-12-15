// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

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
