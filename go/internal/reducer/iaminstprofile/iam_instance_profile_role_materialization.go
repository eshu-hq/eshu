// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iaminstprofile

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
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// MaterializationDomainDefinition returns the additive definition for IAM
// instance-profile HAS_ROLE edge projection (#1299). It is additive (not part
// of DefaultDomainDefinitions) because the handler requires an explicitly
// wired IAMInstanceProfileRoleEdgeWriter and FactLoader; registering it
// without them would silently drop every intent. It mirrors
// ec2usesprofile.MaterializationDomainDefinition (#1146 PR-B).
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainIAMInstanceProfileRoleMaterialization,
		Summary: "project IAM instance-profile role_arns into canonical HAS_ROLE graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "iam_instance_profile_role_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

const iamInstanceProfileRoleEvidenceSource = "reducer/iam-instance-profile-role"

// IAMInstanceProfileRoleEvidenceSource is the exported view of the same value,
// for the Ifá materialized-edge offline guard (#6309). It is an alias of the
// unexported constant above rather than a second literal, so the two cannot
// drift. The offline guard stamps it onto its derived edges so the live
// `assert-edges` half and the offline half assert the same property set: a
// writer that stopped stamping evidence_source fails both, and the edge
// retraction (which matches on scope_id AND this source) keeps reaping what
// the gate asserts.
const IAMInstanceProfileRoleEvidenceSource = iamInstanceProfileRoleEvidenceSource

// IAMInstanceProfileRoleEdgeWriter persists and retracts canonical HAS_ROLE
// edges between IAM instance-profile CloudResource nodes and IAM role
// CloudResource nodes. Implementations MUST be idempotent by
// (profile uid, HAS_ROLE, role uid), and MUST NOT fabricate endpoint nodes.
type IAMInstanceProfileRoleEdgeWriter interface {
	WriteIAMInstanceProfileRoleEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIAMInstanceProfileRoleEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// IAMInstanceProfileRoleMaterializationHandler projects scanned IAM instance
// profiles into HAS_ROLE edges. It consumes only aws_resource facts: profile
// resources carry role_arns, and target roles are aws_iam_role resources in the
// same generation. The handler gates on the cloud_resource_uid canonical-nodes
// phase so edges never resolve against uncommitted CloudResource nodes.
type IAMInstanceProfileRoleMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter IAMInstanceProfileRoleEdgeWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has
	// been published for the intent's scope generation. A nil lookup keeps the
	// gate open for tests; production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative.
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
}

func iamInstanceProfileRoleFactKinds() []string {
	return []string{cloud.AWSResourceFactKind}
}

func (h IAMInstanceProfileRoleMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainIAMInstanceProfileRoleMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"iam instance-profile role materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("iam instance-profile role materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("iam instance-profile role materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerIAMInstanceProfileRoleMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	if !h.canonicalNodesReady(intent) {
		return reducercontract.Result{}, iamInstanceProfileRoleNodesNotReadyError{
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
		iamInstanceProfileRoleFactKinds(),
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for iam instance-profile role materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractIAMInstanceProfileRoleEdgeRows(envelopes)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// partitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_resource fact (a missing required
	// identity field) is quarantined as a visible input_invalid dead-letter —
	// counter + structured error log — while every valid instance-profile still
	// resolves its HAS_ROLE edge below.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainIAMInstanceProfileRoleMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if err := h.EdgeWriter.RetractIAMInstanceProfileRoleEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			iamInstanceProfileRoleEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical iam instance-profile HAS_ROLE edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteIAMInstanceProfileRoleEdges(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			iamInstanceProfileRoleEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical iam instance-profile HAS_ROLE edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	h.recordEdgeCounter(ctx, rows)
	h.recordSkipCounter(ctx, tally)
	logIAMInstanceProfileRoleMaterializationCompleted(ctx, iamInstanceProfileRoleMaterializationTiming{
		intent:          intent,
		resourceCount:   len(envelopes),
		edgeCount:       len(rows),
		resolvedByMode:  tally.resolved,
		skippedByReason: tally.skipped,
		skipRetract:     skipRetract,
		loadDuration:    loadDuration,
		extractDuration: extractDuration,
		retractDuration: retractDuration,
		writeDuration:   writeDuration,
		totalDuration:   time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainIAMInstanceProfileRoleMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d HAS_ROLE edge(s) from %d aws resource fact(s); %d profile role(s) skipped (missing profile identity or unscanned target role); %d input_invalid fact(s) quarantined",
			len(rows),
			len(envelopes),
			tally.totalSkipped(),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h IAMInstanceProfileRoleMaterializationHandler) canonicalNodesReady(intent reducercontract.Intent) bool {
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

func (h IAMInstanceProfileRoleMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for iam instance-profile role retract: %w", err)
	}
	return !hasPrior, nil
}

func (h IAMInstanceProfileRoleMaterializationHandler) recordEdgeCounter(
	ctx context.Context,
	rows []map[string]any,
) {
	if h.Instruments == nil || h.Instruments.IAMInstanceProfileRoleEdges == nil {
		return
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[payloadcore.AnyToString(row["resolution_mode"])]++
	}
	for mode, count := range counts {
		h.Instruments.IAMInstanceProfileRoleEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrResolutionMode(mode),
		))
	}
}

func (h IAMInstanceProfileRoleMaterializationHandler) recordSkipCounter(
	ctx context.Context,
	tally iamInstanceProfileRoleEdgeTally,
) {
	if h.Instruments == nil || h.Instruments.IAMInstanceProfileRoleSkipped == nil {
		return
	}
	for reason, count := range tally.skipped {
		if count == 0 {
			continue
		}
		h.Instruments.IAMInstanceProfileRoleSkipped.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSkipReason(reason),
		))
	}
}

type iamInstanceProfileRoleNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e iamInstanceProfileRoleNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (iamInstanceProfileRoleNodesNotReadyError) Retryable() bool { return true }

// IAMInstanceProfileRoleNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// IAM instance-profile-role edge intent ran before its upstream cloud-resource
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
const IAMInstanceProfileRoleNodesNotReadyFailureClass = readiness.IAMInstanceProfileRoleNodesNotReadyFailureClass

func (iamInstanceProfileRoleNodesNotReadyError) FailureClass() string {
	return IAMInstanceProfileRoleNodesNotReadyFailureClass
}

type iamInstanceProfileRoleMaterializationTiming struct {
	intent          reducercontract.Intent
	resourceCount   int
	edgeCount       int
	resolvedByMode  map[string]int
	skippedByReason map[string]int
	skipRetract     bool
	loadDuration    time.Duration
	extractDuration time.Duration
	retractDuration time.Duration
	writeDuration   time.Duration
	totalDuration   time.Duration
}

func logIAMInstanceProfileRoleMaterializationCompleted(
	ctx context.Context,
	timing iamInstanceProfileRoleMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "iam instance-profile role materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("resource_fact_count", timing.resourceCount),
		slog.Int("edge_count", timing.edgeCount),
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
