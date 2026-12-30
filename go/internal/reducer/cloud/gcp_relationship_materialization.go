// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/evidence"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// GCPRelationshipMaterializationDomainDefinition returns the additive definition
// for GCP relationship edge projection. It is additive (not part of
// DefaultDomainDefinitions) because the handler requires an explicitly wired GCP
// edge writer and FactLoader; registering it without them would silently drop
// every intent (issue #2348).
func GCPRelationshipMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainGCPRelationshipMaterialization,
		Summary: "project gcp_cloud_relationship facts into canonical GCP relationship graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "gcp_relationship_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// gcpRelationshipEvidenceSource tags GCP relationship edges written by this
// reducer so the prior-generation retract path scopes its delete to
// reducer-owned GCP relationship edges and never touches edges owned by other
// writers. It aliases the Layer 0 contract so the sole-creator census holds
// exactly one literal definition (in contract/evidence).
var gcpRelationshipEvidenceSource = evidence.GCPRelationshipEvidenceSource()

// GCPRelationshipEvidenceSource returns the evidence-source string for
// reducer-owned GCP relationship edges, exported so cmd/reducer can wire the
// ProjectedSourceEdgeBackfiller against the same value this handler uses.
func GCPRelationshipEvidenceSource() string { return gcpRelationshipEvidenceSource }

// GCPRelationshipMaterializationHandler reduces one GCP relationship
// materialization follow-up into canonical GCP relationship edge writes. It
// gates on the GraphProjectionPhaseCanonicalNodesCommitted readiness phase that
// reducercontract.DomainGCPResourceMaterialization publishes on the CloudResource keyspace under
// the gcp_resource_materialization:<scope> acceptance unit, so edges never
// resolve against a generation whose GCP nodes have not committed. It then loads
// the scope generation's gcp_cloud_resource and gcp_cloud_relationship facts,
// resolves both endpoints to CloudResource uids through a bounded in-memory join
// index keyed by full resource name (no per-edge graph round trip), and hands
// the resolved batch to the edge writer. Unresolved, partial, and unsupported
// relationships are counted and logged, never written and never dropped
// silently (issue #2348).
type GCPRelationshipMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter CloudResourceEdgeWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has
	// been published for the intent's scope generation. A nil lookup keeps the
	// gate open (test wiring); production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// reducercontract.PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// Ledger records and enumerates source CloudResource uids of projected GCP
	// relationship edges so retraction can enumerate uids from the ledger and
	// use anchored-delete instead of scanning the whole :CloudResource label.
	// Nil preserves the pre-ledger whole-scope retract (RetractCloudResourceEdges).
	Ledger      reducercontract.ProjectedSourceLedger
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
}

// Handle executes one GCP relationship materialization intent.
func (h GCPRelationshipMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainGCPRelationshipMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"gcp relationship materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("gcp relationship materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("gcp relationship materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerGCPRelationshipMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	// Readiness gate: edges may only resolve against nodes the same generation
	// already committed. If the canonical-nodes phase is not yet published, the
	// intent re-enters the durable queue (retryable) rather than writing edges
	// against a node set that does not exist yet.
	if !h.canonicalNodesReady(intent) {
		return reducercontract.Result{}, gcpRelationshipNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := time.Now()
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.GCPCloudResourceFactKind, cloud.GCPCloudRelationshipFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for gcp relationship materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	resourceEnvelopes, relationshipEnvelopes := splitGCPFactEnvelopes(envelopes)

	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractGCPRelationshipEdgeRows(
		resourceEnvelopes, relationshipEnvelopes, intent.ScopeID)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed gcp_cloud_resource or gcp_cloud_relationship
	// fact (a missing required identity field) is quarantined as a visible
	// input_invalid dead-letter — counter + structured error log — while every
	// valid relationship still materializes its edge below.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if h.Ledger != nil {
			uids, err := h.Ledger.ListSourceUIDsForScopes(ctx, gcpRelationshipEvidenceSource, []string{intent.ScopeID})
			if err != nil {
				return reducercontract.Result{}, fmt.Errorf("list source uids for gcp relationship retract: %w", err)
			}
			if err := h.EdgeWriter.RetractCloudResourceEdgesByUIDs(
				ctx, uids, []string{intent.ScopeID}, gcpRelationshipEvidenceSource,
			); err != nil {
				return reducercontract.Result{}, fmt.Errorf("retract canonical gcp relationship edges by uids: %w", err)
			}
			if err := h.Ledger.PruneForScopes(ctx, gcpRelationshipEvidenceSource, []string{intent.ScopeID}); err != nil {
				return reducercontract.Result{}, fmt.Errorf("prune gcp relationship projected sources: %w", err)
			}
		} else if err := h.EdgeWriter.RetractCloudResourceEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			gcpRelationshipEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical gcp relationship edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		if h.Ledger != nil {
			uids := payloadcore.SourceUIDsFromRowsByKey(rows, "source_uid")
			if len(uids) > 0 {
				if err := h.Ledger.RecordProjectedSources(
					ctx, gcpRelationshipEvidenceSource, intent.ScopeID, intent.GenerationID, uids, time.Now(),
				); err != nil {
					return reducercontract.Result{}, fmt.Errorf("record gcp relationship projected sources: %w", err)
				}
			}
		}
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteCloudResourceEdges(ctx, rows, intent.ScopeID, intent.GenerationID, gcpRelationshipEvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical gcp relationship edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	h.recordTally(ctx, tally)
	timing := gcpRelationshipMaterializationTiming{
		intent:            intent,
		resourceFactCount: len(resourceEnvelopes),
		relationshipCount: len(relationshipEnvelopes),
		edgeCount:         len(rows),
		tally:             tally,
		skipRetract:       skipRetract,
		loadDuration:      loadDuration,
		extractDuration:   extractDuration,
		retractDuration:   retractDuration,
		writeDuration:     writeDuration,
		totalDuration:     time.Since(totalStart),
	}
	logGCPRelationshipMaterializationCompleted(ctx, timing)
	h.recordMetrics(ctx, timing)

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainGCPRelationshipMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d gcp relationship edge(s) from %d relationship fact(s); %d skipped; %d input_invalid fact(s) quarantined",
			len(rows),
			len(relationshipEnvelopes),
			tally.skippedCount(),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h GCPRelationshipMaterializationHandler) recordMetrics(
	ctx context.Context,
	timing gcpRelationshipMaterializationTiming,
) {
	if h.Instruments == nil {
		return
	}
	recordGCPMaterializationFact(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, cloud.GCPCloudResourceFactKind, timing.resourceFactCount)
	recordGCPMaterializationFact(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, cloud.GCPCloudRelationshipFactKind, timing.relationshipCount)
	recordGCPMaterializationGraphWrites(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "edge", timing.edgeCount)
	recordGCPMaterializationDuration(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "load_facts", timing.loadDuration)
	recordGCPMaterializationDuration(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "extract", timing.extractDuration)
	if !timing.skipRetract {
		recordGCPMaterializationDuration(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "retract", timing.retractDuration)
	}
	if timing.edgeCount > 0 {
		recordGCPMaterializationDuration(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "graph_write", timing.writeDuration)
	}
	recordGCPMaterializationDuration(ctx, h.Instruments, reducercontract.DomainGCPRelationshipMaterialization, "total", timing.totalDuration)
}

// canonicalNodesReady reports whether the GCP node materialization
// canonical-nodes-committed phase is published for this intent's scope
// generation. The phase key is derived the same way reducercontract.DomainGCPResourceMaterialization
// publishes it (the shared gcp_resource_materialization:<scope> acceptance unit
// carried on the intent's entity key), so the lookup matches the published row.
// A nil lookup keeps the gate open for test wiring.
func (h GCPRelationshipMaterializationHandler) canonicalNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	state, ok := gpphase.StateForIntentValue(
		intent,
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		time.Now().UTC(),
	)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(state.Key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

// shouldSkipRetract mirrors the AWS relationship domain: skip the prior-edge
// retract on the very first generation for a scope (no prior edges to remove)
// and only on the first attempt, so a retried attempt still cleans up a partial
// prior write.
func (h GCPRelationshipMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for gcp relationship retract: %w", err)
	}
	return !hasPrior, nil
}

// recordTally emits the GCP edge-projection counter dimensioned by
// (relationship_type, join_mode), matching the AWS materialization telemetry
// shape. Every relationship fact lands in exactly one bounded mode bucket
// (full_resource_name for materialized edges; unresolved / partial / unsupported
// / invalid_type / empty_type / unknown_state for the reasons an edge was not
// written). Invalid or missing relationship types are represented by bounded
// sentinels, so the metric cardinality stays bounded and an operator can alert
// on the resolution-failure rate.
func (h GCPRelationshipMaterializationHandler) recordTally(ctx context.Context, tally gcpRelationshipEdgeTally) {
	if h.Instruments == nil || h.Instruments.GCPRelationshipEdges == nil {
		return
	}
	for key, count := range tally.byRelTypeMode {
		h.Instruments.GCPRelationshipEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrRelationshipType(key.relationshipType),
			telemetry.AttrJoinMode(key.mode),
		))
	}
}

// splitGCPFactEnvelopes partitions a mixed envelope slice into resource and
// relationship facts in one pass so the join index and edge facts are built from
// a single bounded load.
func splitGCPFactEnvelopes(envelopes []facts.Envelope) (resources, relationships []facts.Envelope) {
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.GCPCloudResourceFactKind:
			resources = append(resources, env)
		case cloud.GCPCloudRelationshipFactKind:
			relationships = append(relationships, env)
		}
	}
	return resources, relationships
}

// GCPRelationshipNodesNotReadyFailureClass identifies an in-handler
// readiness-gate miss: the GCP relationship edge intent ran before
// reducercontract.DomainGCPResourceMaterialization published its cloud_resource_uid
// canonical-nodes-committed phase for the same acceptance unit. The durable
// claim gate (reducerClaimReadinessRequirementsSQL in
// go/internal/storage/postgres/queue/reducer/readiness_sql.go) normally holds
// the intent until the phase commits, so this class is the defense-in-depth
// path for a claim-gate / handler-derivation disagreement or a phase
// retracted between claim and handle, not the common case. The reducer queue
// treats it as a non-counting retry class so a readiness miss never erodes
// the retry budget and dead-letters a still-pending edge intent the
// succeeded-only reopen path would not reopen, mirroring
// KubernetesCorrelationNodesNotReadyFailureClass and
// SecretsIAMEndpointNotReadyFailureClass. Before this enrollment GCP
// relationship intents had neither defense: a transient upstream graph-write
// failure on the dependency permanently dead-lettered dependent GCP edge
// work.
const GCPRelationshipNodesNotReadyFailureClass = "gcp_relationship_nodes_not_ready"

// gcpRelationshipNodesNotReadyError marks the readiness-gate miss as retryable
// so the durable queue re-runs the intent once GCP nodes commit, instead of
// failing terminally or writing edges against absent nodes.
type gcpRelationshipNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e gcpRelationshipNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical gcp cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (gcpRelationshipNodesNotReadyError) Retryable() bool { return true }

func (gcpRelationshipNodesNotReadyError) FailureClass() string {
	return GCPRelationshipNodesNotReadyFailureClass
}

// gcpRelationshipMaterializationTiming groups stage durations and the resolution
// tally so the completion log identifies fact-load, extraction, retract, and
// graph-write time, plus why relationships did not materialize.
type gcpRelationshipMaterializationTiming struct {
	intent            reducercontract.Intent
	resourceFactCount int
	relationshipCount int
	edgeCount         int
	tally             gcpRelationshipEdgeTally
	skipRetract       bool
	loadDuration      time.Duration
	extractDuration   time.Duration
	retractDuration   time.Duration
	writeDuration     time.Duration
	totalDuration     time.Duration
}

func logGCPRelationshipMaterializationCompleted(
	ctx context.Context,
	timing gcpRelationshipMaterializationTiming,
) {
	// A cross-scope endpoint is an invariant violation, not graceful
	// degradation: the fact loader is scoped by (scope_id, generation_id), so a
	// non-zero count means facts from another scope reached this join and would
	// have been written under this intent's scope_id (#6162). It gets its own
	// WARN because the completion line below is INFO, and #6162 went undiagnosed
	// for weeks precisely because its only evidence sat in an INFO burst.
	if count := timing.tally.crossScopeCount(); count > 0 {
		slog.WarnContext(
			ctx, "gcp relationship materialization refused cross-scope endpoints",
			log.ScopeID(timing.intent.ScopeID),
			log.GenerationID(timing.intent.GenerationID),
			log.Domain(string(timing.intent.Domain)),
			slog.Int("cross_scope_endpoint_count", count),
			slog.String("cross_scope_endpoint_by_type", payloadcore.FormatTally(timing.tally.crossScopeEndpoint)),
		)
	}
	slog.InfoContext(
		ctx, "gcp relationship materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("gcp_resource_fact_count", timing.resourceFactCount),
		slog.Int("relationship_fact_count", timing.relationshipCount),
		slog.Int("edge_count", timing.edgeCount),
		slog.Int("resolved_count", timing.tally.resolvedCount()),
		slog.Int("skipped_count", timing.tally.skippedCount()),
		slog.String("by_mode", payloadcore.FormatTally(timing.tally.byMode)),
		slog.String("unresolved_target_by_type", payloadcore.FormatTally(timing.tally.unresolved)),
		slog.String("unresolved_source_by_type", payloadcore.FormatTally(timing.tally.unresolvedSource)),
		slog.Int("cross_scope_endpoint_count", timing.tally.crossScopeCount()),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
