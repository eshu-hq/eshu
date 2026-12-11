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
//     a superseded, zero-write result before any load, read-model write, or
//     graph call, on every attempt, so a stale intent can never retract the
//     newer generation's evidence;
//   - no prior rows on the first attempt (AttemptCount <= 1): nothing to
//     prune; return done=true with a succeeded, zero-write result (no load,
//     no read-model write, no graph retract or topology write);
//   - no prior rows on a retry (AttemptCount > 1): return done=false. An
//     earlier attempt may have pruned the read models and then failed the
//     routing retract or topology write, so the retry must finish that work
//     instead of acking skipped_no_prior_rows over stale Neo4j evidence;
//   - prior rows: return done=false so Handle runs the fenced read-model
//     prune FIRST and the routing retract plus complete empty topology
//     SECOND (see projectReadModelAndGraph);
//   - probe error: returned wrapped so the queue retries the intent.
//
// priorRows reports the probe's HasRows answer so Handle's later outcome log
// stays truthful on a retry that found the rows already pruned. A
// fact-triggered intent, or a handler wired without a read-model projector,
// returns done=false without probing.
func (h IncidentRoutingMaterializationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (result reducercontract.Result, done bool, priorRows bool, err error) {
	if !h.isZeroRefresh(intent) {
		return reducercontract.Result{}, false, false, nil
	}
	probe, err := h.ReadModelProjector.ProbeScope(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, false, false, fmt.Errorf("zero-refresh probe pagerduty read models: %w", err)
	}
	switch {
	case probe.Superseded:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, probe.HasRows)
		return h.supersededResult(intent, "incident routing zero-refresh: generation superseded by active generation "+probe.ActiveGenerationID), true, probe.HasRows, nil
	case !probe.HasRows && intent.AttemptCount <= 1:
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows, false)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          reducercontract.DomainIncidentRoutingMaterialization,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "incident routing zero-refresh: no prior pagerduty_entities_current or incidents_current rows for scope; nothing to prune",
			CanonicalWrites: 0,
		}, true, false, nil
	default:
		return reducercontract.Result{}, false, probe.HasRows, nil
	}
}

// projectReadModelAndGraph runs the read-model projection FIRST and the
// graph materialization (routing retract, routing write, PagerDuty topology)
// SECOND, on zero-refresh and fact-triggered intents alike.
//
// The read-model write is the only step fenced by the scope's
// advisory-locked active_generation_id check, so it must run before any
// Neo4j write. When it reports Superseded (a newer generation activated
// after the gate's probe, or this worker's lease expired and a newer
// generation already ran), the intent stops with zero graph calls: the
// routing retract is not scoped by generation and the topology sweep
// deletes every other generation, so running either would wipe the newer
// generation's evidence, or leave Neo4j empty while Postgres keeps the newer
// rows.
//
// A graph failure after a successful prune is retried by the queue;
// zeroRefreshGate lets a retry (AttemptCount > 1) past the no-rows fast
// exit, so the retry reruns the idempotent zero-row prune and graph phase
// instead of acking skipped_no_prior_rows.
func (h IncidentRoutingMaterializationHandler) projectReadModelAndGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	rawFacts []facts.Envelope,
	inputs []IncidentRoutingEvidenceInput,
	rows []map[string]any,
) (graph routingGraphStats, quarantined []factdecode.QuarantinedFact, superseded bool, err error) {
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
	graph, graphQuarantined, err := h.materializeGraph(ctx, intent, rawFacts, inputs, rows)
	if err != nil {
		return routingGraphStats{}, nil, false, err
	}
	return graph, factdecode.DedupeQuarantined(quarantined, graphQuarantined), false, nil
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
// structured log. Callers record refreshed only after both the read-model
// prune and the graph phase succeeded.
func (h IncidentRoutingMaterializationHandler) recordZeroRefresh(ctx context.Context, intent reducercontract.Intent, outcome string, priorRows bool) {
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLanePagerDuty, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		"scope_id", intent.ScopeID,
		"generation_id", intent.GenerationID,
		"lane", telemetry.ReadModelZeroRefreshLanePagerDuty,
		"prior_rows", priorRows,
		"attempt_count", intent.AttemptCount,
		"outcome", outcome,
	)
}
