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
//     a superseded, zero-write result before any fact load, read-model write,
//     or graph call, on every attempt, so a stale intent can never retract
//     the newer generation's topology;
//   - no prior rows on the first attempt (AttemptCount <= 1): nothing to
//     prune; return done=true with a succeeded, zero-write result (no fact
//     load, no read-model write, no graph call);
//   - no prior rows on a retry (AttemptCount > 1): return done=false. An
//     earlier attempt may have pruned the read model and then failed the
//     topology retract or the coverage write, so the retry must finish that
//     work instead of acking skipped_no_prior_rows over stale topology;
//   - prior rows: return done=false so Handle runs the fenced read-model
//     prune FIRST and the topology retract SECOND (see
//     projectReadModelAndGraph);
//   - probe error: returned wrapped so the queue retries the intent.
//
// priorRows reports the probe's HasRows answer so Handle's later outcome log
// stays truthful on a retry that found the rows already pruned. A
// fact-triggered intent, or a handler wired without an assets projector,
// returns done=false without probing.
func (h ObservabilityCoverageCorrelationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (result reducercontract.Result, done bool, priorRows bool, err error) {
	if !h.isZeroRefresh(intent) {
		return reducercontract.Result{}, false, false, nil
	}
	probe, err := h.AssetsProjector.ProbeScope(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, false, false, fmt.Errorf("zero-refresh probe observability_assets_current: %w", err)
	}
	switch {
	case probe.Superseded:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, probe.HasRows)
		return h.supersededResult(intent, "observability zero-refresh: generation superseded by active generation "+probe.ActiveGenerationID), true, probe.HasRows, nil
	case !probe.HasRows && intent.AttemptCount <= 1:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows, false)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          reducercontract.DomainObservabilityCoverageCorrelation,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "observability zero-refresh: no prior observability_assets_current rows for scope; nothing to prune",
			CanonicalWrites: 0,
		}, true, false, nil
	default:
		return reducercontract.Result{}, false, probe.HasRows, nil
	}
}

// projectReadModelAndGraph runs the assets read-model projection FIRST and
// the topology projection SECOND, on zero-refresh and fact-triggered intents
// alike.
//
// The read-model write is the only step fenced by the scope's
// advisory-locked active_generation_id check, so it must run before any
// Neo4j write. When it reports Superseded (a newer generation activated
// after the gate's probe, or this worker's lease expired and a newer
// generation already ran), the intent stops with zero graph calls: the
// topology retract deletes by generation and would otherwise wipe the newer
// generation's topology, or leave Neo4j empty while Postgres keeps the newer
// rows.
//
// A topology (or later coverage-write) failure after a successful prune is
// retried by the queue; zeroRefreshGate lets a retry (AttemptCount > 1)
// past the no-rows fast exit, so the retry reruns the idempotent zero-row
// prune and retract instead of acking skipped_no_prior_rows.
//
// superseded is true when the read-model store reported the generation
// superseded; the caller must then return a superseded result without
// further writes.
func (h ObservabilityCoverageCorrelationHandler) projectReadModelAndGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
) (quarantined []factdecode.QuarantinedFact, superseded bool, err error) {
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
	if h.TopologyWriter != nil {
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
// structured log. Callers record refreshed only after the read-model prune,
// the topology retract, and the coverage write all succeeded.
func (h ObservabilityCoverageCorrelationHandler) recordZeroRefresh(ctx context.Context, intent reducercontract.Intent, outcome string, priorRows bool) {
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLaneObservabilityAssets, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("lane", telemetry.ReadModelZeroRefreshLaneObservabilityAssets),
		slog.Bool("prior_rows", priorRows),
		slog.Int("attempt_count", intent.AttemptCount),
		slog.String("outcome", outcome),
	)
}
