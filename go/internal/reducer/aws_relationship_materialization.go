// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/truth"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// awsRelationshipMaterializationDomainDefinition returns the additive
// definition for AWS relationship edge projection. It is additive (not part of
// DefaultDomainDefinitions) because the handler requires an explicitly wired
// CloudResourceEdgeWriter and factload.FactLoader; registering it without them would
// silently drop every intent (issue #805).
func awsRelationshipMaterializationDomainDefinition() DomainDefinition {
	return DomainDefinition{
		Domain:  DomainAWSRelationshipMaterialization,
		Summary: "project aws_relationship facts into canonical AWS relationship graph edges",
		Ownership: OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "aws_relationship_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// awsRelationshipEvidenceSource tags AWS relationship edges written by this
// reducer so the prior-generation retract path scopes its delete to
// reducer-owned AWS relationship edges and never touches edges owned by other
// writers.
const awsRelationshipEvidenceSource = "reducer/aws-relationships"

// AWSRelationshipEvidenceSource returns the evidence-source string for
// reducer-owned AWS relationship edges, exported so cmd/reducer can wire the
// ProjectedSourceEdgeBackfiller against the same value this handler uses.
func AWSRelationshipEvidenceSource() string { return awsRelationshipEvidenceSource }

// CloudResourceEdgeWriter persists and retracts canonical AWS, Azure, and GCP
// relationship edges between CloudResource nodes. Implementations MUST be
// idempotent by (source uid, relationship_type, target uid) so reducer
// retries and duplicate facts converge on one edge, and MUST NOT fabricate
// endpoint nodes: a row whose source or target node is absent is a no-op.
type CloudResourceEdgeWriter interface {
	WriteCloudResourceEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractCloudResourceEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
	// RetractCloudResourceEdgesByUIDs removes reducer-owned CloudResource edges
	// for the given scopes, enumerating source CloudResource uids from the
	// projected-source ledger instead of scanning the whole :CloudResource
	// label. Implementations MUST treat an empty sourceUIDs as a no-op.
	RetractCloudResourceEdgesByUIDs(ctx context.Context, sourceUIDs []string, scopeIDs []string, evidenceSource string) error
}

// AWSRelationshipMaterializationHandler reduces one AWS relationship
// materialization follow-up into canonical AWS relationship edge writes. It
// gates on the GraphProjectionPhaseCanonicalNodesCommitted readiness phase that
// DomainAWSResourceMaterialization (PR 1) publishes on the CloudResource
// keyspace, so edges never resolve against a generation whose nodes have not
// committed. It then loads the scope generation's aws_resource and
// aws_relationship facts, resolves both endpoints to CloudResource uids through
// a bounded in-memory join index (no per-edge graph round trip), and hands the
// resolved batch to the edge writer. Unresolved endpoints are counted and
// logged, never written and never dropped silently (issue #805).
type AWSRelationshipMaterializationHandler struct {
	FactLoader factload.FactLoader
	EdgeWriter CloudResourceEdgeWriter
	// ReadinessLookup reports whether the canonical-nodes-committed phase has
	// been published for the intent's scope generation. A nil lookup keeps the
	// gate open (test wiring); production wires the durable Postgres lookup.
	ReadinessLookup gpphase.ReadinessLookup
	// PriorGenerationCheck reports whether the scope has a generation strictly older than the given generation.
	// Nil keeps retract behavior conservative (always retract before write).
	PriorGenerationCheck PriorGenerationCheck
	// Ledger records and enumerates source CloudResource uids of projected AWS
	// relationship edges so retraction can enumerate uids from the ledger and
	// use anchored-delete instead of scanning the whole :CloudResource label.
	// Nil preserves the pre-ledger whole-scope retract (RetractCloudResourceEdges).
	Ledger      ProjectedSourceLedger
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
	// CrossScopeTargets loads matching target aws_resource facts from active
	// sibling AWS scopes sharing the same (account_id, region). Nil keeps
	// resolution within intent.ScopeID.
	CrossScopeTargets cloudjoin.SiblingTargetLoader
	// GlobalExposureTargets loads committed aws-global CloudFront and WAFv2
	// targets for Phase 2 indirect exposure evaluation (#12305).
	GlobalExposureTargets cloudjoin.GlobalExposureTargetLoader
	// CloudflareWAF loads active cloudflare_waf_ruleset facts for Phase 2
	// CloudFront edge WAF evaluation (#12305).
	CloudflareWAF cloudjoin.CloudflareWAFLoader
	// ReadinessWaits persists the bounded commit-first deferral state when a
	// registered sibling scope in the same (account_id, region) has a pending
	// generation or has not yet committed canonical CloudResource nodes.
	ReadinessWaits         crossscope.ReadinessWaitLedger
	ReadinessMaxWait       time.Duration
	Now                    func() time.Time
	Logger                 *slog.Logger
	IndirectExposureWriter internetexposure.IndirectExposureWriter
}

// Handle executes one AWS relationship materialization intent.
func (h AWSRelationshipMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != DomainAWSRelationshipMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"aws relationship materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("aws relationship materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("aws relationship materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerAWSRelationshipMaterialization,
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
		return reducercontract.Result{}, awsRelationshipNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	var existingWait crossscope.ReadinessWait
	var waitFound bool
	if h.ReadinessWaits != nil {
		var waitErr error
		existingWait, waitFound, waitErr = h.ReadinessWaits.GetReadinessWait(ctx, intent.ScopeID, DomainAWSRelationshipMaterialization)
		if waitErr != nil {
			return reducercontract.Result{}, fmt.Errorf("read aws relationship readiness wait: %w", waitErr)
		}
	}
	if pollRes, handled, pollErr := h.pollAWSRelationshipSiblingWait(ctx, intent, existingWait, waitFound); handled {
		return pollRes, pollErr
	}

	loadStart := time.Now()
	factKinds := []string{cloud.AWSResourceFactKind, cloud.AWSRelationshipFactKind}
	if h.IndirectExposureWriter != nil {
		factKinds = append(factKinds, cloud.EC2InstancePostureFactKind)
	}
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		factKinds,
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for aws relationship materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	resourceEnvelopes, relationshipEnvelopes := cloudjoin.SplitAWSFactEnvelopes(envelopes)

	// Second readiness gate, conditional on the batch. canonicalNodesReady above
	// covers this domain's own acceptance unit, which materializes ordinary
	// aws_resource nodes. The source endpoint of ec2_instance_uses_ami is not
	// one of those: the EC2 instance is excluded from generic resource
	// materialization (#5448) and committed by DomainEC2InstanceNodeMaterialization
	// under a different acceptance unit, and the same holds for any other
	// relationship endpoint that names an instance node (an alarm observing an
	// EC2 metric is the #6228 case). Without this, relationship work that
	// wins the race writes a sourceless edge -- MATCH finds nothing, MERGE never
	// runs, no error is raised, the work item succeeds, and the later
	// instance-node commit does not reopen it (#5717).
	if batchNeedsEC2InstanceNodes(resourceEnvelopes, relationshipEnvelopes) && !h.ec2InstanceNodesReady(intent) {
		return reducercontract.Result{}, awsRelationshipEC2InstanceNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	extractStart := time.Now()
	siblingResources, pendingSiblings, siblingErr := h.loadSiblingTargetResources(ctx, intent.ScopeID, resourceEnvelopes, relationshipEnvelopes)
	if siblingErr != nil {
		return reducercontract.Result{}, siblingErr
	}
	rows, tally, quarantined, err := extractAWSRelationshipEdgeRowsWithSiblings(
		resourceEnvelopes, siblingResources, relationshipEnvelopes, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, err
	}
	indirectRes, indirectQuarantined, err := h.extractIndirectExposurePhase2(
		ctx, intent, envelopes, resourceEnvelopes, siblingResources, relationshipEnvelopes,
	)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, indirectQuarantined...)
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, DomainAWSRelationshipMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	retractDuration, writeDuration, canonicalWrites, skipRetract, deferredErr, err := h.commitAndWaitAWSRelationships(
		ctx, intent, existingWait, waitFound, rows, tally, pendingSiblings, indirectRes,
	)
	if deferredErr != nil || err != nil {
		if deferredErr != nil {
			return reducercontract.Result{}, deferredErr
		}
		return reducercontract.Result{}, err
	}

	h.recordTally(ctx, tally)
	logAWSRelationshipMaterializationCompleted(ctx, awsRelationshipMaterializationTiming{
		intent:             intent,
		resourceFactCount:  len(resourceEnvelopes),
		relationshipCount:  len(relationshipEnvelopes),
		edgeCount:          canonicalWrites,
		resolvedTally:      tally.resolved,
		unresolvedTally:    tally.unresolved,
		ambiguousTally:     tally.ambiguous,
		unresolvedSrcTally: tally.unresolvedSource,
		crossScopeTally:    tally.crossScopeEndpoint,
		skipRetract:        skipRetract,
		loadDuration:       loadDuration,
		extractDuration:    extractDuration,
		retractDuration:    retractDuration,
		writeDuration:      writeDuration,
		totalDuration:      time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   DomainAWSRelationshipMaterialization,
		Status:   ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d aws relationship edge(s) from %d relationship fact(s); %d target(s) unresolved; %d input_invalid fact(s) quarantined",
			canonicalWrites,
			len(relationshipEnvelopes),
			tally.totalUnresolved(),
			inputInvalidCount,
		),
		CanonicalWrites: canonicalWrites,
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// canonicalNodesReady reports whether the PR-1 canonical-nodes-committed phase
// is published for this intent's scope generation. The phase key is derived the
// same way DomainAWSResourceMaterialization publishes it (publishIntentGraphPhase
// -> graphProjectionPhaseStateForIntent), so the lookup matches the published
// row. A nil lookup keeps the gate open for test wiring.
func (h AWSRelationshipMaterializationHandler) canonicalNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	state, ok := graphProjectionPhaseStateForIntent(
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

// shouldSkipRetract mirrors the SQL relationship domain: skip the prior-edge
// retract on the very first generation for a scope (no prior edges to remove)
// and only on the first attempt, so a retried attempt still cleans up a partial
// prior write.
func (h AWSRelationshipMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for aws relationship retract: %w", err)
	}
	return !hasPrior, nil
}

// recordTally emits the edge-projection counter dimensioned by
// (relationship_type, join_mode), the contract registered for
// eshu_dp_aws_relationship_edges_total. Each tally entry carries the real AWS
// relationship type (e.g. USES_KMS_KEY) and the resolution mode that produced
// it — arn / bare_id / correlation_anchor for materialized edges, or unresolved
// when an endpoint was not a materialized node in this generation. The
// per-target_type breakdown (which service was not scanned) is the completion
// log's job, not a metric label, so cardinality stays bounded.
func (h AWSRelationshipMaterializationHandler) recordTally(ctx context.Context, tally awsRelationshipEdgeTally) {
	if h.Instruments == nil || h.Instruments.AWSRelationshipEdges == nil {
		return
	}
	for key, count := range tally.byRelTypeMode {
		h.Instruments.AWSRelationshipEdges.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrRelationshipType(key.relationshipType),
			telemetry.AttrJoinMode(key.mode),
		))
	}
}

func (t awsRelationshipEdgeTally) totalUnresolved() int {
	total := 0
	for _, count := range t.unresolved {
		total += count
	}
	for _, count := range t.unresolvedSource {
		total += count
	}
	return total
}

// awsRelationshipNodesNotReadyError marks the readiness-gate miss as retryable
// so the durable queue re-runs the intent once PR-1 nodes commit, instead of
// failing terminally or writing edges against absent nodes.
type awsRelationshipNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e awsRelationshipNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (awsRelationshipNodesNotReadyError) Retryable() bool { return true }

// AWSRelationshipNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// AWS relationship edge intent ran before its upstream cloud-resource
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
const AWSRelationshipNodesNotReadyFailureClass = "aws_relationship_nodes_not_ready"

func (awsRelationshipNodesNotReadyError) FailureClass() string {
	return AWSRelationshipNodesNotReadyFailureClass
}

// awsRelationshipMaterializationTiming groups stage durations and the
// resolution tally so the completion log identifies fact-load, extraction,
// retract, and graph-write time, plus which target types lost edges.
type awsRelationshipMaterializationTiming struct {
	intent             reducercontract.Intent
	resourceFactCount  int
	relationshipCount  int
	edgeCount          int
	resolvedTally      map[string]int
	unresolvedTally    map[string]int
	ambiguousTally     map[string]int
	unresolvedSrcTally map[string]int
	crossScopeTally    map[string]int
	skipRetract        bool
	loadDuration       time.Duration
	extractDuration    time.Duration
	retractDuration    time.Duration
	writeDuration      time.Duration
	totalDuration      time.Duration
}

// crossScopeTotal sums a by-target-type cross-scope refusal tally.
func crossScopeTotal(byType map[string]int) int {
	total := 0
	for _, n := range byType {
		total += n
	}
	return total
}

func logAWSRelationshipMaterializationCompleted(
	ctx context.Context,
	timing awsRelationshipMaterializationTiming,
) {
	// A cross-scope endpoint is an invariant violation, not graceful
	// degradation: the fact loader is scoped by (scope_id, generation_id), so a
	// non-zero count means facts from another scope reached this join and would
	// have been written under this intent's scope_id (#6162). It gets its own
	// WARN because the completion line below is INFO, and #6162 went undiagnosed
	// for weeks precisely because its only evidence sat in an INFO burst.
	if count := crossScopeTotal(timing.crossScopeTally); count > 0 {
		slog.WarnContext(
			ctx, "aws relationship materialization refused cross-scope endpoints",
			log.ScopeID(timing.intent.ScopeID),
			log.GenerationID(timing.intent.GenerationID),
			log.Domain(string(timing.intent.Domain)),
			slog.Int("cross_scope_endpoint_count", count),
			slog.String("cross_scope_endpoint_by_type", formatTally(timing.crossScopeTally)),
		)
	}
	slog.InfoContext(
		ctx, "aws relationship materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("resource_fact_count", timing.resourceFactCount),
		slog.Int("relationship_fact_count", timing.relationshipCount),
		slog.Int("edge_count", timing.edgeCount),
		slog.String("resolved_by_mode", formatTally(timing.resolvedTally)),
		slog.String("unresolved_target_by_type", formatTally(timing.unresolvedTally)),
		slog.String("ambiguous_target_by_type", formatTally(timing.ambiguousTally)),
		slog.String("unresolved_source_by_type", formatTally(timing.unresolvedSrcTally)),
		slog.Int("cross_scope_endpoint_count", crossScopeTotal(timing.crossScopeTally)),
		slog.Bool("skip_retract", timing.skipRetract),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}

// formatTally forwards to [payloadcore.FormatTally].
func formatTally(counts map[string]int) string {
	return payloadcore.FormatTally(counts)
}

func (h AWSRelationshipMaterializationHandler) commitAndWaitAWSRelationships(
	ctx context.Context,
	intent reducercontract.Intent,
	existingWait crossscope.ReadinessWait,
	waitFound bool,
	rows []map[string]any,
	tally awsRelationshipEdgeTally,
	pendingSiblings []string,
	indirectRes internetexposure.IndirectExposureResult,
) (retractDuration, writeDuration time.Duration, canonicalWrites int, skipRetract bool, deferredErr, err error) {
	waitDecision, hasWait := h.evaluateAWSRelationshipWaitDecision(intent, existingWait, waitFound, tally, pendingSiblings)
	if waitDecision.Commit {
		if !crossscope.CommittedInGeneration(existingWait, waitFound, intent.GenerationID) {
			if skipRetract, err = h.shouldSkipRetract(ctx, intent); err != nil {
				return 0, 0, 0, false, nil, err
			}
		}
		retractDuration, writeDuration, err = h.retractAndWriteAWSRelationshipEdges(ctx, intent, rows, skipRetract)
		if err != nil {
			return retractDuration, writeDuration, 0, skipRetract, nil, err
		}
		if err = internetexposure.CommitIndirectExposure(ctx, h.IndirectExposureWriter, intent.ScopeID, intent.GenerationID, skipRetract, indirectRes); err != nil {
			return retractDuration, writeDuration, 0, skipRetract, nil, err
		}
		canonicalWrites = len(rows)
	}
	if hasWait {
		if err = h.applyTargetWaitDecision(ctx, intent, waitDecision); err != nil {
			return retractDuration, writeDuration, canonicalWrites, skipRetract, nil, err
		}
		if waitDecision.Defer {
			deferredErr = awsRelationshipTargetNotReadyError{scopeID: intent.ScopeID, generationID: intent.GenerationID, pendingCount: len(pendingSiblings)}
		}
	}
	return retractDuration, writeDuration, canonicalWrites, skipRetract || !waitDecision.Commit, deferredErr, nil
}
