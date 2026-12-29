// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	"go.opentelemetry.io/otel/trace"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/affected"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// AWSResourceMaterializationDomainDefinition returns the additive definition
// for AWS resource node materialization. It is additive (not part of
// DefaultDomainDefinitions) because the handler requires an explicitly wired
// CloudResourceNodeWriter and factload.FactLoader — registering it without them would
// silently drop every intent (issue #805).
func AWSResourceMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainAWSResourceMaterialization,
		Summary: "materialize aws_resource facts into canonical CloudResource graph nodes",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "aws_resource_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// awsResourceEvidenceSource tags CloudResource nodes written by this reducer so
// the prior-generation retract path (and future edge projection) can scope its
// writes to reducer-owned AWS resource materialization.
const awsResourceEvidenceSource = "reducer/aws-resources"

// AWSResourceRetractedNodesSignal is the Result.SubSignals key carrying the
// count of predecessor-only CloudResource nodes retracted during an
// aws_resource_materialization run. Recording a positive count lets the
// completion ACK emit for destructive zero-write generations
// (CanonicalWrites == 0, retracted > 0) so downstream consumers such as
// DomainDNSRecordMaterialization refresh and retract stale edges without
// waking DomainCodeValueFlowRefresh.
const AWSResourceRetractedNodesSignal = "retracted_nodes"

// CloudResourceNodeWriter persists canonical CloudResource graph nodes from
// extracted node rows. Implementations MUST be idempotent by node uid so
// reducer retries and duplicate facts converge on one node rather than
// duplicating or fabricating graph state.
type CloudResourceNodeWriter interface {
	WriteCloudResourceNodes(ctx context.Context, rows []map[string]any, evidenceSource string) error
}

// AWSResourceMaterializationHandler reduces one AWS resource materialization
// follow-up into canonical CloudResource node writes. It loads the scope
// generation's aws_resource facts, projects them into deterministic node rows,
// and hands the bounded batch to the node writer.
//
// This handler is the node substrate that the AWS relationship edge projection
// (issue #805) joins against. It intentionally does not write edges: edges are
// resolved against these nodes in a separate, gated stage.
//
// After the canonical node write succeeds, the handler publishes the
// GraphProjectionKeyspaceCloudResourceUID / GraphProjectionPhaseCanonicalNodesCommitted
// readiness phase. Stage B (PR #2) gates its edge projection on this phase, so
// edges never resolve against a generation whose nodes have not yet committed.
type AWSResourceMaterializationHandler struct {
	FactLoader factload.FactLoader
	NodeWriter CloudResourceNodeWriter
	// PhasePublisher records the canonical-nodes-committed readiness phase that
	// gates the AWS relationship edge projection. A nil publisher is a no-op so
	// the additive domain stays safe to register before Stage B is wired.
	PhasePublisher gpphase.PhasePublisher
	// PresenceWriter records uid-exact endpoint presence for committed
	// CloudResource nodes so the cross-scope secrets/IAM projection gate can prove
	// a specific node committed (issue #1380). It is nil unless the secrets/IAM
	// graph projection feature is enabled, so the default hot path carries no
	// extra write.
	PresenceWriter gpphase.EndpointPresenceWriter
	// Instruments records the eshu_dp_reducer_input_invalid_facts_total counter
	// when an aws_resource fact is quarantined as input_invalid during node
	// extraction. Optional: a nil pointer skips the counter (the structured
	// per-fact error log still emits).
	Instruments *telemetry.Instruments
	// AffectedGraph runs the value-flow refresh emit gate over the committed
	// resource uids. Nil skips the gate and reports affected (fail open);
	// production wires the graph query runner.
	AffectedGraph affected.Runner
	// Tracer bounds the refresh emit-gate read in a span. Nil skips the span
	// (test wiring); production wires the reducer tracer.
	Tracer trace.Tracer
	// NodeRetracter deletes predecessor-only uids under the globally-gated
	// #6887 retract. Nil skips the retract so the domain stays safe to
	// register before the retract slice is wired.
	NodeRetracter CloudResourceNodeRetracter
	// PriorGeneration resolves the predecessor generation for the
	// generation-diff retract. Nil skips the retract.
	PriorGeneration reducercontract.PriorGenerationID
}

// Handle executes one AWS resource materialization intent.
func (h AWSResourceMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainAWSResourceMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"aws resource materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("aws resource materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("aws resource materialization node writer is required")
	}

	loadStart := time.Now()
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.AWSResourceFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for aws resource materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	rows, quarantined, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_resource fact (a missing required
	// identity field) is quarantined as a visible input_invalid dead-letter —
	// counter + structured error log — while every valid fact still materializes
	// its node below and the canonical-nodes-committed phase still publishes, so
	// one bad fact never stalls the scope generation's node substrate.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainAWSResourceMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.NodeWriter.WriteCloudResourceNodes(ctx, rows, awsResourceEvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical cloud resource nodes: %w", err)
		}
		writeDuration = time.Since(writeStart)

		// Record uid-exact presence for the committed CloudResource nodes so the
		// cross-scope secrets/IAM projection gate can prove these endpoints exist.
		// Flag-gated: a nil PresenceWriter (the default) makes this a no-op.
		if err := gpphase.PublishEndpointPresence(
			ctx, h.PresenceWriter,
			gpphase.KeyspaceCloudResourceUID, intent.ScopeID, rows, time.Now().UTC(),
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("record cloud resource endpoint presence: %w", err)
		}
	}

	// Retract predecessor-only nodes after the write succeeds and before the
	// phase publishes, so Stage B never resolves edges against nodes the
	// retract is about to delete. A retract failure fails the intent so the
	// durable queue retries it; the write and retract it re-runs are both
	// idempotent.
	retractStart := time.Now()
	retractedNodes, err := retractDeadCloudResourceNodes(
		ctx,
		h.FactLoader,
		h.PriorGeneration,
		h.NodeRetracter,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.AWSResourceFactKind},
		func(prior []facts.Envelope) (map[string]struct{}, error) {
			priorRows, _, err := ExtractCloudResourceNodeRows(prior)
			if err != nil {
				return nil, err
			}
			return cloudRowUIDSet(priorRows), nil
		},
		cloudRowUIDSet(rows),
		awsResourceEvidenceSource,
	)
	if err != nil {
		return reducercontract.Result{}, err
	}
	retractDuration := time.Since(retractStart)

	// Publish the canonical-nodes-committed readiness phase only after the node
	// write succeeds (or is a legitimate no-op for an empty generation). Stage B
	// gates its edge projection on this phase: publishing before a successful
	// write would let edges resolve against nodes that never committed, and not
	// publishing on an empty generation would block Stage B forever.
	phasePublishStart := time.Now()
	if err := gpphase.PublishIntentGraphPhase(
		ctx,
		h.PhasePublisher,
		intent,
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		time.Now().UTC(),
	); err != nil {
		return reducercontract.Result{}, fmt.Errorf("publish canonical cloud resource nodes phase: %w", err)
	}
	phasePublishDuration := time.Since(phasePublishStart)

	logAWSResourceMaterializationCompleted(ctx, awsResourceMaterializationTiming{
		intent:               intent,
		factCount:            len(envelopes),
		nodeCount:            len(rows),
		loadDuration:         loadDuration,
		extractDuration:      extractDuration,
		writeDuration:        writeDuration,
		retractedNodes:       retractedNodes,
		retractDuration:      retractDuration,
		phasePublishDuration: phasePublishDuration,
		totalDuration:        time.Since(totalStart),
	})

	subSignals := h.refreshResultSignals(ctx, intent, factdecode.InputInvalidSubSignals(inputInvalidCount), len(rows), rows)
	if retractedNodes > 0 {
		subSignals[AWSResourceRetractedNodesSignal] = float64(retractedNodes)
	}

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainAWSResourceMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d canonical cloud resource node(s) from %d aws resource fact(s); %d input_invalid fact(s) quarantined; %d dead node(s) retracted",
			len(rows),
			len(envelopes),
			inputInvalidCount,
			retractedNodes,
		),
		CanonicalWrites: len(rows),
		SubSignals:      subSignals,
	}, nil
}

// ExtractCloudResourceNodeRows projects aws_resource fact envelopes into
// deterministic CloudResource node rows keyed by a stable uid. Each fact is
// decoded through the factschema seam, so a payload missing a required identity
// field is quarantined as a per-fact input_invalid dead-letter (returned in the
// []factdecode.QuarantinedFact slice) rather than fabricating a node with an empty-string
// uid OR aborting the whole batch: every valid fact still projects. Rows are
// deduplicated by uid so duplicate facts (retries, overlapping scans) converge
// on a single node, and incomplete-but-valid identities (present-but-empty
// resource_type, or both resource_id and arn empty) are dropped rather than
// fabricating a node. The returned rows are sorted by uid for deterministic
// batch output.
func ExtractCloudResourceNodeRows(envelopes []facts.Envelope) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	if len(envelopes) == 0 {
		return nil, nil, nil
	}

	var quarantined []factdecode.QuarantinedFact
	byUID := make(map[string]map[string]any, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind {
			continue
		}
		row, uid, ok, err := cloudResourceNodeRow(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !ok {
			continue
		}
		// #5007 Stage 1: the max-source_order_key contributor wins (latest
		// observation, source_fact_id tie-break), not the last fact by slice
		// order, so within-scope duplicate-uid resolution uses the identical
		// rule the owner ledger applies across scopes.
		if payloadcore.PreferMaxSourceOrderKey(byUID[uid], row) {
			byUID[uid] = row
		}
	}

	if len(byUID) == 0 {
		return nil, quarantined, nil
	}

	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)

	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, byUID[uid])
	}
	return rows, quarantined, nil
}

// cloudResourceNodeRow builds one CloudResource node row from an aws_resource
// fact envelope, returning ok=false when the resource lacks the identity needed
// to form a stable node uid, or a classified decode error when a required
// identity field is absent from the payload. Identity and common fields are read
// from the decoded factschema struct; service-specific fields (the service-anchor
// workload_id/service_name and any nested attributes) are read from the struct's
// untyped Attributes pass-through, never from the raw envelope payload.
//
// #5448: an aws_ec2_instance resource is intentionally excluded here (ok=false,
// same conservative "not a materializable node" return path as an incomplete
// identity). DomainEC2InstanceNodeMaterialization already owns creation of the
// EC2 instance CloudResource node's shared base properties from the
// ec2_instance_posture fact (go/internal/reducer/ec2instance/ec2_instance_node_materialization.go)
// — including "name" and "state" values this generic path would compute
// differently (the posture path deliberately never reads a Name tag). Letting
// this generic path ALSO write the same uid's base properties would race two
// reducer domains over the identical property set with different values. The
// #5448 identity aws_resource fact's ami_id is instead projected by the
// dedicated, disjoint-property EC2InstanceIdentityMaterialization domain (see
// ec2_instance_identity_rows.go), which only ever augments an
// already-materialized node and never creates or overwrites a base field.
func cloudResourceNodeRow(env facts.Envelope) (map[string]any, string, bool, error) {
	resource, err := schemadecode.DecodeAWSResource(env)
	if err != nil {
		return nil, "", false, err
	}
	if resource.ResourceType == awsv1.ResourceTypeEC2Instance {
		return nil, "", false, nil
	}

	arn := payloadcore.DerefString(resource.ARN)
	uid, ok := CloudResourceUIDForResource(resource)
	if !ok {
		return nil, "", false, nil
	}
	resourceID := resource.ResourceID
	if resourceID == "" {
		resourceID = arn
	}
	row := map[string]any{
		"uid":           uid,
		"arn":           arn,
		"resource_id":   resourceID,
		"resource_type": resource.ResourceType,
		"name":          payloadcore.DerefString(resource.Name),
		"state":         payloadcore.DerefString(resource.State),
		"account_id":    resource.AccountID,
		"region":        normalizeToken(resource.Region),
		"service_kind":  payloadcore.DerefString(resource.ServiceKind),
		// payloadcore.UniqueSortedStrings preserves the pre-typing byte-identical output: the
		// old payloadStrings(env.Payload, "", "correlation_anchors") trimmed,
		// deduplicated, and sorted the anchors. The typed decode returns the raw
		// []string as emitted, so the reducer must re-apply that normalization
		// here (and at every other CorrelationAnchors projection site).
		"correlation_anchors":           payloadcore.UniqueSortedStrings(resource.CorrelationAnchors),
		"source_fact_id":                env.FactID,
		"stable_fact_key":               env.StableFactKey,
		"source_system":                 env.SourceRef.SourceSystem,
		"source_record_id":              env.SourceRef.SourceRecordID,
		"source_confidence":             string(env.SourceConfidence),
		"collector_kind":                env.CollectorKind,
		"scope_id":                      strings.TrimSpace(env.ScopeID), // source collector scope the scoped grant admits by (#12427)
		payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
	}
	if err := applyCloudResourceServiceAnchorFields(row, resource); err != nil {
		return nil, "", false, factdecode.AttributeShapeAsFactDecodeError(env.FactKind, err)
	}
	runningImageFields, err := cloudResourceRunningImageFields(resource)
	if err != nil {
		return nil, "", false, factdecode.AttributeShapeAsFactDecodeError(env.FactKind, err)
	}
	for key, value := range runningImageFields {
		row[key] = value
	}
	// #12438 shape A': stamp the winning fact's scope/generation and the
	// tombstone/AppSync payload verdicts so the summary count can prove
	// liveness from winning_row without re-reading fact_records.
	payloadcore.StampOwnerLiveness(row, env)
	// #12976: persist strictly non-secret allowlisted attributes onto
	// graph_node_owner.winning_row->'attributes' (stripped before Cypher write).
	payloadcore.StampOwnerAttributes(row, resource.ResourceType, resource.Attributes["attributes"])
	return row, uid, true, nil
}

// CloudResourceUIDForResource derives the stable CloudResource node uid from an
// already-decoded aws_resource struct, returning ok=false when the resource
// lacks the identity needed to form a stable uid (empty resource_type, or both
// resource_id and arn empty). It shares the exact resource_id fallback and
// empty-identity rules cloudResourceNodeRow uses so a caller that already
// decoded the fact (for example ExtractWorkloadCloudRelationshipRows) can obtain
// the uid without decoding the same envelope a second time.
func CloudResourceUIDForResource(resource awsv1.Resource) (string, bool) {
	resourceID := resource.ResourceID
	if resourceID == "" {
		resourceID = payloadcore.DerefString(resource.ARN)
	}
	if resource.ResourceType == "" || resourceID == "" {
		return "", false
	}
	return cloudjoin.CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID), true
}

// awsResourceMaterializationTiming groups stage durations so the completion log
// can identify whether AWS resource work is fact loading, extraction, or graph
// backend time.
type awsResourceMaterializationTiming struct {
	intent               reducercontract.Intent
	factCount            int
	nodeCount            int
	loadDuration         time.Duration
	extractDuration      time.Duration
	writeDuration        time.Duration
	retractedNodes       int
	retractDuration      time.Duration
	phasePublishDuration time.Duration
	totalDuration        time.Duration
}

func logAWSResourceMaterializationCompleted(
	ctx context.Context,
	timing awsResourceMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "aws resource materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("fact_count", timing.factCount),
		slog.Int("node_count", timing.nodeCount),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Int("retracted_node_count", timing.retractedNodes),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("phase_publish_duration_seconds", timing.phasePublishDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
