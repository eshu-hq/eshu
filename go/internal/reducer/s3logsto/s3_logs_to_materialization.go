// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3logsto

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
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// MaterializationDomainDefinition returns the additive definition for S3
// LOGS_TO server-access-log edge projection. It is additive (not part of
// DefaultDomainDefinitions) because the handler requires an explicitly wired
// S3LogsToEdgeWriter and FactLoader; registering it without them would silently
// drop every intent. It mirrors iamcan.AssumeMaterializationDomainDefinition
// (#1134 PR2). See issue #1144 PR2 and
// #1144.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainS3LogsToMaterialization,
		Summary: "project s3_bucket_posture logging_target_bucket into canonical LOGS_TO graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "s3_logs_to_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// s3LogsToEvidenceSource tags LOGS_TO edges written by this reducer so the
// prior-generation retract path scopes its delete to reducer-owned log-delivery
// edges and never touches edges owned by other writers.
const s3LogsToEvidenceSource = "reducer/s3-logs-to"

// S3LogsToEdgeWriter persists and retracts canonical LOGS_TO edges between a
// source S3 bucket CloudResource node and the target log-bucket CloudResource it
// delivers server-access logs to. Implementations MUST be idempotent by
// (source uid, LOGS_TO, target uid) so reducer retries and duplicate facts
// converge on one edge, and MUST NOT fabricate endpoint nodes: a row whose
// source or target node is absent is a no-op.
type S3LogsToEdgeWriter interface {
	WriteS3LogsToEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractS3LogsToEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// S3LogsToMaterializationHandler reduces one S3 LOGS_TO materialization follow-up
// into canonical log-delivery edge writes. It gates on the
// GraphProjectionPhaseCanonicalNodesCommitted readiness phase that
// DomainAWSResourceMaterialization (#805 PR1) publishes on the cloud_resource_uid
// keyspace, so LOGS_TO edges never resolve against a generation whose S3 bucket
// nodes have not committed. It then loads the scope generation's aws_resource and
// s3_bucket_posture facts, resolves the source bucket and each
// logging_target_bucket to CloudResource uids through a bounded in-memory
// bucket-name join index (no per-edge graph round trip), and hands the resolved
// batch to the edge writer. Cross-account, out-of-scope, and unscanned log
// targets are counted and logged, never written and never dropped silently.
//
// See issue #1144 PR2.
type S3LogsToMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter S3LogsToEdgeWriter
	// UnifiedWriter persists Phase 2 metadata-only LOGS_TO edges across
	// ELBv2, WAFv2, VPC Flow Logs, and CloudTrail (Cloudflare Logpush is
	// deferred to #12303). Nil preserves Phase 1-only behavior.
	UnifiedWriter UnifiedLogsToWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has
	// been published for the intent's scope generation. A nil lookup keeps the
	// gate open (test wiring); production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
}

// s3LogsToFactKinds is the bounded fact-kind allowlist the handler loads: the
// aws_resource S3 bucket node substrate for the join index and the
// s3_bucket_posture facts that drive the edges.
func s3LogsToFactKinds() []string {
	return []string{
		cloud.AWSResourceFactKind,
		cloud.S3BucketPostureFactKind,
		cloud.AWSRelationshipFactKind,
	}
}

// Handle executes one S3 LOGS_TO materialization intent.
func (h S3LogsToMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainS3LogsToMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"s3 logs-to materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("s3 logs-to materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("s3 logs-to materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerS3LogsToMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	// Readiness gate: LOGS_TO edges may only resolve against nodes the same
	// generation already committed. If the canonical-nodes phase is not yet
	// published, the intent re-enters the durable queue (retryable) rather than
	// writing edges against a node set that does not exist yet.
	if !h.canonicalNodesReady(intent) {
		return reducercontract.Result{}, s3LogsToNodesNotReadyError{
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
		s3LogsToFactKinds(),
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for s3 logs-to materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	resourceEnvelopes, postureEnvelopes := splitS3LogsToEnvelopes(envelopes)

	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractS3LogsToEdgeRows(resourceEnvelopes, postureEnvelopes)
	if err != nil {
		// A non-decode error (transient fact-load, unsupported major, or other
		// fatal condition partitionDecodeFailures did NOT quarantine) fails the
		// whole intent so the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_resource/s3_bucket_posture fact (a
	// missing required identity field) is quarantined as a visible
	// input_invalid dead-letter — counter + structured error log — while the
	// batch's valid facts still project below.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainS3LogsToMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if err := h.EdgeWriter.RetractS3LogsToEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			s3LogsToEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical s3 logs-to edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteS3LogsToEdges(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			s3LogsToEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical s3 logs-to edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	unifiedStats, err := h.handleUnifiedLogsTo(ctx, intent, envelopes, skipRetract)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount += unifiedStats.quarantined

	h.recordEdgeCounter(ctx, rows)
	h.recordSkipCounter(ctx, tally)
	logS3LogsToMaterializationCompleted(ctx, s3LogsToMaterializationTiming{
		intent:             intent,
		resourceCount:      len(resourceEnvelopes),
		postureCount:       len(postureEnvelopes),
		edgeCount:          len(rows),
		unifiedEdgeCount:   unifiedStats.edges,
		unifiedSkipped:     unifiedStats.skipped,
		unifiedQuarantined: unifiedStats.quarantined,
		resolvedByMode:     tally.resolved,
		skippedByReason:    tally.skipped,
		skipRetract:        skipRetract,
		loadDuration:       loadDuration,
		extractDuration:    extractDuration,
		retractDuration:    retractDuration,
		writeDuration:      writeDuration,
		totalDuration:      time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainS3LogsToMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d LOGS_TO edge(s) + %d unified edge(s) from %d posture fact(s); %d log target(s) skipped (%d unified); %d input_invalid fact(s) quarantined",
			len(rows),
			unifiedStats.edges,
			len(postureEnvelopes),
			tally.totalSkipped(),
			unifiedStats.skipped,
			inputInvalidCount,
		),
		CanonicalWrites: len(rows) + unifiedStats.edges,
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// canonicalNodesReady reports whether the #805 PR1 canonical-nodes-committed
// phase is published for this intent's scope generation. The phase key is
// derived the same way DomainAWSResourceMaterialization publishes it, so the
// lookup matches the published row. A nil lookup keeps the gate open for test
// wiring.
func (h S3LogsToMaterializationHandler) canonicalNodesReady(intent reducercontract.Intent) bool {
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
func (h S3LogsToMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for s3 logs-to retract: %w", err)
	}
	return !hasPrior, nil
}

// recordEdgeCounter emits the LOGS_TO edge-projection counter dimensioned by
// resolution_mode (name), the contract registered for
// eshu_dp_s3_logs_to_edges_total. Each materialized edge row carries its
// resolution mode; skipped log targets go to the skip counter and completion
// log, not this metric, so cardinality stays bounded.
func (h S3LogsToMaterializationHandler) recordEdgeCounter(
	ctx context.Context,
	rows []map[string]any,
) {
	if h.Instruments == nil || h.Instruments.S3LogsToEdges == nil {
		return
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[payloadcore.AnyToString(row["resolution_mode"])]++
	}
	for mode, count := range counts {
		h.Instruments.S3LogsToEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrResolutionMode(mode),
		))
	}
}

// recordSkipCounter emits the LOGS_TO skip counter dimensioned by the bounded
// skip_reason set (source_unresolved / target_unresolved), the contract
// registered for eshu_dp_s3_logs_to_skipped_total. It lets an operator see how
// many posture facts named a log target that produced no edge because an
// endpoint was not scanned, without a per-fact log line. Logging-disabled facts
// (blank target) are not counted here.
func (h S3LogsToMaterializationHandler) recordSkipCounter(
	ctx context.Context,
	tally s3LogsToEdgeTally,
) {
	if h.Instruments == nil || h.Instruments.S3LogsToSkipped == nil {
		return
	}
	for reason, count := range tally.skipped {
		if count == 0 {
			continue
		}
		h.Instruments.S3LogsToSkipped.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSkipReason(reason),
		))
	}
}

// splitS3LogsToEnvelopes partitions a mixed envelope slice into aws_resource and
// s3_bucket_posture facts in one pass so the join index and posture facts are
// built from a single bounded load.
func splitS3LogsToEnvelopes(envelopes []facts.Envelope) (resources, postures []facts.Envelope) {
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			resources = append(resources, env)
		case cloud.S3BucketPostureFactKind:
			postures = append(postures, env)
		}
	}
	return resources, postures
}

// s3LogsToNodesNotReadyError marks the readiness-gate miss as retryable so the
// durable queue re-runs the intent once #805 PR1 nodes commit, instead of
// failing terminally or writing edges against absent nodes.
type s3LogsToNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e s3LogsToNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (s3LogsToNodesNotReadyError) Retryable() bool { return true }

// S3LogsToNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// S3 logs-to edge intent ran before its upstream cloud-resource
// canonical-nodes-committed phase published for the same acceptance unit. The
// durable claim gate (reducerClaimReadinessRequirementsSQL) normally prevents
// that, so this fires only in the claim/handle race window where the handler's
// own ReadinessLookup disagrees with the claim-time gate.
//
// Enrolled in nonCountingReducerRetryFailureClasses (#5046) so the miss never
// erodes the retry budget and dead-letters a still-pending intent that the
// succeeded-only reopen path would never reopen. Declaring the constant is not
// what enrolls it -- see that list's doc comment, and the go/ast completeness
// test that now checks every readiness class is registered.
const S3LogsToNodesNotReadyFailureClass = readiness.S3LogsToNodesNotReadyFailureClass

func (s3LogsToNodesNotReadyError) FailureClass() string {
	return S3LogsToNodesNotReadyFailureClass
}

// s3LogsToMaterializationTiming groups stage durations and the edge tally so the
// completion log identifies fact-load, resolve, retract, and graph-write time,
// plus how many LOGS_TO edges materialized and which log targets were skipped.
type s3LogsToMaterializationTiming struct {
	intent             reducercontract.Intent
	resourceCount      int
	postureCount       int
	edgeCount          int
	unifiedEdgeCount   int
	unifiedSkipped     int
	unifiedQuarantined int
	resolvedByMode     map[string]int
	skippedByReason    map[string]int
	skipRetract        bool
	loadDuration       time.Duration
	extractDuration    time.Duration
	retractDuration    time.Duration
	writeDuration      time.Duration
	totalDuration      time.Duration
}

func logS3LogsToMaterializationCompleted(
	ctx context.Context,
	timing s3LogsToMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "s3 logs-to materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("resource_fact_count", timing.resourceCount),
		slog.Int("posture_fact_count", timing.postureCount),
		slog.Int("edge_count", timing.edgeCount),
		slog.Int("unified_edge_count", timing.unifiedEdgeCount),
		slog.Int("unified_skipped", timing.unifiedSkipped),
		slog.Int("unified_quarantined", timing.unifiedQuarantined),
		slog.String("resolved_by_mode", payloadcore.FormatTally(timing.resolvedByMode)),
		slog.String("skipped_by_reason", payloadcore.FormatTally(timing.skippedByReason)),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("resolve_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
