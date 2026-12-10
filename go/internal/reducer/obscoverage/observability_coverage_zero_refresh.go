// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// isZeroRefresh reports whether intent takes the #12436 zero-refresh path:
// the projector marked it zero-refresh and an assets projector is wired. A
// graph-only deployment (no assets projector) keeps the normal path so its
// topology still converges.
func (h ObservabilityCoverageCorrelationHandler) isZeroRefresh(intent reducercontract.Intent) bool {
	return reducercontract.IsZeroRefresh(intent.Payload) && h.AssetsProjector != nil
}

// zeroRefreshGate decides a #12436 zero-refresh intent before any fact load.
// The projector emits one when a complete, non-first generation of an
// eligible collector carried no observability.* facts. The gate probes
// observability_assets_current and the scope's active generation while the
// handler holds the scope's reducer conflict lease, the only writer of that
// table:
//
//   - superseded (a different generation is active): return done=true with
//     a superseded, zero-write result before any graph call, so a stale
//     intent can never retract the newer generation's topology;
//   - no prior rows: nothing to prune; return done=true with a succeeded,
//     zero-write result (no fact load, no read-model write, no graph call);
//   - prior rows: return done=false so Handle retracts the topology FIRST
//     and prunes the read model SECOND (see projectReadModelAndGraph);
//   - probe error: returned wrapped so the queue retries the intent.
//
// A fact-triggered intent, or a handler wired without an assets projector,
// returns done=false without probing.
func (h ObservabilityCoverageCorrelationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, bool, error) {
	if !h.isZeroRefresh(intent) {
		return reducercontract.Result{}, false, nil
	}
	probe, err := h.AssetsProjector.ProbeScope(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, false, fmt.Errorf("zero-refresh probe observability_assets_current: %w", err)
	}
	switch {
	case probe.Superseded:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, probe.HasRows)
		return h.supersededResult(intent, "observability zero-refresh: generation superseded by active generation "+probe.ActiveGenerationID), true, nil
	case !probe.HasRows:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows, false)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          reducercontract.DomainObservabilityCoverageCorrelation,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "observability zero-refresh: no prior observability_assets_current rows for scope; nothing to prune",
			CanonicalWrites: 0,
		}, true, nil
	default:
		return reducercontract.Result{}, false, nil
	}
}

// projectReadModelAndGraph runs the assets read-model projection and the
// topology projection in the order that keeps a zero-refresh intent
// retryable.
//
// On a zero-refresh intent the idempotent topology retract runs FIRST and
// the read-model prune SECOND. The gate keys retry on the read-model rows,
// so the rows must outlive every earlier failure: if the graph write fails,
// the rows remain and the retry re-enters this path; if the prune fails
// after the graph succeeded, the rows remain and the retry reruns the
// zero-row retract before pruning. Pruning first would let a retry ack
// skipped_no_prior_rows and strand stale Neo4j topology forever.
//
// On a fact-triggered intent the read model is written first and a
// Superseded answer stops the intent before any graph write.
//
// superseded is true when the read-model store reported the generation
// superseded; the caller must then return a superseded result without
// further writes.
func (h ObservabilityCoverageCorrelationHandler) projectReadModelAndGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	zeroRefresh bool,
) (quarantined []factdecode.QuarantinedFact, superseded bool, err error) {
	if zeroRefresh && h.TopologyWriter != nil {
		if quarantined, err = h.projectTopology(ctx, intent, envelopes, quarantined); err != nil {
			return nil, false, err
		}
	}
	if h.AssetsProjector != nil {
		assetResult, projectErr := h.AssetsProjector.Project(ctx, obsassets.Request{
			ScopeID:      intent.ScopeID,
			GenerationID: intent.GenerationID,
			// A delta generation reads only changed files, so an asset
			// missing from it is not evidence the asset is gone: upsert
			// what is present and never prune the rest.
			ReconcileComplete: !observabilityDeltaGeneration(envelopes),
			Envelopes:         envelopes,
		})
		if projectErr != nil {
			return nil, false, fmt.Errorf("project observability assets read model: %w", projectErr)
		}
		if assetResult.Superseded {
			return nil, true, nil
		}
		// The projector decodes the same envelopes the decision builders
		// already decoded, so one malformed fact can arrive twice; count
		// it once.
		quarantined = factdecode.DedupeQuarantined(quarantined, assetResult.Quarantined)
	}
	if !zeroRefresh && h.TopologyWriter != nil {
		if quarantined, err = h.projectTopology(ctx, intent, envelopes, quarantined); err != nil {
			return nil, false, err
		}
	}
	return quarantined, false, nil
}

func (h ObservabilityCoverageCorrelationHandler) projectTopology(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	quarantined []factdecode.QuarantinedFact,
) ([]factdecode.QuarantinedFact, error) {
	_, _, topologyQuarantined, err := projectObservabilityTopology(ctx, h.TopologyWriter, intent.ScopeID, intent.GenerationID, envelopes)
	if err != nil {
		return nil, err
	}
	return factdecode.DedupeQuarantined(quarantined, topologyQuarantined), nil
}

// supersededResult is the zero-write result for an intent whose generation
// a newer active generation replaced. The queue acks it succeeded.
func (h ObservabilityCoverageCorrelationHandler) supersededResult(intent reducercontract.Intent, summary string) reducercontract.Result {
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainObservabilityCoverageCorrelation,
		Status:          reducercontract.ResultStatusSuperseded,
		EvidenceSummary: summary,
		CanonicalWrites: 0,
	}
}

// recordZeroRefresh emits the bounded zero-refresh outcome counter and its
// structured log. Callers record refreshed only after both the graph
// retract and the read-model prune succeeded.
func (h ObservabilityCoverageCorrelationHandler) recordZeroRefresh(ctx context.Context, intent reducercontract.Intent, outcome string, priorRows bool) {
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLaneObservabilityAssets, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("lane", telemetry.ReadModelZeroRefreshLaneObservabilityAssets),
		slog.Bool("prior_rows", priorRows),
		slog.String("outcome", outcome),
	)
}
