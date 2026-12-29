// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// KubernetesCorrelationMaterializationDomainDefinition returns the additive
// definition for the live-workload RUNS_IMAGE edge projection. It is additive
// (not part of DefaultDomainDefinitions) because the handler requires an
// explicitly wired KubernetesCorrelationEdgeWriter and FactLoader; registering it
// without them would silently drop every intent. It mirrors
// awsRelationshipMaterializationDomainDefinition (#805 PR2) and
// obscoverage.MaterializationDomainDefinition (#391 PR3). See issue #388
// PR3 and #388.
func KubernetesCorrelationMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainKubernetesCorrelationMaterialization,
		Summary: "project exact live Kubernetes correlation decisions into canonical RUNS_IMAGE graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "kubernetes_correlation_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// kubernetesCorrelationEdgeEvidenceSource tags RUNS_IMAGE edges written by this
// reducer so the prior-generation retract path scopes its delete to reducer-owned
// live-workload image edges and never touches edges owned by other writers.
const kubernetesCorrelationEdgeEvidenceSource = "reducer/kubernetes-correlation"

// KubernetesCorrelationNodesNotReadyFailureClass identifies an in-handler
// readiness-gate miss: the RUNS_IMAGE edge intent ran before the #388 workload
// node slice published its canonical-nodes-committed phase. The durable claim gate
// normally holds the intent until the phase commits, so this class is the
// defense-in-depth path for a claim-gate / handler-derivation disagreement or a
// phase retracted between claim and handle. The reducer queue treats it as a
// non-counting retry class so a readiness miss never erodes the retry budget and
// dead-letters a still-pending edge intent the succeeded-only reopen path would not
// reopen (issue #4142 item 3), mirroring SecretsIAMEndpointNotReadyFailureClass.
const KubernetesCorrelationNodesNotReadyFailureClass = readiness.KubernetesCorrelationNodesNotReadyFailureClass

// KubernetesCorrelationEdgeWriter persists and retracts canonical RUNS_IMAGE
// edges between a live KubernetesWorkload node and the digest-addressed OCI source
// node it was observed running. Implementations MUST be idempotent by
// (workload uid, RUNS_IMAGE, source uid) so reducer retries and duplicate facts
// converge on one edge, and MUST NOT fabricate endpoint nodes: a row whose
// workload or source node is absent is a no-op.
type KubernetesCorrelationEdgeWriter interface {
	WriteKubernetesCorrelationEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractKubernetesCorrelationEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// KubernetesCorrelationMaterializationHandler reduces one live-workload
// correlation materialization follow-up into canonical RUNS_IMAGE edge writes. It
// gates on the GraphProjectionPhaseCanonicalNodesCommitted readiness phase that
// DomainKubernetesWorkloadMaterialization (#388 node slice) publishes on the
// KubernetesWorkload keyspace, so edges never resolve against a generation whose
// workload nodes have not committed. It then loads the cluster scope generation's
// kubernetes_live.* facts plus the cross-scope active deployment-source image
// facts, re-runs the same pure classifier the PR1 read model uses, extracts only
// the exact image decisions that resolved both a workload node uid and a
// digest-addressed OCI source node uid into a bounded batch (no per-edge graph
// round trip), and hands the batch to the edge writer. Provenance-only
// correlation (derived/ambiguous/unresolved/stale/rejected) and the structural
// owner_reference identity decision fabricate no edge; an exact image decision
// whose source digest resolves no canonical node is counted skipped, never
// dropped silently and never written as a dangling edge.
//
// See issue #388 PR3 and
// #388.
type KubernetesCorrelationMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter KubernetesCorrelationEdgeWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has been
	// published for the intent's scope generation. A nil lookup keeps the gate open
	// (test wiring); production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation. Nil
	// keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// ReopenEpochRecorder stores the OCI epoch a claimed run read once its
	// edges are durable, so deferred maintenance re-opens the item only when
	// OCI evidence moved (#12231). Nil records nothing; the next maintenance
	// pass then re-opens the item.
	ReopenEpochRecorder reducercontract.KubernetesCorrelationReopenEpochRecorder
	Tracer              trace.Tracer
	Instruments         *telemetry.Instruments
}

// Handle executes one live-workload correlation materialization intent.
func (h KubernetesCorrelationMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainKubernetesCorrelationMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"kubernetes correlation materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes correlation materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes correlation materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerKubernetesCorrelationMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	// Readiness gate: edges may only resolve against workload nodes the same
	// generation already committed. If the canonical-nodes phase is not yet
	// published, the intent re-enters the durable queue (retryable) rather than
	// writing edges against a node set that does not exist yet.
	if !h.workloadNodesReady(intent) {
		return reducercontract.Result{}, kubernetesCorrelationNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := time.Now()
	envelopes, sourceEpoch, err := h.loadEdgeFacts(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
	if err != nil {
		// A FATAL decode error (an unsupported schema major partitionDecodeFailures
		// did NOT quarantine) fails the whole intent so the durable queue triages
		// it. This return MUST precede the retract below: retracting on a fatal
		// error would delete the prior generation's valid edges and then write
		// nothing — silent edge loss on a transient/version-skew condition.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed kubernetes_live.* fact (a missing required
	// field) is quarantined as a visible input_invalid dead-letter — counter +
	// structured error log — while every valid decision still projects its edge
	// below, mirroring the node materialization path.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainKubernetesCorrelationMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	retract, err := reducercontract.DecideFirstGenerationRetract(ctx, h.PriorGenerationCheck, intent)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes correlation retract decision: %w", err)
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Bool(telemetry.LogKeySkipRetract, retract.Skip),
		attribute.String(telemetry.LogKeySkipRetractReason, retract.Reason),
	)
	var retractDuration time.Duration
	if !retract.Skip {
		retractStart := time.Now()
		if err := h.EdgeWriter.RetractKubernetesCorrelationEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			kubernetesCorrelationEdgeEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical kubernetes correlation edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteKubernetesCorrelationEdges(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			kubernetesCorrelationEdgeEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical kubernetes correlation edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	if err := h.recordReopenEpoch(ctx, intent, sourceEpoch); err != nil {
		return reducercontract.Result{}, err
	}

	h.recordEdgeCounter(ctx, rows)
	logKubernetesCorrelationMaterializationCompleted(ctx, kubernetesCorrelationMaterializationTiming{
		intent:          intent,
		factCount:       len(envelopes),
		edgeCount:       len(rows),
		skipped:         tally.totalSkipped(),
		retract:         retract,
		loadDuration:    loadDuration,
		extractDuration: extractDuration,
		retractDuration: retractDuration,
		writeDuration:   writeDuration,
		totalDuration:   time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainKubernetesCorrelationMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d RUNS_IMAGE edge(s) from %d fact(s); %d exact decision(s) had no resolvable source node; %d input_invalid fact(s) quarantined",
			len(rows),
			len(envelopes),
			tally.totalSkipped(),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// loadEdgeFacts loads the cluster scope generation's kubernetes_live.* facts and
// appends the cross-scope active deployment-source image facts, the exact same
// substrate the PR1 correlation read model classifies. Loading both is required
// because the edge extractor re-runs the classifier (which needs both sides) and
// builds the digest->uid source index from the OCI source facts.
func (h KubernetesCorrelationMaterializationHandler) loadEdgeFacts(
	ctx context.Context,
	intent reducercontract.Intent,
) ([]facts.Envelope, *reducercontract.KubernetesCorrelationReopenEpoch, error) {
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		kubernetesCorrelationFactKinds(),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("load facts for kubernetes correlation materialization: %w", err)
	}
	sourceFacts, epoch, err := h.loadActiveSourceFacts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("load active kubernetes correlation source facts: %w", err)
	}
	return append(envelopes, sourceFacts...), epoch, nil
}

// kubernetesCorrelationOCISourceFactLoader loads only the cross-scope active
// OCI tag, manifest, and index facts — the whole of the source substrate
// buildKubernetesCorrelationIndex and BuildSourceImageDigestJoinIndex read —
// plus the OCI epoch of that set, on one consistent snapshot and without the
// shared 7-arm identity epoch cache (#12231).
// postgres.FactStore.ListActiveKubernetesCorrelationOCISourceFacts implements
// it.
type kubernetesCorrelationOCISourceFactLoader interface {
	ListActiveKubernetesCorrelationOCISourceFacts(
		ctx context.Context,
	) ([]facts.Envelope, reducercontract.KubernetesCorrelationReopenEpoch, error)
}

// loadActiveSourceFacts loads the cross-scope active OCI source facts. A loader
// implementing kubernetesCorrelationOCISourceFactLoader (the production
// FactStore) serves them from an OCI-only snapshot read, so git and cloud
// image-reference churn, which this domain never consumes, cannot fail the
// intent with identity_epoch_unstable (#12231); it also returns the OCI epoch
// the read saw. Only a loader without that method (test doubles) reads the
// full identity set through ListActiveContainerImageIdentityFacts; the
// classifier ignores its non-OCI rows, and no epoch is returned. A loader
// implementing neither yields no source facts (and therefore no exact digest
// edges), never an error.
func (h KubernetesCorrelationMaterializationHandler) loadActiveSourceFacts(
	ctx context.Context,
) ([]facts.Envelope, *reducercontract.KubernetesCorrelationReopenEpoch, error) {
	if loader, ok := h.FactLoader.(kubernetesCorrelationOCISourceFactLoader); ok {
		envelopes, epoch, err := loader.ListActiveKubernetesCorrelationOCISourceFacts(ctx)
		if err != nil {
			return nil, nil, factload.ClassifyFactLoadError(err)
		}
		return envelopes, &epoch, nil
	}
	loader, ok := h.FactLoader.(kubernetesCorrelationSourceFactLoader)
	if !ok {
		return nil, nil, nil
	}
	envelopes, err := loader.ListActiveContainerImageIdentityFacts(ctx)
	if err != nil {
		return nil, nil, factload.ClassifyFactLoadError(err)
	}
	return envelopes, nil, nil
}

// recordReopenEpoch stores the OCI epoch a claimed run read, fenced on its
// exact claim, after every durable write (#12231). A crash before it leaves
// the previous row, which no longer matches, so the item re-opens. Without a
// recorder, a claim, or an epoch (a loader that cannot probe it) nothing is
// recorded and the next maintenance pass re-opens the item.
func (h KubernetesCorrelationMaterializationHandler) recordReopenEpoch(
	ctx context.Context,
	intent reducercontract.Intent,
	epoch *reducercontract.KubernetesCorrelationReopenEpoch,
) error {
	if h.ReopenEpochRecorder == nil || intent.ClaimedAt == nil || epoch == nil {
		return nil
	}
	if err := h.ReopenEpochRecorder.RecordKubernetesCorrelationReopenEpoch(
		ctx, intent.IntentID, intent.ClaimedAt.UTC(), *epoch,
	); err != nil {
		return fmt.Errorf("record kubernetes correlation reopen epoch: %w", err)
	}
	return nil
}

// workloadNodesReady reports whether the #388 node slice's
// canonical-nodes-committed phase is published for this intent's scope
// generation. The phase key is derived the same way
// DomainKubernetesWorkloadMaterialization publishes it on the
// GraphProjectionKeyspaceKubernetesWorkloadUID keyspace, so the lookup matches the
// published row. A nil lookup keeps the gate open for test wiring.
func (h KubernetesCorrelationMaterializationHandler) workloadNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	// This family only needs the readiness key, not to publish a state, so it
	// calls gpphase.KeyFromScope directly instead of importing the reducer root
	// (issue #6061); see gpphase.KeyFromScope's doc comment for the escape.
	key, ok := gpphase.KeyFromScope(
		intent.ScopeID,
		intent.GenerationID,
		intent.EntityKeys,
		gpphase.KeyspaceKubernetesWorkloadUID,
	)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

// recordEdgeCounter emits the RUNS_IMAGE edge-projection counter dimensioned by
// resolution_mode (digest or owned_pod_cri_digest — the closed exact join-mode
// set), the contract registered for eshu_dp_kubernetes_correlation_edges_total.
// The skipped tally (exact decisions with no resolvable source node) goes to
// the completion log, not a metric label, so cardinality stays bounded.
func (h KubernetesCorrelationMaterializationHandler) recordEdgeCounter(
	ctx context.Context,
	rows []map[string]any,
) {
	if h.Instruments == nil || h.Instruments.KubernetesCorrelationEdges == nil {
		return
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[payloadcore.AnyToString(row["resolution_mode"])]++
	}
	for mode, count := range counts {
		h.Instruments.KubernetesCorrelationEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrResolutionMode(mode),
		))
	}
}

// kubernetesCorrelationNodesNotReadyError marks the readiness-gate miss as
// retryable so the durable queue re-runs the intent once the #388 node slice's
// workload nodes commit, instead of failing terminally or writing edges against
// absent nodes.
type kubernetesCorrelationNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e kubernetesCorrelationNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical kubernetes workload nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (kubernetesCorrelationNodesNotReadyError) Retryable() bool { return true }

func (kubernetesCorrelationNodesNotReadyError) FailureClass() string {
	return KubernetesCorrelationNodesNotReadyFailureClass
}

// kubernetesCorrelationMaterializationTiming groups stage durations and the edge
// counts so the completion log identifies fact-load, classify+resolve, retract,
// and graph-write time, plus how many exact decisions could not anchor a source
// node.
type kubernetesCorrelationMaterializationTiming struct {
	intent          reducercontract.Intent
	factCount       int
	edgeCount       int
	skipped         int
	retract         reducercontract.RetractDecision
	loadDuration    time.Duration
	extractDuration time.Duration
	retractDuration time.Duration
	writeDuration   time.Duration
	totalDuration   time.Duration
}

func logKubernetesCorrelationMaterializationCompleted(
	ctx context.Context,
	timing kubernetesCorrelationMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "kubernetes correlation materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("fact_count", timing.factCount),
		slog.Int("edge_count", timing.edgeCount),
		slog.Int("skipped_unresolvable_source", timing.skipped),
		slog.Bool(telemetry.LogKeySkipRetract, timing.retract.Skip),
		slog.String(telemetry.LogKeySkipRetractReason, timing.retract.Reason),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("classify_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
