// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"strings"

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
	// rewrite (fanout_cutover.go), so skip the holder reads and reopens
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
