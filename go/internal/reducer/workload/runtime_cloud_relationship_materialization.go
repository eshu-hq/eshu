// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"fmt"
	"sort"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/affected"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	gcpworkload "github.com/eshu-hq/eshu/go/internal/reducer/workload/cloud/gcp"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// WorkloadCloudRelationshipMaterializationDomainDefinition returns the domain definition for workload-to-cloud relationship materialization.
func WorkloadCloudRelationshipMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkloadCloudRelationshipMaterialization,
		Summary: "project exact workload-anchored CloudResource facts into canonical USES graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "workload_cloud_relationship_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

const workloadCloudRelationshipEvidenceSource = "reducer/workload-cloud-relationship"

// WorkloadCloudRelationshipEdgeWriter persists and retracts canonical USES
// edges from workload instances to cloud resources. Implementations MUST match
// existing endpoints and MUST NOT fabricate WorkloadInstance or CloudResource
// nodes.
type WorkloadCloudRelationshipEdgeWriter interface {
	WriteWorkloadCloudRelationshipEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractWorkloadCloudRelationshipEdges(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error
}

// WorkloadCloudRelationshipMaterializationHandler projects exact workload
// anchors on aws_resource facts into canonical USES edges. Service-name-only
// and ambiguous anchors remain candidate evidence for query surfaces.
type WorkloadCloudRelationshipMaterializationHandler struct {
	FactLoader           factload.FactLoader
	EdgeWriter           WorkloadCloudRelationshipEdgeWriter
	ReadinessLookup      gpphase.ReadinessLookup
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// WorkloadInstanceExistence reports which (workload, environment) anchors
	// already have a materialized WorkloadInstance. When set, the handler
	// commits every row first (a missing anchor is a MATCH no-op) and then
	// waits, bounded, for the missing instances instead of succeeding with
	// nothing that would re-run it (#6785). Nil keeps the pre-#6785 behavior
	// (test wiring); production wires the graph-backed lookup.
	WorkloadInstanceExistence workloadinstance.ExistenceLookup
	// ReadinessWaits is the (scope, domain) readiness-wait ledger that anchors
	// the WorkloadInstance wait across superseding generations and records the
	// last partial commit. Nil treats every evaluation as the first of its
	// queue cycle (test wiring); production wires the Postgres ledger.
	ReadinessWaits crossscope.ReadinessWaitLedger
	// ReadinessMaxWait bounds the wait since the first defer. Zero means
	// crossscope.ProducerReadinessMaxWait.
	ReadinessMaxWait time.Duration
	// Now is the handler clock. Nil means time.Now.
	Now func() time.Time
	// Instruments records the eshu_dp_reducer_input_invalid_facts_total counter
	// when an aws_resource fact is quarantined as input_invalid during workload
	// anchor extraction. Optional: a nil pointer skips the counter (the
	// structured per-fact error log still emits).
	Instruments    *telemetry.Instruments
	ScopeRepos     handle.ScopeRepos     // Nil resolves graph-wide (#5385).
	WorkloadLookup WorkloadSiblingLookup // Nil keeps legacy rows (#5385).
	// ECSDeclarationCensus lists active Terraform/Terragrunt declarations
	// corpus-wide for workload↔ECS-service binding (#9661). Nil skips the
	// declaration-binding section entirely (pre-#9661 behavior); the anchor
	// path is unaffected.
	ECSDeclarationCensus ECSBindingDeclarationCensus
	// ECSTfstateLookup lists bounded active-generation terraform_state_resource
	// claims for aws_ecs_service across active terraform-state scopes. Nil skips
	// Postgres tfstate claims.
	ECSTfstateLookup cloudjoin.ECSTfstateLookup
	// ECSInstanceEnvironments lists materialized instance environments by
	// workload name for the single-instance environment leg. Nil disables
	// that leg (environment must then come from fact or terragrunt tags).
	ECSInstanceEnvironments ECSBindingInstanceLookup
	// ProvenanceWorkloads resolves corroborated ECS services and Lambda
	// functions via RUNS_IMAGE -> BUILT_FROM and APPLIED_AS <- MATCHES_STATE
	// when explicit workload anchors are absent. Nil disables provenance inference.
	ProvenanceWorkloads workloadinstance.ProvenanceWorkloadLookup
	// ProvenanceInstanceWriter persists and retracts unambiguous
	// WorkloadInstance nodes and INSTANCE_OF edges inferred from provenance.
	ProvenanceInstanceWriter workloadinstance.ProvenanceInstanceWriter
	// AffectedGraph runs the value-flow refresh emit gate over the committed
	// workload ids. Nil skips the gate and reports affected (fail open);
	// production wires the graph query runner.
	AffectedGraph affected.Runner
	// Tracer bounds the refresh emit-gate read in a span. Nil skips the span
	// (test wiring); production wires the reducer tracer.
	Tracer trace.Tracer
}

func (h WorkloadCloudRelationshipMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainWorkloadCloudRelationshipMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"workload cloud relationship materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("workload cloud relationship fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("workload cloud relationship edge writer is required")
	}
	if !h.endpointsReady(intent) {
		return reducercontract.Result{}, workloadCloudRelationshipNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	// Commit first, then wait (#6785). The ledger row is read before the fact
	// load so an unchanged poll skips the load and the graph entirely.
	wait := h.instanceWait()
	existingWait, waitFound, err := wait.Read(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("workload cloud relationship: %w", err)
	}
	if polled, handled, err := wait.Poll(ctx, intent, existingWait, waitFound); handled {
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("workload cloud relationship: %w", err)
		}
		return h.finishInstanceWait(ctx, intent, wait, polled, false, reducercontract.Result{
			IntentID: intent.IntentID,
			Domain:   reducercontract.DomainWorkloadCloudRelationshipMaterialization,
			Status:   reducercontract.ResultStatusSucceeded,
			EvidenceSummary: fmt.Sprintf(
				"workload instance wait settled; USES edges were committed earlier in generation %s", intent.GenerationID),
		})
	}

	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID,
		intent.GenerationID, []string{cloud.AWSResourceFactKind, cloud.GCPCloudResourceFactKind})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for workload cloud relationship materialization: %w", err)
	}

	rows, tally, quarantined, err := ExtractWorkloadCloudRelationshipRows(envelopes)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	rows, err = h.resolveWorkloadHandles(ctx, intent, rows, &tally)
	if err != nil {
		return reducercontract.Result{}, err
	}
	rows, quarantined, ecsSummary, err := h.appendECSBindingRows(ctx, intent, envelopes, rows, &tally, quarantined)
	if err != nil {
		// A census or lookup failure fails the intent before any commit,
		// so a partial binding can never retract a complete one.
		return reducercontract.Result{}, err
	}
	rows, provenanceInstances, provenanceSummary, err := h.appendProvenanceWorkloadRows(ctx, envelopes, rows, &tally)
	if err != nil {
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed aws_resource fact (a missing required
	// identity field) is quarantined as a visible input_invalid dead-letter —
	// counter + structured error log — while every valid workload anchor still
	// projects its edge below.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainWorkloadCloudRelationshipMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	if wait.Lookup != nil && h.ProvenanceInstanceWriter != nil && len(provenanceInstances) > 0 {
		wait.Lookup = provenanceReadyLookup{base: wait.Lookup, ready: provenanceInstanceAnchorSet(provenanceInstances)}
	}
	eval, err := wait.Evaluate(ctx, intent, existingWait, waitFound, workloadCloudRelationshipAnchors(rows))
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("workload cloud relationship: %w", err)
	}
	readyRows := 0
	if eval.Decision.Commit {
		// The commit is the scope-wide retract plus rewrite of every row; a
		// missing anchor is a MATCH no-op. A re-commit of a generation the
		// ledger already committed always retracts: the rows come from a fresh
		// fact load and a resolved anchor can disappear between evaluations.
		recommit := crossscope.CommittedInGeneration(existingWait, waitFound, intent.GenerationID)
		if err := h.commitEdges(ctx, intent, rows, provenanceInstances, recommit); err != nil {
			return reducercontract.Result{}, err
		}
		readyRows = workloadCloudRelationshipReadyRows(rows, eval)
	}
	summary := fmt.Sprintf(
		"materialized %d workload cloud USES edge(s) from %d aws resource fact(s); %d candidate(s) skipped; %d input_invalid fact(s) quarantined; %d workload instance anchor(s) missing%s%s",
		readyRows,
		len(envelopes),
		tally.totalSkipped(),
		inputInvalidCount,
		len(eval.Missing),
		ecsSummary,
		provenanceSummary,
	)
	return h.finishInstanceWait(ctx, intent, wait, eval, eval.Decision.Commit, reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainWorkloadCloudRelationshipMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: summary,
		CanonicalWrites: readyRows,
		SubSignals:      h.refreshResultSignals(ctx, intent, factdecode.InputInvalidSubSignals(inputInvalidCount), readyRows, rows),
	})
}

func (h WorkloadCloudRelationshipMaterializationHandler) endpointsReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	cloudKey := gpphase.PhaseKey{
		ScopeID:          intent.ScopeID,
		AcceptanceUnitID: "aws_resource_materialization:" + intent.ScopeID,
		SourceRunID:      intent.GenerationID,
		GenerationID:     intent.GenerationID,
		Keyspace:         gpphase.KeyspaceCloudResourceUID,
	}
	if len(intent.EntityKeys) > 0 && intent.EntityKeys[0] != "" {
		cloudKey.AcceptanceUnitID = intent.EntityKeys[0]
	}
	states := []struct {
		key   gpphase.PhaseKey
		phase gpphase.Phase
	}{
		{key: cloudKey, phase: gpphase.PhaseCanonicalNodesCommitted},
	}
	for _, state := range states {
		state.key.GenerationID = intent.GenerationID
		state.key.SourceRunID = intent.GenerationID
		if err := state.key.Validate(); err != nil {
			return false
		}
		ready, found := h.ReadinessLookup(state.key, state.phase)
		if !found || !ready {
			return false
		}
	}
	return true
}

// instanceWait builds the commit-first WorkloadInstance wait for this handler.
func (h WorkloadCloudRelationshipMaterializationHandler) instanceWait() workloadinstance.Wait {
	return workloadinstance.Wait{
		Lookup:  h.WorkloadInstanceExistence,
		Ledger:  h.ReadinessWaits,
		MaxWait: h.ReadinessMaxWait,
		Now:     h.Now,
	}
}

// finishInstanceWait writes the ledger after any commit, emits the wait
// signal, and returns the not-ready error when the wait continues.
func (h WorkloadCloudRelationshipMaterializationHandler) finishInstanceWait(
	ctx context.Context,
	intent reducercontract.Intent,
	wait workloadinstance.Wait,
	eval workloadinstance.Evaluation,
	committed bool,
	result reducercontract.Result,
) (reducercontract.Result, error) {
	if err := wait.Finish(ctx, intent, eval); err != nil {
		return reducercontract.Result{}, fmt.Errorf("workload cloud relationship: %w", err)
	}
	if eval.Decision.Outcome != "" {
		h.recordReadinessWait(ctx, eval.Decision.Outcome)
		wait.LogWait(ctx, intent, eval, committed)
	}
	if eval.Decision.Defer {
		return reducercontract.Result{}, workloadinstance.NotReadyError{ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Missing: len(eval.Missing)}
	}
	return result, nil
}

// recordReadinessWait emits one eshu_dp_reducer_readiness_waits_total point.
func (h WorkloadCloudRelationshipMaterializationHandler) recordReadinessWait(ctx context.Context, outcome string) {
	if h.Instruments == nil || h.Instruments.ReducerReadinessWaits == nil {
		return
	}
	h.Instruments.ReducerReadinessWaits.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainWorkloadCloudRelationshipMaterialization)),
		telemetry.AttrOutcome(outcome),
	))
}

type workloadCloudRelationshipNotReadyError struct {
	scopeID      string
	generationID string
}

func (e workloadCloudRelationshipNotReadyError) Error() string {
	return fmt.Sprintf(
		"cloud resource nodes not committed for workload cloud relationship scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (workloadCloudRelationshipNotReadyError) Retryable() bool { return true }

// WorkloadCloudRelationshipNodesNotReadyFailureClass identifies an in-handler readiness-gate miss: the
// workload-cloud relationship edge intent ran before its upstream cloud-resource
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
const WorkloadCloudRelationshipNodesNotReadyFailureClass = "workload_cloud_relationship_nodes_not_ready"

func (workloadCloudRelationshipNotReadyError) FailureClass() string {
	return WorkloadCloudRelationshipNodesNotReadyFailureClass
}

const (
	workloadCloudRelationshipRelationshipType = string(edgetype.Uses)
	workloadCloudRelationshipModeWorkload     = "explicit_workload_anchor"

	workloadCloudRelationshipSkipMissingWorkloadAnchor = "missing_workload_anchor"
	workloadCloudRelationshipSkipAmbiguousAnchor       = "ambiguous_anchor"
	workloadCloudRelationshipSkipMissingResource       = "missing_cloud_resource_identity"
	workloadCloudRelationshipSkipMissingEnvironment    = "missing_environment"
)

type workloadCloudRelationshipTally struct {
	skipped map[string]int
}

func newWorkloadCloudRelationshipTally() workloadCloudRelationshipTally {
	return workloadCloudRelationshipTally{skipped: make(map[string]int)}
}

func (t workloadCloudRelationshipTally) totalSkipped() int {
	total := 0
	for _, count := range t.skipped {
		total += count
	}
	return total
}

// ExtractWorkloadCloudRelationshipRows builds canonical USES edge rows only for
// aws_resource facts with exactly one explicit workload anchor. Service-name-only
// anchors stay candidate evidence and are not promoted to graph truth. Each
// aws_resource fact is decoded through the factschema seam, so a payload missing
// a required identity field dead-letters (input_invalid); the workload anchor and
// environment (service-specific fields) are read from the decoded struct's
// untyped Attributes pass-through. gcp_cloud_resource facts add rows from
// their eshu-workload and eshu-environment labels (#12263, workload/cloud/gcp).
func ExtractWorkloadCloudRelationshipRows(envelopes []facts.Envelope) ([]map[string]any, workloadCloudRelationshipTally, []factdecode.QuarantinedFact, error) {
	tally := newWorkloadCloudRelationshipTally()
	if len(envelopes) == 0 {
		return nil, tally, nil, nil
	}

	type edgeKey struct {
		workload    string
		environment string
		cloud       string
	}
	var quarantined []factdecode.QuarantinedFact
	seen := make(map[edgeKey]struct{}, len(envelopes))
	rows := make([]map[string]any, 0, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, tally, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		// The workload anchor and environment tags are typed through
		// awsv1.DecodeResourceAnchorAttributes (issue #4631): a present-but-
		// wrong-typed value is a decode failure the extractor must quarantine
		// rather than silently coerce, since a malformed anchor could otherwise
		// silently mis-key or mis-drop a workload-to-cloud-resource USES edge.
		workloadAnchor, attrErr := awsv1.DecodeResourceAnchorAttributes(resource)
		if attrErr != nil {
			quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, attrErr))
			continue
		}
		workloadIDs := uniqueSortedStrings(workloadAnchor.WorkloadIDs)
		switch len(workloadIDs) {
		case 0:
			tally.skipped[workloadCloudRelationshipSkipMissingWorkloadAnchor]++
			continue
		case 1:
		default:
			tally.skipped[workloadCloudRelationshipSkipAmbiguousAnchor]++
			continue
		}

		// Reuse the already-decoded resource to derive the uid rather than calling
		// cloudResourceNodeRow(env), which would decode the same envelope a second
		// time on this hot path. reducercloud.CloudResourceUIDForResource shares the exact
		// identity rules cloudResourceNodeRow uses.
		cloudUID, ok := reducercloud.CloudResourceUIDForResource(resource)
		if !ok {
			tally.skipped[workloadCloudRelationshipSkipMissingResource]++
			continue
		}
		environment := workloadAnchor.Environment
		if environment == "" {
			tally.skipped[workloadCloudRelationshipSkipMissingEnvironment]++
			continue
		}
		key := edgeKey{workload: workloadIDs[0], environment: environment, cloud: cloudUID}
		if _, dup := seen[key]; dup {
			continue
		}
		anchor, err := reducercloud.CloudResourceServiceAnchorDecisionForPayload(resource)
		if err != nil {
			quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, err))
			continue
		}
		seen[key] = struct{}{}
		row := map[string]any{
			"workload_id":           workloadIDs[0],
			"cloud_resource_uid":    cloudUID,
			"relationship_type":     workloadCloudRelationshipRelationshipType,
			"resolution_mode":       workloadCloudRelationshipModeWorkload,
			"environment":           environment,
			"relationship_basis":    "aws_resource_service_anchor",
			"service_anchor_source": anchor.Source,
			"service_anchor_reason": anchor.Reason,
			"source_fact_id":        env.FactID,
			"stable_fact_key":       env.StableFactKey,
			"source_system":         env.SourceRef.SourceSystem,
			"source_record_id":      env.SourceRef.SourceRecordID,
			"collector_kind":        env.CollectorKind,
		}
		// The optional workload_repository_id tag narrows the ladder to one
		// repository (compatibility doc section 2.3, second row). It stays
		// off the row when unset so existing row shapes are unchanged.
		if repoID := workloadAnchor.WorkloadRepositoryID; repoID != "" {
			row["workload_repository_id"] = repoID
		}
		rows = append(rows, row)
	}
	gcpRows, gcpSkipped, gcpQuarantined, err := gcpworkload.ExtractRows(envelopes)
	if err != nil {
		return nil, tally, nil, err
	}
	for reason, count := range gcpSkipped {
		tally.skipped[reason] += count
	}
	rows, quarantined = append(rows, gcpRows...), append(quarantined, gcpQuarantined...)
	if len(rows) == 0 {
		return nil, tally, quarantined, nil
	}
	sort.Slice(rows, func(a, b int) bool {
		left := anyToString(rows[a]["workload_id"]) + "@" + anyToString(rows[a]["environment"]) + "->" + anyToString(rows[a]["cloud_resource_uid"])
		right := anyToString(rows[b]["workload_id"]) + "@" + anyToString(rows[b]["environment"]) + "->" + anyToString(rows[b]["cloud_resource_uid"])
		return left < right
	})
	return rows, tally, quarantined, nil
}
