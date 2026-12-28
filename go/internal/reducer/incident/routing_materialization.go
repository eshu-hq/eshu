// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const incidentRoutingEvidenceSource = "reducer/incident-routing"

// EvidenceSource returns the evidence-source string for reducer-owned
// incident-routing evidence writes. Repository retirement (#10822 S3)
// retracts under the same source, so it reads the constant here rather
// than restating the literal.
func EvidenceSource() string { return incidentRoutingEvidenceSource }

// IncidentRoutingEvidenceLoader loads the RAW incident-routing evidence for one
// scope generation: the incident-context and incident-routing fact envelopes
// (payloads undecoded) plus the declared PagerDuty routing evidence from
// content_entities metadata. The reducer decodes the fact payloads through the
// typed contracts seam itself (buildIncidentRoutingEvidenceInputs), so a
// malformed fact dead-letters as a per-fact input_invalid quarantine rather than
// silently reading an empty-string field in the storage layer.
type IncidentRoutingEvidenceLoader interface {
	LoadIncidentRoutingRawEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) (IncidentRoutingRawEvidence, error)
}

// IncidentRoutingEvidenceWriter writes and retracts reducer-owned
// IncidentRoutingEvidence graph nodes and relationships.
type IncidentRoutingEvidenceWriter interface {
	WriteIncidentRoutingEvidence(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIncidentRoutingEvidence(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

// IncidentReadModelProjector projects one scope generation's PagerDuty
// incident_routing.* and incident.* facts into pagerduty_entities_current and
// incidents_current (#12235) and answers the #12436 zero-refresh probe (does
// the scope own any row in either table, and is the generation still
// active?). *incidentreadmodel.Projector implements it.
type IncidentReadModelProjector interface {
	Project(ctx context.Context, req incidentreadmodel.Request) (incidentreadmodel.Result, error)
	ProbeScope(ctx context.Context, scopeID, generationID string) (incidentreadmodel.ScopeProbe, error)
}

// WorkItemTracking re-resolves (:Incident)-[:TRACKED_BY]->(:WorkItem) for the
// work items whose links name an incident of a committed generation (#12263).
// *graphmodel.Projector (reducer/workitem/graphmodel) implements it.
type WorkItemTracking interface {
	ReconcileIncidentTracking(ctx context.Context, scopeID, generationID string, records []facts.Envelope) error
}

// IncidentRoutingMaterializationHandler reduces one PagerDuty incident-routing
// materialization intent into exact graph evidence rows.
type IncidentRoutingMaterializationHandler struct {
	Loader             IncidentRoutingEvidenceLoader
	Writer             IncidentRoutingEvidenceWriter
	ReadModelProjector IncidentReadModelProjector
	// WorkItemTracking, when set, runs after the graph phase of every
	// non-superseded generation. Its error fails the intent.
	WorkItemTracking WorkItemTracking
	// FindingCorrelation, when set, runs after the graph phase of every
	// non-superseded generation and re-resolves TRIGGERED_BY_FINDING from
	// the generation's incident evidence. Its error fails the intent.
	FindingCorrelation   FindingCorrelation
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Instruments          *telemetry.Instruments
	// Clock times the graph phase for the completion log. Nil falls back
	// to clock.System() so replay and tests can inject a deterministic
	// clock.
	Clock clock.Clock
}

func (h IncidentRoutingMaterializationHandler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// Handle executes one incident-routing materialization intent.
func (h IncidentRoutingMaterializationHandler) Handle(
	ctx context.Context, intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainIncidentRoutingMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"incident routing materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.Loader == nil {
		return reducercontract.Result{}, fmt.Errorf("incident routing materialization loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("incident routing materialization writer is required")
	}
	result, done, priorRows, err := h.zeroRefreshGate(ctx, intent)
	if err != nil || done {
		return result, err
	}

	loadStart := time.Now()
	raw, err := h.Loader.LoadIncidentRoutingRawEvidence(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load incident routing evidence: %w", err)
	}
	loadDuration := time.Since(loadStart)

	// Decode the raw fact payloads through the typed contracts seam. A fact
	// missing a required field is quarantined per-fact as input_invalid and
	// skipped while every valid fact still projects; any other decode error is
	// fatal and aborts the intent for durable triage.
	inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(raw)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("decode incident routing evidence: %w", err)
	}
	extractStart := time.Now()
	rows, tally := extractIncidentRoutingRowsForInputs(inputs)
	extractDuration := time.Since(extractStart)

	zeroRefresh := h.isZeroRefresh(intent)
	graph, projectionQuarantined, superseded, err := h.projectReadModelAndGraph(ctx, intent, raw.Facts, inputs, rows)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if superseded {
		if zeroRefresh {
			h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, priorRows)
		}
		return h.supersededResult(intent, "incident routing: generation superseded at the fenced read-model write; no graph write"), nil
	}
	quarantined = factdecode.DedupeQuarantined(quarantined, projectionQuarantined)
	if h.WorkItemTracking != nil {
		if err := h.WorkItemTracking.ReconcileIncidentTracking(ctx, intent.ScopeID, intent.GenerationID, raw.Facts); err != nil {
			return reducercontract.Result{}, fmt.Errorf("reconcile incident work item tracking: %w", err)
		}
	}
	if h.FindingCorrelation != nil {
		evidence := incidentFindingEvidence(intent.ScopeID, intent.GenerationID, raw.Facts)
		if err := h.FindingCorrelation.ReconcileIncidents(ctx, intent.ScopeID, intent.GenerationID, evidence); err != nil {
			return reducercontract.Result{}, fmt.Errorf("reconcile incident security findings: %w", err)
		}
	}
	if zeroRefresh {
		// The fenced read-model prune and the graph phase both landed;
		// count refreshed exactly once.
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeRefreshed, priorRows)
	}

	h.recordEvidenceCounter(ctx, rows, tally)
	// Emit the visible per-fact dead-letter for every quarantined malformed fact
	// (metric + structured log), and surface the count on the per-intent signal.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainIncidentRoutingMaterialization, intent.ScopeID, intent.GenerationID, quarantined,
	)
	slog.Info(
		"incident routing materialization completed",
		"scope_id", intent.ScopeID,
		"generation_id", intent.GenerationID,
		"incident_count", len(inputs),
		"graph_rows", len(rows),
		"input_invalid_facts", inputInvalidCount,
		"materialized", tally.materialized,
		"skipped", tally.skipped,
		"skip_retract", graph.skipRetract,
		"load_duration_s", loadDuration.Seconds(),
		"extract_duration_s", extractDuration.Seconds(),
		"retract_duration_s", graph.retractDuration.Seconds(),
		"write_duration_s", graph.writeDuration.Seconds(),
		"total_duration_s", time.Since(totalStart).Seconds(),
	)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainIncidentRoutingMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("materialized %d incident-routing graph evidence row(s) from %d incident packet(s)", len(rows), len(inputs)),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// incidentDeltaGeneration reports whether any repository fact in the
// generation is flagged delta_generation by the git collector. PagerDuty
// collector scopes carry no repository fact and are always complete;
// git-declared scopes are complete only on a full snapshot.
func incidentDeltaGeneration(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.FactKind == factload.FactKindRepository && payloadcore.DeltaPayloadBool(env.Payload, "delta_generation") {
			return true
		}
	}
	return false
}

func extractIncidentRoutingRowsForInputs(
	inputs []IncidentRoutingEvidenceInput,
) ([]map[string]any, incidentRoutingProjectionTally) {
	total := newIncidentRoutingProjectionTally()
	var rows []map[string]any
	for _, input := range inputs {
		inputRows, tally := ExtractIncidentRoutingEvidenceRows(input)
		rows = append(rows, inputRows...)
		for key, count := range tally.materialized {
			total.materialized[key] += count
		}
		for key, count := range tally.skipped {
			total.skipped[key] += count
		}
	}
	return rows, total
}

func (h IncidentRoutingMaterializationHandler) recordEvidenceCounter(
	ctx context.Context,
	rows []map[string]any,
	tally incidentRoutingProjectionTally,
) {
	if h.Instruments == nil || h.Instruments.IncidentRoutingEvidence == nil {
		return
	}
	type key struct {
		outcome string
		source  string
		kind    string
	}
	counts := make(map[key]int, len(rows)+len(tally.skipped))
	for _, row := range rows {
		counts[key{
			outcome: incidentRoutingTruthExact,
			source:  payloadcore.FirstNonBlank(payloadcore.AnyToString(row["source_class"]), "unknown"),
			kind:    payloadcore.FirstNonBlank(payloadcore.AnyToString(row["slot"]), "routing"),
		}]++
	}
	for outcome, count := range tally.skipped {
		if count == 0 {
			continue
		}
		counts[key{outcome: outcome, source: "provenance", kind: "routing"}] += count
	}
	for key, count := range counts {
		h.Instruments.IncidentRoutingEvidence.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainIncidentRoutingMaterialization)),
			telemetry.AttrOutcome(key.outcome),
			telemetry.AttrSource(key.source),
			telemetry.AttrKind(key.kind),
		))
	}
}

// routingGraphStats reports the graph phase of one intent for the
// completion log.
type routingGraphStats struct {
	skipRetract     bool
	retractDuration time.Duration
	writeDuration   time.Duration
}

// materializeGraph retracts the scope's routing graph evidence (unless this
// is the scope's first generation), writes the generation's routing rows,
// and materializes the #12236 PagerDuty topology when the wired writer
// supports it. Every step is idempotent under retry.
func (h IncidentRoutingMaterializationHandler) materializeGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	rawFacts []facts.Envelope,
	inputs []IncidentRoutingEvidenceInput,
	rows []map[string]any,
) (routingGraphStats, []factdecode.QuarantinedFact, error) {
	var stats routingGraphStats
	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return stats, nil, err
	}
	stats.skipRetract = skipRetract
	if !skipRetract {
		retractStart := h.now()
		if err := h.Writer.RetractIncidentRoutingEvidence(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			incidentRoutingEvidenceSource,
		); err != nil {
			return stats, nil, fmt.Errorf("retract incident routing graph evidence: %w", err)
		}
		stats.retractDuration = h.now().Sub(retractStart)
	}
	if len(rows) > 0 {
		writeStart := h.now()
		if err := h.Writer.WriteIncidentRoutingEvidence(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			incidentRoutingEvidenceSource,
		); err != nil {
			return stats, nil, fmt.Errorf("write incident routing graph evidence: %w", err)
		}
		stats.writeDuration = h.now().Sub(writeStart)
	}
	// #12236: materialize the PagerDuty topology (services, escalation
	// policies, schedules, incidents, and their exact bridges) when the
	// wired writer supports it. The batch is independent of the routing
	// evidence rows above and idempotent under retry.
	if topologyWriter, ok := h.Writer.(PagerDutyTopologyWriter); ok {
		quarantined, err := projectPagerDutyTopology(ctx, topologyWriter, intent.ScopeID, intent.GenerationID, inputs, rawFacts)
		if err != nil {
			return stats, nil, err
		}
		return stats, quarantined, nil
	}
	return stats, nil, nil
}

func (h IncidentRoutingMaterializationHandler) shouldSkipRetract(
	ctx context.Context,
	intent reducercontract.Intent,
) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for incident routing retract: %w", err)
	}
	return !hasPrior, nil
}
