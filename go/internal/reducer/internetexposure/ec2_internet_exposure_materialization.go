// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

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

// EC2InternetExposureMaterializationDomainDefinition returns the additive
// definition for EC2 internet-exposure node-property projection (issue #1301).
// It is additive (not part of DefaultDomainDefinitions) because the handler
// requires an explicitly wired EC2InternetExposureNodeWriter and FactLoader;
// registering it without them would silently drop every intent.
func EC2InternetExposureMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainEC2InternetExposureMaterialization,
		Summary: "derive ec2_instance_posture internet exposure and set EC2 CloudResource properties",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "ec2_internet_exposure_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

const ec2InternetExposureEvidenceSource = "reducer/ec2-internet-exposure"

// EC2InternetExposureNodeWriter persists and retracts reducer-owned EC2 internet
// exposure properties on existing EC2 CloudResource nodes. Implementations MUST
// match by uid and MUST NOT create CloudResource nodes.
type EC2InternetExposureNodeWriter interface {
	WriteEC2InternetExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractEC2InternetExposureNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// EC2InternetExposureMaterializationHandler reduces one ec2_instance_posture
// follow-up into conservative internet-exposure properties on existing EC2
// CloudResource nodes. It gates on EC2 canonical-node readiness, loads only EC2
// posture, AWS relationship, and security-group rule facts, and never treats
// missing ENI/SG/reachability evidence as a safe false value.
type EC2InternetExposureMaterializationHandler struct {
	FactLoader factload.FactLoader
	NodeWriter EC2InternetExposureNodeWriter
	// ReadinessLookup reports whether EC2 CloudResource nodes for this generation
	// are committed. A nil lookup keeps tests light; production wires Postgres.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether a scope has prior rows to retract.
	// Nil keeps retract behavior conservative.
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// PostureExposureProjector, when set, re-projects canonical graph exposure
	// into cloud_vulnerability_posture_current after the graph commit (#12549).
	PostureExposureProjector PostureExposureProjector
	Tracer                   trace.Tracer
	Instruments              *telemetry.Instruments
}

func ec2InternetExposureFactKinds() []string {
	return []string{
		cloud.EC2InstancePostureFactKind,
		cloud.AWSRelationshipFactKind,
		cloud.AWSSecurityGroupRuleFactKind,
	}
}

// Handle executes one EC2 internet-exposure materialization intent.
func (h EC2InternetExposureMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainEC2InternetExposureMaterialization {
		return reducercontract.Result{}, fmt.Errorf("ec2 internet exposure materialization handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("ec2 internet exposure materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("ec2 internet exposure materialization node writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerEC2InternetExposureMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	if !h.canonicalNodesReady(intent) {
		return reducercontract.Result{}, ec2InternetExposureNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := time.Now()
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, ec2InternetExposureFactKinds())
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for ec2 internet exposure materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	postureEnvelopes, relationshipEnvelopes, ruleEnvelopes := splitEC2InternetExposureEnvelopes(envelopes)
	extractStart := time.Now()
	rows, tally, quarantined, err := ExtractEC2InternetExposureRows(postureEnvelopes, relationshipEnvelopes, ruleEnvelopes)
	if err != nil {
		// A non-decode error (transient fact-load, unsupported major, or other
		// fatal condition factdecode.PartitionDecodeFailures did NOT quarantine)
		// fails the whole intent so the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_security_group_rule/aws_relationship/
	// ec2_instance_posture fact (a missing required identity field) is
	// quarantined as a visible input_invalid dead-letter — counter + structured
	// error log — while the batch's valid facts still project below.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainEC2InternetExposureMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if err := h.NodeWriter.RetractEC2InternetExposureNodes(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			ec2InternetExposureEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical ec2 internet exposure properties: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.NodeWriter.WriteEC2InternetExposureNodes(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			ec2InternetExposureEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical ec2 internet exposure properties: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}
	if len(rows) > 0 || !skipRetract {
		if err := projectPostureExposureForScope(ctx, h.PostureExposureProjector, "ec2_direct_exposure", intent.ScopeID); err != nil {
			return reducercontract.Result{}, err
		}
	}

	h.recordDecisionCounters(ctx, tally)
	logEC2InternetExposureMaterializationCompleted(ctx, ec2InternetExposureTiming{
		intent:            intent,
		postureCount:      len(postureEnvelopes),
		relationshipCount: len(relationshipEnvelopes),
		ruleCount:         len(ruleEnvelopes),
		rowCount:          len(rows),
		decisions:         tally.decisions,
		reasons:           tally.reasons,
		exposureTiers:     tally.exposureTiers,
		skippedByReason:   tally.skipped,
		skipRetract:       skipRetract,
		loadDuration:      loadDuration,
		extractDuration:   extractDuration,
		retractDuration:   retractDuration,
		writeDuration:     writeDuration,
		totalDuration:     time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainEC2InternetExposureMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d EC2 internet exposure row(s) from %d posture fact(s); %d posture fact(s) skipped; %d input_invalid fact(s) quarantined",
			len(rows),
			len(postureEnvelopes),
			tally.totalSkipped(),
			inputInvalidCount,
		),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h EC2InternetExposureMaterializationHandler) canonicalNodesReady(intent reducercontract.Intent) bool {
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

func (h EC2InternetExposureMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for ec2 internet exposure retract: %w", err)
	}
	return !hasPrior, nil
}

func (h EC2InternetExposureMaterializationHandler) recordDecisionCounters(ctx context.Context, tally ec2InternetExposureTally) {
	if h.Instruments == nil {
		return
	}
	if h.Instruments.EC2InternetExposureDecisions != nil {
		for key, count := range tally.decisionReasons {
			h.Instruments.EC2InternetExposureDecisions.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrOutcome(key.outcome),
				telemetry.AttrReason(key.reason),
			))
		}
	}
	if h.Instruments.EC2InternetExposureSkipped != nil {
		for reason, count := range tally.skipped {
			h.Instruments.EC2InternetExposureSkipped.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrSkipReason(reason),
			))
		}
	}
}

func splitEC2InternetExposureEnvelopes(envelopes []facts.Envelope) (postures, relationships, rules []facts.Envelope) {
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.EC2InstancePostureFactKind:
			postures = append(postures, env)
		case cloud.AWSRelationshipFactKind:
			relationships = append(relationships, env)
		case cloud.AWSSecurityGroupRuleFactKind:
			rules = append(rules, env)
		}
	}
	return postures, relationships, rules
}

type ec2InternetExposureNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e ec2InternetExposureNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical ec2 cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (ec2InternetExposureNodesNotReadyError) Retryable() bool { return true }

// EC2InternetExposureNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// EC2 internet-exposure edge intent ran before its upstream cloud-resource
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
const EC2InternetExposureNodesNotReadyFailureClass = readiness.EC2InternetExposureNodesNotReadyFailureClass

func (ec2InternetExposureNodesNotReadyError) FailureClass() string {
	return EC2InternetExposureNodesNotReadyFailureClass
}

type ec2InternetExposureTiming struct {
	intent            reducercontract.Intent
	postureCount      int
	relationshipCount int
	ruleCount         int
	rowCount          int
	decisions         map[string]int
	reasons           map[string]int
	exposureTiers     map[string]int
	skippedByReason   map[string]int
	skipRetract       bool
	loadDuration      time.Duration
	extractDuration   time.Duration
	retractDuration   time.Duration
	writeDuration     time.Duration
	totalDuration     time.Duration
}

func logEC2InternetExposureMaterializationCompleted(
	ctx context.Context,
	timing ec2InternetExposureTiming,
) {
	slog.InfoContext(
		ctx, "ec2 internet exposure materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("posture_fact_count", timing.postureCount),
		slog.Int("relationship_fact_count", timing.relationshipCount),
		slog.Int("security_group_rule_fact_count", timing.ruleCount),
		slog.Int("row_count", timing.rowCount),
		slog.String("decisions", payloadcore.FormatTally(timing.decisions)),
		slog.String("reasons", payloadcore.FormatTally(timing.reasons)),
		slog.String("exposure_tiers", payloadcore.FormatTally(timing.exposureTiers)),
		slog.String("skipped_by_reason", payloadcore.FormatTally(timing.skippedByReason)),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("derive_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
