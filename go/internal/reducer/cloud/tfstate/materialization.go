// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// terraformStateCloudEvidenceSource stamps APPLIED_AS edges written by this
// domain so per-generation retraction deletes only reducer/tfstate-cloud rows.
const terraformStateCloudEvidenceSource = "reducer/tfstate-cloud"

// ec2InstanceNodeEntityKeyPrefix names the canonical EC2 node acceptance unit
// when ec2_instance_posture facts are materialized in the same scope.
const ec2InstanceNodeEntityKeyPrefix = "ec2_instance_node_materialization:"

// Bounded outcome labels emitted on eshu_dp_tfstate_cloud_edges_total{outcome}.
const (
	OutcomeMaterialized = "materialized"
	OutcomeUnmanaged    = "unmanaged"
	OutcomeAmbiguous    = "ambiguous"
	OutcomeSkipped      = "skipped"
)

// TerraformStateCloudNodesNotReadyFailureClass marks readiness deferral as
// non-counting retryable in reducer_queue_readiness_sql.go and
// reducer_waiting_store.go so intents wait cleanly until target CloudResource
// nodes commit.
const TerraformStateCloudNodesNotReadyFailureClass = "terraform_state_cloud_nodes_not_ready"

// ActiveStateARNMatch carries one active, non-tombstone Terraform state
// resource that reported a normalized AWS ARN in its state attributes.
type ActiveStateARNMatch struct {
	ARN               string
	StateScopeID      string
	StateGenerationID string
	Lineage           string
	Address           string
	ResourceType      string
}

// StateARNLookup resolves active Terraform state resources claiming any of the
// candidate AWS ARNs via the bounded Postgres query over migration 180's partial
// ARN index.
type StateARNLookup interface {
	LoadActiveTerraformStateMatchesByARN(
		ctx context.Context,
		scopeID string,
		generationID string,
		arns []string,
	) ([]ActiveStateARNMatch, error)
}

// AppliedAsEdgeWriter persists and retracts (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
// graph edges without fabricating endpoint nodes.
type AppliedAsEdgeWriter interface {
	WriteAppliedAsEdges(
		ctx context.Context,
		rows []map[string]any,
		scopeID string,
		generationID string,
		evidenceSource string,
	) error
	RetractAppliedAsEdges(
		ctx context.Context,
		scopeIDs []string,
		generationID string,
		evidenceSource string,
	) error
}

// MaterializationDomainDefinition returns the additive domain contract for
// Terraform state to CloudResource APPLIED_AS edge materialization.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainTerraformStateCloudMaterialization,
		Summary: "join active terraform_state_resource ARNs against CloudResource UIDs into exact APPLIED_AS graph edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "terraform_state_cloud_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerAppliedDeclaration,
				truth.LayerObservedResource,
			},
		},
	}
}

// Handler materializes exact APPLIED_AS edges from active Terraform state
// resources to already-committed CloudResource nodes.
type Handler struct {
	FactLoader           factload.FactLoader
	StateARNLookup       StateARNLookup
	StateNodeExistence   StateNodeExistenceLookup
	EdgeWriter           AppliedAsEdgeWriter
	CrossStackLookup     CrossStackLookup
	TargetNodeExistence  TargetNodeExistenceLookup
	CrossStackEdgeWriter CrossStackEdgeWriter
	ReadinessLookup      gpphase.ReadinessLookup
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
}

type cloudCandidate struct {
	TargetUID            string
	ARN                  string
	ResourceID           string
	Name                 string
	ResourceType         string
	Tags                 map[string]string
	PhysicalAnchorHashes []string
	SourceOrderKey       string
}

type tfstateCloudTally struct {
	materialized          int
	unmanaged             int
	ambiguous             int
	skipped               int
	sourceNotMaterialized int
}

// Handle processes one DomainTerraformStateCloudMaterialization reducer intent.
func (h Handler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainTerraformStateCloudMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"terraform state cloud materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("terraform state cloud materialization fact loader is required")
	}
	if h.StateARNLookup == nil {
		return reducercontract.Result{}, fmt.Errorf("terraform state cloud materialization state ARN lookup is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("terraform state cloud materialization edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerTerraformStateCloudMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	if !h.primaryTargetNodesReady(intent) {
		return reducercontract.Result{}, terraformStateCloudNodesNotReadyError{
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
		[]string{cloud.AWSResourceFactKind, cloud.EC2InstancePostureFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for terraform state cloud materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	candidates, hasEC2Posture, skippedCount, quarantined, err := collectCloudCandidates(envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if hasEC2Posture && !h.ec2InstanceNodesReady(intent) {
		return reducercontract.Result{}, terraformStateCloudNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx,
		h.Instruments,
		reducercontract.DomainTerraformStateCloudMaterialization,
		intent.ScopeID,
		intent.GenerationID,
		quarantined,
	)

	matchesByARN := map[string][]ActiveStateARNMatch{}
	arns := distinctSortedCandidateARNs(candidates)
	if len(arns) > 0 {
		matches, err := h.StateARNLookup.LoadActiveTerraformStateMatchesByARN(ctx, intent.ScopeID, intent.GenerationID, arns)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("lookup active terraform state ARNs: %w", err)
		}
		matchesByARN = indexStateMatchesByARN(matches)
	}

	rows, tally := buildAppliedAsRows(candidates, skippedCount, matchesByARN)
	rows, tally, err = h.filterRowsToExistingStateNodes(ctx, rows, tally)
	if err != nil {
		return reducercontract.Result{}, err
	}
	extractDuration := time.Since(extractStart)

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	var retractDuration time.Duration
	if !skipRetract {
		retractStart := time.Now()
		if err := h.EdgeWriter.RetractAppliedAsEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			terraformStateCloudEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical applied_as edges: %w", err)
		}
		retractDuration = time.Since(retractStart)
	}

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.EdgeWriter.WriteAppliedAsEdges(
			ctx,
			rows,
			intent.ScopeID,
			intent.GenerationID,
			terraformStateCloudEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical applied_as edges: %w", err)
		}
		writeDuration = time.Since(writeStart)
	}

	phase2Writes, phase2Summary, err := h.runCrossStackPhase2(ctx, intent, skipRetract, candidates, rows, matchesByARN)
	if err != nil {
		return reducercontract.Result{}, err
	}

	h.recordOutcomeMetrics(ctx, tally)
	h.logCompletion(ctx, intent, tally, phase2Summary, inputInvalidCount, skipRetract, loadDuration, extractDuration, retractDuration, writeDuration, time.Since(totalStart))

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainTerraformStateCloudMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d APPLIED_AS edge(s); %d unmanaged; %d ambiguous; %d skipped (%d source_not_materialized); %d input_invalid fact(s) quarantined; phase2: APPLIED_FROM_MODULE=%d READS_REMOTE_STATE=%d READS_CLOUD_RESOURCE=%d TAG_CORRELATED_WITH=%d",
			tally.materialized,
			tally.unmanaged,
			tally.ambiguous,
			tally.skipped,
			tally.sourceNotMaterialized,
			inputInvalidCount,
			phase2Summary.moduleMaterialized,
			phase2Summary.remoteMaterialized,
			phase2Summary.dataReadMaterialized,
			phase2Summary.tagMatchedUnambiguous,
		),
		CanonicalWrites: len(rows) + phase2Writes,
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// filterRowsToExistingStateNodes queries StateNodeExistence for every distinct
// candidate source_uid and reclassifies rows whose TerraformStateResource node
// is absent in Neo4j as skipped (source_not_materialized) before any retract,
// write, metric, CanonicalWrites, or evidence summary reads rows/tally. A nil
// StateNodeExistence (test wiring) or empty rows slice is a no-op passthrough.
func (h Handler) filterRowsToExistingStateNodes(
	ctx context.Context,
	rows []map[string]any,
	tally tfstateCloudTally,
) ([]map[string]any, tfstateCloudTally, error) {
	if len(rows) == 0 || h.StateNodeExistence == nil {
		return rows, tally, nil
	}

	seen := make(map[string]struct{}, len(rows))
	sourceUIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		uid, _ := row["source_uid"].(string)
		if uid == "" {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		sourceUIDs = append(sourceUIDs, uid)
	}
	existing, err := h.StateNodeExistence.ExistingTerraformStateResourceUIDs(ctx, sourceUIDs)
	if err != nil {
		return nil, tally, fmt.Errorf("check terraform state resource node existence: %w", err)
	}

	presentRows := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		sourceUID, _ := row["source_uid"].(string)
		if _, ok := existing[sourceUID]; ok {
			presentRows = append(presentRows, row)
			continue
		}
		tally.materialized--
		tally.skipped++
		tally.sourceNotMaterialized++
	}
	return presentRows, tally, nil
}

func (h Handler) primaryTargetNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	key, ok := gpphase.KeyFromScope(intent.ScopeID, intent.GenerationID, intent.EntityKeys, gpphase.KeyspaceCloudResourceUID)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

func (h Handler) ec2InstanceNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	ec2EntityKey := ec2InstanceNodeEntityKeyPrefix + strings.TrimSpace(intent.ScopeID)
	if gpphase.AcceptanceUnitID(intent.ScopeID, intent.EntityKeys) == ec2EntityKey {
		return true
	}
	key, ok := gpphase.KeyFromScope(intent.ScopeID, intent.GenerationID, []string{ec2EntityKey}, gpphase.KeyspaceCloudResourceUID)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

func (h Handler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for applied_as retract: %w", err)
	}
	return !hasPrior, nil
}

func (h Handler) recordOutcomeMetrics(ctx context.Context, tally tfstateCloudTally) {
	if h.Instruments == nil {
		return
	}
	outcomes := []struct {
		label string
		count int
	}{
		{label: OutcomeMaterialized, count: tally.materialized},
		{label: OutcomeUnmanaged, count: tally.unmanaged},
		{label: OutcomeAmbiguous, count: tally.ambiguous},
		{label: OutcomeSkipped, count: tally.skipped},
	}
	for _, entry := range outcomes {
		if entry.count == 0 {
			continue
		}
		h.Instruments.RecordTerraformStateCloudEdgeOutcome(ctx, entry.label, int64(entry.count))
	}
}

func (h Handler) logCompletion(
	ctx context.Context,
	intent reducercontract.Intent,
	tally tfstateCloudTally,
	phase2 phase2MetricsSummary,
	inputInvalidCount int,
	skipRetract bool,
	loadDuration time.Duration,
	extractDuration time.Duration,
	retractDuration time.Duration,
	writeDuration time.Duration,
	totalDuration time.Duration,
) {
	attrs := []any{
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(intent.Domain)),
		slog.Int("materialized_count", tally.materialized),
		slog.Int("unmanaged_count", tally.unmanaged),
		slog.Int("ambiguous_count", tally.ambiguous),
		slog.Int("skipped_count", tally.skipped),
		slog.Int("source_not_materialized_count", tally.sourceNotMaterialized),
		slog.Int("applied_from_module_count", phase2.moduleMaterialized),
		slog.Int("applied_from_module_ambiguous_count", phase2.moduleAmbiguous),
		slog.Int("applied_from_module_unresolved_count", phase2.moduleUnresolved),
		slog.Int("reads_remote_state_count", phase2.remoteMaterialized),
		slog.Int("reads_cloud_resource_count", phase2.dataReadMaterialized),
		slog.Int("tag_correlated_with_count", phase2.tagMatchedUnambiguous),
		slog.Int64("tag_correlated_with_ambiguous_refused_count", phase2.tagAmbiguousRefused),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.Bool("skip_retract", skipRetract),
		slog.Int64("load_ms", loadDuration.Milliseconds()),
		slog.Int64("extract_ms", extractDuration.Milliseconds()),
		slog.Int64("retract_ms", retractDuration.Milliseconds()),
		slog.Int64("write_ms", writeDuration.Milliseconds()),
		slog.Int64("total_ms", totalDuration.Milliseconds()),
	}
	slog.InfoContext(ctx, "terraform state cloud materialization completed", attrs...)
}

type terraformStateCloudNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e terraformStateCloudNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (terraformStateCloudNodesNotReadyError) Retryable() bool { return true }

func (terraformStateCloudNodesNotReadyError) FailureClass() string {
	return TerraformStateCloudNodesNotReadyFailureClass
}
