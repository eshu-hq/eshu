// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// IdentityMaterializationDomainDefinition returns the additive
// definition for EC2 instance identity node-property projection (#5448). It is
// additive because the handler requires an explicitly wired
// EC2InstanceIdentityNodeWriter and FactLoader; registering it without them
// would silently drop every intent.
func IdentityMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainEC2InstanceIdentityMaterialization,
		Summary: "project aws_ec2_instance aws_resource facts' ami_id onto canonical EC2 instance CloudResource node properties",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "ec2_instance_identity_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// ec2InstanceIdentityEvidenceSource tags CloudResource properties written by
// this reducer so retraction removes only reducer-owned EC2 identity fields —
// never the base identity/posture fields DomainEC2InstanceNodeMaterialization
// owns on the same node.
const ec2InstanceIdentityEvidenceSource = "reducer/ec2-instance-identity"

// EC2InstanceIdentityNodeWriter persists and retracts the #5448 ami_id
// property on existing EC2 instance CloudResource nodes. Implementations MUST
// be idempotent by CloudResource uid and MUST NOT fabricate nodes: a row whose
// uid is not already a materialized CloudResource node is a no-op (mirrors
// RDSPostureNodeWriter's never-create contract).
type EC2InstanceIdentityNodeWriter interface {
	WriteEC2InstanceIdentityNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractEC2InstanceIdentityNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// EC2InstanceIdentityMaterializationHandler reduces one EC2 instance identity
// materialization intent into CloudResource ami_id property updates. It gates
// on the cloud_resource_uid canonical-nodes phase DomainEC2InstanceNodeMaterialization
// publishes, loads the scope generation's aws_ec2_instance aws_resource facts,
// and writes only rows whose source instance was materialized as a
// CloudResource node in that generation (enforced by the writer's
// never-create contract, not by this handler).
type EC2InstanceIdentityMaterializationHandler struct {
	FactLoader load.FactLoader
	NodeWriter EC2InstanceIdentityNodeWriter
	// ReadinessLookup reports whether the EC2 instance node canonical-nodes
	// phase has committed. A nil lookup keeps the gate open for test wiring.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Tracer               trace.Tracer
	// Instruments records the eshu_dp_reducer_input_invalid_facts_total
	// counter when an aws_resource fact is quarantined as input_invalid.
	// Optional: a nil pointer skips the counter (the structured per-fact
	// error log still emits).
	Instruments *telemetry.Instruments
}

// Handle executes one EC2 instance identity materialization intent.
func (h EC2InstanceIdentityMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainEC2InstanceIdentityMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"ec2 instance identity materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("ec2 instance identity materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("ec2 instance identity materialization node writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerEC2InstanceIdentityMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	if !h.instanceNodesReady(intent) {
		return reducercontract.Result{}, ec2InstanceIdentityNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := time.Now()
	envelopes, err := load.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.AWSResourceFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for ec2 instance identity materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	rows, quarantined, err := ExtractEC2InstanceIdentityNodeRows(envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount := decode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainEC2InstanceIdentityMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if err := h.NodeWriter.RetractEC2InstanceIdentityNodes(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			ec2InstanceIdentityEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical ec2 instance identity properties: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.NodeWriter.WriteEC2InstanceIdentityNodes(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			ec2InstanceIdentityEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical ec2 instance identity properties: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	logEC2InstanceIdentityMaterializationCompleted(ctx, ec2InstanceIdentityMaterializationTiming{
		intent:          intent,
		factCount:       len(envelopes),
		rowCount:        len(rows),
		skipRetract:     skipRetract,
		loadDuration:    loadDuration,
		extractDuration: extractDuration,
		retractDuration: retractDuration,
		writeDuration:   writeDuration,
		totalDuration:   time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainEC2InstanceIdentityMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d ec2 instance identity node update(s) from %d aws resource fact(s); %d input_invalid fact(s) quarantined",
			len(rows),
			len(envelopes),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      decode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// instanceNodesReady reports whether the EC2 instance node canonical-nodes
// phase has committed for this intent's scope generation. A nil ReadinessLookup
// keeps the gate open for test wiring; the durable Postgres claim gate is the
// load-bearing fence in production.
func (h EC2InstanceIdentityMaterializationHandler) instanceNodesReady(intent reducercontract.Intent) bool {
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

// shouldSkipRetract mirrors the RDS posture handler: skip the
// prior-property retract on the very first generation for a scope (no prior
// properties to remove) and only on the first attempt, so a retried attempt
// still cleans up a partial prior write.
func (h EC2InstanceIdentityMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for ec2 instance identity retract: %w", err)
	}
	return !hasPrior, nil
}

// EC2InstanceIdentityNodesNotReadyFailureClass classifies a claim of this
// domain's intent before the EC2 instance node phase has committed.
//
// The durable claim gate (reducerClaimReadinessRequirementsSQL in
// go/internal/storage/postgres/queue/reducer/readiness_sql.go) enrolls this
// domain against the SAME cloud_resource_uid/canonical_nodes_committed phase
// this handler checks in Go, so the SQL claim gate normally withholds the
// intent until the EC2 instance node phase commits — this Go-level class is
// the defense-in-depth path for a claim-gate/handler-derivation disagreement
// or a phase retracted between claim and handle, not the common case. The
// reducer queue treats it as a non-counting retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/queue/reducer/readiness_sql.go) so a readiness
// miss never erodes the retry budget and dead-letters a still-pending ami_id
// intent the succeeded-only reopen path would not reopen, mirroring
// GCPRelationshipNodesNotReadyFailureClass and
// KubernetesCorrelationNodesNotReadyFailureClass.
const EC2InstanceIdentityNodesNotReadyFailureClass = readiness.EC2InstanceIdentityNodesNotReadyFailureClass

// ec2InstanceIdentityNodesNotReadyError marks the readiness-gate miss as
// retryable so the durable queue re-runs the intent once the EC2 instance node
// phase commits, instead of writing a property onto a node set that may not
// exist yet.
type ec2InstanceIdentityNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e ec2InstanceIdentityNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical ec2 instance nodes not committed for identity scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (ec2InstanceIdentityNodesNotReadyError) Retryable() bool { return true }

func (ec2InstanceIdentityNodesNotReadyError) FailureClass() string {
	return EC2InstanceIdentityNodesNotReadyFailureClass
}

type ec2InstanceIdentityMaterializationTiming struct {
	intent          reducercontract.Intent
	factCount       int
	rowCount        int
	skipRetract     bool
	loadDuration    time.Duration
	extractDuration time.Duration
	retractDuration time.Duration
	writeDuration   time.Duration
	totalDuration   time.Duration
}

func logEC2InstanceIdentityMaterializationCompleted(
	ctx context.Context,
	timing ec2InstanceIdentityMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "ec2 instance identity materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("resource_fact_count", timing.factCount),
		slog.Int("node_update_count", timing.rowCount),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
