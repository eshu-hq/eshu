// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// MaterializationDomainDefinition returns the additive definition for
// observability COVERS edge projection. It is additive (not part of
// DefaultDomainDefinitions) because the handler requires an explicitly wired
// ObservabilityCoverageEdgeWriter and FactLoader; registering it without them
// would silently drop every intent. It mirrors
// awsRelationshipMaterializationDomainDefinition (#805 PR2). See issue #391 PR3
// and #391 §6.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainObservabilityCoverageMaterialization,
		Summary: "project exact observability coverage decisions into canonical COVERS graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "observability_coverage_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// observabilityCoverageEvidenceSource tags COVERS edges written by this reducer
// so the prior-generation retract path scopes its delete to reducer-owned
// coverage edges and never touches edges owned by other writers.
const observabilityCoverageEvidenceSource = "reducer/observability-coverage"

// ObservabilityCoverageEvidenceSource returns the evidence-source string for
// reducer-owned observability COVERS edges, exported so cmd/reducer can wire
// the ProjectedSourceEdgeBackfiller against the same value this handler uses.
func ObservabilityCoverageEvidenceSource() string { return observabilityCoverageEvidenceSource }

// ObservabilityCoverageEdgeWriter persists and retracts canonical COVERS edges
// between an observability CloudResource node and the monitored CloudResource it
// covers. Implementations MUST be idempotent by (observability uid,
// coverage_signal, target uid) so reducer retries and duplicate facts converge
// on one edge, and MUST NOT fabricate endpoint nodes: a row whose observability
// or target node is absent is a no-op.
type ObservabilityCoverageEdgeWriter interface {
	WriteObservabilityCoverageEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractObservabilityCoverageEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
	// RetractObservabilityCoverageEdgesByUIDs removes reducer-owned COVERS edges
	// for the given scopes, enumerating source (observability) CloudResource
	// uids from the projected-source ledger instead of scanning the whole
	// :CloudResource label. Implementations MUST treat an empty sourceUIDs as a
	// no-op.
	RetractObservabilityCoverageEdgesByUIDs(ctx context.Context, sourceUIDs []string, scopeIDs []string, evidenceSource string) error
}

// ObservabilityCoverageMaterializationHandler reduces one observability coverage
// materialization follow-up into canonical COVERS edge writes. It gates on the
// GraphProjectionPhaseCanonicalNodesCommitted readiness phase that
// DomainAWSResourceMaterialization (#805 PR1) publishes on the CloudResource
// keyspace, so coverage edges never resolve against a generation whose nodes
// have not committed. It then loads the scope generation's aws_resource and
// aws_relationship facts, re-runs the same pure classifier the PR1 read model
// uses, extracts only the exact-coverage decisions that resolved a target
// CloudResource uid into a bounded batch (no per-edge graph round trip), and
// hands the batch to the edge writer. Provenance-only coverage (derived /
// ambiguous / unresolved / stale / rejected) fabricates no edge; X-Ray derived
// coverage that resolves no target uid is counted skipped, never dropped
// silently.
//
// See issue #391 PR3 and
// #391 §6.
type ObservabilityCoverageMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter ObservabilityCoverageEdgeWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has
	// been published for the intent's scope generation. A nil lookup keeps the
	// gate open (test wiring); production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// Ledger records and enumerates source (observability) CloudResource uids
	// of projected COVERS edges so retraction can enumerate uids from the
	// ledger and use anchored-delete instead of scanning the whole
	// :CloudResource label. Nil preserves the pre-ledger whole-scope retract
	// (RetractObservabilityCoverageEdges).
	Ledger reducercontract.ProjectedSourceLedger
	// CrossScopeTargets loads matching target aws_resource facts from active
	// sibling AWS scopes sharing the same (account_id, region) so alarm
	// dimension keys resolve across service slices (#12977). Nil keeps
	// resolution within intent.ScopeID.
	CrossScopeTargets cloudjoin.SiblingTargetLoader
	Tracer            trace.Tracer
	Instruments       *telemetry.Instruments
}

// Handle executes one observability coverage materialization intent.
func (h ObservabilityCoverageMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainObservabilityCoverageMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"observability coverage materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("observability coverage materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("observability coverage materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerObservabilityCoverageMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	// Readiness gate: coverage edges may only resolve against nodes the same
	// generation already committed. If the canonical-nodes phase is not yet
	// published, the intent re-enters the durable queue (retryable) rather than
	// writing edges against a node set that does not exist yet.
	nodesReady, ec2NodeHold, err := h.canonicalNodesReady(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if !nodesReady {
		return reducercontract.Result{}, observabilityCoverageNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := time.Now()
	// The repository kind rides along only so the #12236 topology path can
	// detect a git delta generation before deciding whether stale
	// retraction is safe; the COVERS classifier ignores it.
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		append(observabilityCoverageCorrelationFactKinds(), factload.FactKindRepository),
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for observability coverage materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	// Sibling-service targets join the classifier as target-only candidates via
	// the separate siblings argument; the topology projection below keeps
	// reading the scope-local envelopes.
	siblings, err := loadCrossScopeTargetResources(ctx, h.CrossScopeTargets, intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}

	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractObservabilityCoverageEdgeRowsWithSiblings(envelopes, siblings)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// partitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_resource/aws_relationship fact (a
	// missing required identity field) is quarantined as a visible input_invalid
	// dead-letter — counter + structured error log — while coverage still
	// classifies from every valid fact.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainObservabilityCoverageMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if h.Ledger != nil {
			uids, err := h.Ledger.ListSourceUIDsForScopes(ctx, observabilityCoverageEvidenceSource, []string{intent.ScopeID})
			if err != nil {
				return reducercontract.Result{}, fmt.Errorf("list source uids for observability coverage retract: %w", err)
			}
			if err := h.EdgeWriter.RetractObservabilityCoverageEdgesByUIDs(
				ctx, uids, []string{intent.ScopeID}, observabilityCoverageEvidenceSource,
			); err != nil {
				return reducercontract.Result{}, fmt.Errorf("retract canonical observability coverage edges by uids: %w", err)
			}
			if err := h.Ledger.PruneForScopes(ctx, observabilityCoverageEvidenceSource, []string{intent.ScopeID}); err != nil {
				return reducercontract.Result{}, fmt.Errorf("prune observability coverage projected sources: %w", err)
			}
		} else if err := h.EdgeWriter.RetractObservabilityCoverageEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			observabilityCoverageEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical observability coverage edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		if h.Ledger != nil {
			uids := payloadcore.SourceUIDsFromRowsByKey(rows, "observability_uid")
			if len(uids) > 0 {
				if err := h.Ledger.RecordProjectedSources(
					ctx, observabilityCoverageEvidenceSource, intent.ScopeID, intent.GenerationID, uids, time.Now(),
				); err != nil {
					return reducercontract.Result{}, fmt.Errorf("record observability coverage projected sources: %w", err)
				}
			}
		}
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteObservabilityCoverageEdges(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			observabilityCoverageEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical observability coverage edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	freshInvalid, err := h.projectTopology(ctx, intent, envelopes, quarantined)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount += freshInvalid

	return h.completeMaterialization(ctx, intent, rows, len(envelopes), tally, inputInvalidCount, observabilityCoverageMaterializationTiming{
		intent:          intent,
		factCount:       len(envelopes),
		edgeCount:       len(rows),
		materialized:    tally.materialized,
		skipped:         tally.skipped,
		skipRetract:     skipRetract,
		ec2NodeHold:     ec2NodeHold,
		loadDuration:    loadDuration,
		extractDuration: extractDuration,
		retractDuration: retractDuration,
		writeDuration:   writeDuration,
		totalDuration:   time.Since(totalStart),
	}), nil
}

// completeMaterialization records the edge counter, logs completion, and
// builds the succeeded result for one materialization intent.
func (h ObservabilityCoverageMaterializationHandler) completeMaterialization(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []map[string]any,
	factCount int,
	tally observabilityCoverageEdgeTally,
	inputInvalidCount int,
	timing observabilityCoverageMaterializationTiming,
) reducercontract.Result {
	h.recordEdgeCounter(ctx, rows)
	logObservabilityCoverageMaterializationCompleted(ctx, timing)
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainObservabilityCoverageMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d observability COVERS edge(s) from %d fact(s); %d derived coverage(s) had no target node; %d input_invalid fact(s) quarantined",
			len(rows),
			factCount,
			tally.totalSkipped(),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}
}

// shouldSkipRetract mirrors the AWS relationship domain: skip the prior-edge
// retract on the very first generation for a scope (no prior edges to remove)
// and only on the first attempt, so a retried attempt still cleans up a partial
// prior write.
func (h ObservabilityCoverageMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for observability coverage retract: %w", err)
	}
	return !hasPrior, nil
}

// recordEdgeCounter emits the COVERS edge-projection counter dimensioned by
// (coverage_signal, resolution_mode), the contract registered for
// eshu_dp_observability_coverage_edges_total. Each materialized edge row carries
// its coverage signal and the resolution mode that proved it; the skipped tally
// (derived coverage with no target node) goes to the completion log, not a
// metric label, so cardinality stays bounded.
func (h ObservabilityCoverageMaterializationHandler) recordEdgeCounter(
	ctx context.Context,
	rows []map[string]any,
) {
	if h.Instruments == nil || h.Instruments.ObservabilityCoverageEdges == nil {
		return
	}
	type signalMode struct {
		signal string
		mode   string
	}
	counts := make(map[signalMode]int, len(rows))
	for _, row := range rows {
		counts[signalMode{payloadcore.AnyToString(row["coverage_signal"]), payloadcore.AnyToString(row["resolution_mode"])}]++
	}
	for key, count := range counts {
		h.Instruments.ObservabilityCoverageEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrCoverageSignal(key.signal),
			telemetry.AttrResolutionMode(key.mode),
		))
	}
}

// totalSkipped returns the count of derived coverage decisions that resolved no
// target CloudResource and therefore produced no edge.
func (t observabilityCoverageEdgeTally) totalSkipped() int {
	total := 0
	for _, count := range t.skipped {
		total += count
	}
	return total
}

// observabilityCoverageNodesNotReadyError marks the readiness-gate miss as
// retryable so the durable queue re-runs the intent once #805 PR1 nodes commit,
// instead of failing terminally or writing edges against absent nodes.
type observabilityCoverageNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e observabilityCoverageNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (observabilityCoverageNodesNotReadyError) Retryable() bool { return true }

// ObservabilityCoverageNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// observability-coverage edge intent ran before its upstream cloud-resource
// canonical-nodes-committed phase published for the same acceptance unit. The
// durable claim gate (reducerClaimReadinessRequirementsSQL) normally prevents
// that for the AWS CloudResource phase, so this fires in the claim/handle race
// window where the handler's own ReadinessLookup disagrees with the claim-time
// gate -- and, by design, whenever the EC2 instance-node phase the alarm edge
// needs is still pending, which no claim-time row gates (the summary query is
// frozen post-#7881, so the second phase lives in canonicalNodesReady, not in
// the shared gate table).
//
// Enrolled in nonCountingReducerRetryFailureClasses (#5046) so the miss never
// erodes the retry budget and dead-letters a still-pending intent that the
// succeeded-only reopen path would never reopen. Declaring the constant is not
// what enrolls it -- see that list's doc comment, and the go/ast completeness
// test that now checks every readiness class is registered.
const ObservabilityCoverageNodesNotReadyFailureClass = readiness.ObservabilityCoverageNodesNotReadyFailureClass

func (observabilityCoverageNodesNotReadyError) FailureClass() string {
	return ObservabilityCoverageNodesNotReadyFailureClass
}

// observabilityCoverageMaterializationTiming groups stage durations and the
// edge tally so the completion log identifies fact-load, classify, retract, and
// graph-write time, plus which coverage signals materialized or were skipped.
type observabilityCoverageMaterializationTiming struct {
	intent          reducercontract.Intent
	factCount       int
	edgeCount       int
	materialized    map[string]int
	skipped         map[string]int
	skipRetract     bool
	ec2NodeHold     string
	loadDuration    time.Duration
	extractDuration time.Duration
	retractDuration time.Duration
	writeDuration   time.Duration
	totalDuration   time.Duration
}

func logObservabilityCoverageMaterializationCompleted(
	ctx context.Context,
	timing observabilityCoverageMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "observability coverage materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("fact_count", timing.factCount),
		slog.Int("edge_count", timing.edgeCount),
		slog.String("materialized_by_signal", formatCoverageTally(timing.materialized)),
		slog.String("skipped_derived_by_signal", formatCoverageTally(timing.skipped)),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.String("ec2_node_hold", timing.ec2NodeHold),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("classify_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}

// formatCoverageTally renders a bounded count map as a deterministic key=value
// string for the structured completion log. Cardinality is bounded by the closed
// set of coverage signals.
func formatCoverageTally(counts map[string]int) string {
	if len(counts) == 0 {
		return ""
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	return strings.Join(parts, ",")
}
