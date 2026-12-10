// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// isZeroRefresh reports whether intent takes the #12436 zero-refresh path:
// the projector marked it zero-refresh and a read-model projector is wired.
func (h IncidentRoutingMaterializationHandler) isZeroRefresh(intent reducercontract.Intent) bool {
	return reducercontract.IsZeroRefresh(intent.Payload) && h.ReadModelProjector != nil
}

// zeroRefreshGate decides a #12436 zero-refresh intent before the raw
// evidence load. The projector emits one when a complete, non-first
// PagerDuty or terraform_state generation carried no incident-routing or
// incident-context facts. The gate probes pagerduty_entities_current,
// incidents_current, and the scope's active generation while the handler
// holds the scope's reducer conflict lease, the only writer of those tables:
//
//   - superseded (a different generation is active): return done=true with
//     a superseded, zero-write result before any graph call, so a stale
//     intent can never retract the newer generation's evidence;
//   - no prior rows: nothing to prune; return done=true with a succeeded,
//     zero-write result (no load, no read-model write, no graph retract or
//     topology write);
//   - prior rows: return done=false so Handle retracts routing evidence and
//     writes the complete empty topology FIRST and prunes the read models
//     SECOND (see projectReadModelAndGraph);
//   - probe error: returned wrapped so the queue retries the intent.
//
// A fact-triggered intent, or a handler wired without a read-model
// projector, returns done=false without probing.
func (h IncidentRoutingMaterializationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, bool, error) {
	if !h.isZeroRefresh(intent) {
		return reducercontract.Result{}, false, nil
	}
	probe, err := h.ReadModelProjector.ProbeScope(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, false, fmt.Errorf("zero-refresh probe pagerduty read models: %w", err)
	}
	switch {
	case probe.Superseded:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, probe.HasRows)
		return h.supersededResult(intent, "incident routing zero-refresh: generation superseded by active generation "+probe.ActiveGenerationID), true, nil
	case !probe.HasRows:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows, false)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          reducercontract.DomainIncidentRoutingMaterialization,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "incident routing zero-refresh: no prior pagerduty_entities_current or incidents_current rows for scope; nothing to prune",
			CanonicalWrites: 0,
		}, true, nil
	default:
		return reducercontract.Result{}, false, nil
	}
}

// projectReadModelAndGraph runs the read-model projection and the graph
// materialization in the order that keeps a zero-refresh intent retryable.
//
// On a zero-refresh intent the idempotent graph phase (routing retract plus
// complete empty topology) runs FIRST and the read-model prune SECOND. The
// gate keys retry on the read-model rows, so the rows must outlive every
// earlier failure: if the graph fails, the rows remain and the retry
// re-enters this path; if the prune fails after the graph succeeded, the
// rows remain and the retry reruns the zero-row graph phase before pruning.
// Pruning first would let a retry ack skipped_no_prior_rows and strand stale
// Neo4j evidence forever.
//
// On a fact-triggered intent the read models are written first and a
// Superseded answer stops the intent before any graph write.
func (h IncidentRoutingMaterializationHandler) projectReadModelAndGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	rawFacts []facts.Envelope,
	inputs []IncidentRoutingEvidenceInput,
	rows []map[string]any,
	zeroRefresh bool,
) (graph routingGraphStats, quarantined []factdecode.QuarantinedFact, superseded bool, err error) {
	if zeroRefresh {
		if graph, quarantined, err = h.materializeGraph(ctx, intent, rawFacts, inputs, rows); err != nil {
			return routingGraphStats{}, nil, false, err
		}
	}
	if h.ReadModelProjector != nil {
		rmResult, projectErr := h.ReadModelProjector.Project(ctx, incidentreadmodel.Request{
			ScopeID:      intent.ScopeID,
			GenerationID: intent.GenerationID,
			// A delta generation reads only changed files, so an entity
			// missing from it is not evidence the entity is gone: upsert
			// what is present and never prune the rest.
			ReconcileComplete: !incidentDeltaGeneration(rawFacts),
			Envelopes:         rawFacts,
		})
		if projectErr != nil {
			return routingGraphStats{}, nil, false, fmt.Errorf("project incident read models: %w", projectErr)
		}
		if rmResult.Superseded {
			return routingGraphStats{}, nil, true, nil
		}
		// The projector decodes the same envelopes
		// buildIncidentRoutingEvidenceInputs already decoded, so one
		// malformed fact can arrive twice; count it once.
		quarantined = factdecode.DedupeQuarantined(quarantined, rmResult.Quarantined)
	}
	if !zeroRefresh {
		graphStats, graphQuarantined, graphErr := h.materializeGraph(ctx, intent, rawFacts, inputs, rows)
		if graphErr != nil {
			return routingGraphStats{}, nil, false, graphErr
		}
		graph = graphStats
		quarantined = factdecode.DedupeQuarantined(quarantined, graphQuarantined)
	}
	return graph, quarantined, false, nil
}

// supersededResult is the zero-write result for an intent whose generation
// a newer active generation replaced. The queue acks it succeeded.
func (h IncidentRoutingMaterializationHandler) supersededResult(intent reducercontract.Intent, summary string) reducercontract.Result {
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainIncidentRoutingMaterialization,
		Status:          reducercontract.ResultStatusSuperseded,
		EvidenceSummary: summary,
		CanonicalWrites: 0,
	}
}

// recordZeroRefresh emits the bounded zero-refresh outcome counter and its
// structured log. Callers record refreshed only after both the graph phase
// and the read-model prune succeeded.
func (h IncidentRoutingMaterializationHandler) recordZeroRefresh(ctx context.Context, intent reducercontract.Intent, outcome string, priorRows bool) {
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLanePagerDuty, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		"scope_id", intent.ScopeID,
		"generation_id", intent.GenerationID,
		"lane", telemetry.ReadModelZeroRefreshLanePagerDuty,
		"prior_rows", priorRows,
		"outcome", outcome,
	)
}
