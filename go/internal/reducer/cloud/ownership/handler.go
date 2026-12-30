// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// DomainDefinition returns the additive reducer domain definition for
// DomainCloudResourceOwnershipCorrelation (#12462).
func DomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainCloudResourceOwnershipCorrelation,
		Summary: "correlate AWS ECR repositories and Lambda functions to owning repositories with derived DERIVED_OWNED_BY provenance edges",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "cloud_resource_ownership_correlation",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
				truth.LayerSourceDeclaration,
			},
		},
		CrossScopeDependencies: scope.DependenciesForRegistration(reducercontract.DomainCloudResourceOwnershipCorrelation),
	}
}

// Handler executes DomainCloudResourceOwnershipCorrelation intents.
type Handler struct {
	FactLoader      load.FactLoader
	EdgeWriter      EdgeWriter
	WorkflowLookup  WorkflowImageLookup
	EvidenceReader  GraphEvidenceReader
	ReadinessLookup readiness.ReadinessLookup
	// DeployTargetLookup loads workflow `aws lambda update-function-code`
	// deploy targets for Tier 2b. Nil skips the tier (no deploy edges).
	DeployTargetLookup WorkflowDeployTargetLookup
	// Clock measures stage durations for structured completion logs. Nil falls
	// back to clock.System() so replay and tests can inject a deterministic clock.
	Clock       clock.Clock
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
}

func (h Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// Handle correlates one AWS scope generation's ECR repositories and Lambda
// functions to owning Repository nodes and projects DERIVED_OWNED_BY edges.
// Retract executes unconditionally on every intent so vanished resources never
// leave stale DERIVED_OWNED_BY edges behind.
func (h Handler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := h.now()
	if intent.Domain != reducercontract.DomainCloudResourceOwnershipCorrelation {
		return reducercontract.Result{}, fmt.Errorf(
			"cloud resource ownership handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("cloud resource ownership fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("cloud resource ownership edge writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerCloudResourceOwnershipCorrelation,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	if !h.sourceNodesReady(intent) {
		return reducercontract.Result{}, cloudResourceOwnershipNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	loadStart := h.now()
	envelopes, err := load.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.AWSResourceFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for cloud resource ownership correlation: %w", err)
	}
	loadDuration := h.now().Sub(loadStart)

	targets, quarantined, err := ExtractTargetResources(envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount := decode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainCloudResourceOwnershipCorrelation,
		intent.ScopeID, intent.GenerationID, quarantined,
	)

	correlateStart := h.now()
	decisions, edgeRows, workflowTruncated, err := h.correlateTargets(ctx, intent, targets)
	if err != nil {
		return reducercontract.Result{}, err
	}
	correlateDuration := h.now().Sub(correlateStart)

	// Retract runs unconditionally on every intent (even when 0 targets remain)
	// so prior-generation DERIVED_OWNED_BY edges never survive resource removal.
	retractStart := h.now()
	deletedCount, err := h.EdgeWriter.RetractDerivedOwnershipEdges(
		ctx, []string{intent.ScopeID}, intent.GenerationID, EvidenceSource,
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("retract derived ownership edges: %w", err)
	}
	retractDuration := h.now().Sub(retractStart)

	writeStart := h.now()
	var writeResult DerivedOwnershipWriteResult
	if len(edgeRows) > 0 {
		writeResult, err = h.EdgeWriter.WriteDerivedOwnershipEdges(
			ctx, edgeRows, intent.ScopeID, intent.GenerationID, EvidenceSource,
		)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("write derived ownership edges: %w", err)
		}
	}
	writeDuration := h.now().Sub(writeStart)

	tally := tallyDecisions(decisions)
	h.recordMetrics(ctx, decisions, writeResult, deletedCount)

	slog.InfoContext(
		ctx, "cloud resource ownership correlation completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(intent.Domain)),
		slog.Int("target_count", len(targets)),
		slog.Int("admitted_decisions", tally.admitted),
		slog.Int("admitted_edges", writeResult.Admitted),
		slog.Int("ambiguous_count", tally.ambiguous),
		slog.Int("unresolved_count", tally.unresolved),
		slog.Int("rejected_negative_count", tally.rejectedNegative),
		slog.Int("endpoint_missing_count", writeResult.EndpointMissing),
		slog.Int("retracted_edges", deletedCount),
		slog.Bool("workflow_lookup_truncated", workflowTruncated),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.Float64("load_facts_duration_seconds", loadDuration.Seconds()),
		slog.Float64("correlate_duration_seconds", correlateDuration.Seconds()),
		slog.Float64("retract_duration_seconds", retractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", writeDuration.Seconds()),
		slog.Float64("total_duration_seconds", h.now().Sub(totalStart).Seconds()),
	)

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainCloudResourceOwnershipCorrelation,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"evaluated %d target(s): %d admitted edge(s), %d ambiguous, %d unresolved, %d rejected_negative, %d endpoint_missing, %d retracted, %d input_invalid quarantined",
			len(targets),
			writeResult.Admitted,
			tally.ambiguous,
			tally.unresolved,
			tally.rejectedNegative,
			writeResult.EndpointMissing,
			deletedCount,
			inputInvalidCount,
		),
		CanonicalWrites: writeResult.Admitted,
		SubSignals:      decode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h Handler) correlateTargets(
	ctx context.Context,
	intent reducercontract.Intent,
	targets []TargetResource,
) ([]Decision, []map[string]any, bool, error) {
	if len(targets) == 0 {
		return nil, nil, false, nil
	}
	evidenceReq, registryHosts, ecrRepoKeys := BuildGraphEvidenceRequest(targets)

	var (
		workflowRecords   []pgownership.WorkflowImageRecord
		workflowTruncated bool
		err               error
	)
	if h.WorkflowLookup != nil && len(registryHosts) > 0 && len(ecrRepoKeys) > 0 {
		workflowRecords, workflowTruncated, err = h.WorkflowLookup.ListActiveWorkflowImageEvidence(
			ctx, registryHosts, ecrRepoKeys,
		)
		if err != nil {
			return nil, nil, false, fmt.Errorf("load workflow image evidence: %w", err)
		}
		if workflowTruncated {
			slog.WarnContext(
				ctx, "cloud resource ownership workflow image lookup truncated at safety cap; failing closed on workflow-backed admission",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				slog.Int("loaded_rows", len(workflowRecords)),
			)
			// Fail closed: never pass a partial workflow slice into correlation.
			workflowRecords = nil
		}
	}

	var evidence GraphEvidenceSnapshot
	if h.EvidenceReader != nil {
		evidence, err = h.EvidenceReader.LoadEvidence(ctx, evidenceReq)
		if err != nil {
			return nil, nil, false, fmt.Errorf("load graph evidence for cloud resource ownership: %w", err)
		}
	}
	if workflowTruncated {
		evidence.Truncated.WorkflowLookup = true
	}
	if err := h.loadLambdaDeployTargets(ctx, intent, targets, &evidence); err != nil {
		return nil, nil, false, err
	}

	decisions := Correlate(targets, workflowRecords, evidence)
	var edgeRows []map[string]any
	for _, d := range decisions {
		edgeRows = append(edgeRows, d.EdgeRows()...)
	}
	return decisions, edgeRows, workflowTruncated, nil
}

// loadLambdaDeployTargets fills evidence.LambdaDeployTargets for the scope's
// Lambda function names. A truncated lookup is never correlated partially:
// the rows are dropped and Truncated.LambdaDeployTargets fails Tier 2b closed.
func (h Handler) loadLambdaDeployTargets(
	ctx context.Context,
	intent reducercontract.Intent,
	targets []TargetResource,
	evidence *GraphEvidenceSnapshot,
) error {
	if h.DeployTargetLookup == nil {
		return nil
	}
	names := LambdaDeployTargetLookupNames(targets)
	if len(names) == 0 {
		return nil
	}
	records, truncated, err := h.DeployTargetLookup.ListActiveWorkflowLambdaDeployTargets(ctx, names)
	if err != nil {
		return fmt.Errorf("load workflow lambda deploy targets: %w", err)
	}
	if truncated {
		slog.WarnContext(
			ctx, "cloud resource ownership workflow deploy-target lookup truncated at safety cap; failing closed on deploy-target admission",
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.Int("loaded_rows", len(records)),
		)
		evidence.Truncated.LambdaDeployTargets = true
		return nil
	}
	evidence.LambdaDeployTargets = IndexLambdaDeployTargets(records)
	return nil
}

func (h Handler) sourceNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	key, ok := readiness.KeyFromScope(intent.ScopeID, intent.GenerationID, intent.EntityKeys, readiness.KeyspaceCloudResourceUID)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, readiness.PhaseCanonicalNodesCommitted)
	return found && ready
}

type decisionTally struct {
	admitted         int
	ambiguous        int
	unresolved       int
	rejectedNegative int
}

func tallyDecisions(decisions []Decision) decisionTally {
	var t decisionTally
	for _, d := range decisions {
		switch d.Outcome {
		case OutcomeAdmitted:
			t.admitted++
		case OutcomeAmbiguous:
			t.ambiguous++
		case OutcomeUnresolved:
			t.unresolved++
		case OutcomeRejectedNegative:
			t.rejectedNegative++
		case OutcomeEvaluated, OutcomeEndpointMissing, OutcomeRetracted:
			// Pipeline-level outcomes are recorded directly by Handle, not per-decision.
		}
	}
	return t
}

func (h Handler) recordMetrics(
	ctx context.Context,
	decisions []Decision,
	writeResult DerivedOwnershipWriteResult,
	deletedCount int,
) {
	if h.Instruments == nil || h.Instruments.CloudResourceOwnershipLinks == nil {
		return
	}
	counter := h.Instruments.CloudResourceOwnershipLinks
	add := func(resourceType string, outcome OwnershipOutcome, mode string, n int64) {
		if n <= 0 {
			return
		}
		counter.Add(ctx, n, metric.WithAttributes(
			telemetry.AttrResourceType(resourceType),
			telemetry.AttrOutcome(string(outcome)),
			telemetry.AttrResolutionMode(mode),
		))
	}

	for _, d := range decisions {
		add(d.Resource.ResourceType, OutcomeEvaluated, "none", 1)
		switch d.Outcome {
		case OutcomeAmbiguous:
			add(d.Resource.ResourceType, OutcomeAmbiguous, "none", 1)
		case OutcomeUnresolved:
			add(d.Resource.ResourceType, OutcomeUnresolved, "none", 1)
		case OutcomeRejectedNegative:
			add(d.Resource.ResourceType, OutcomeRejectedNegative, "none", 1)
		case OutcomeAdmitted, OutcomeEvaluated, OutcomeEndpointMissing, OutcomeRetracted:
			// Written and endpoint_missing counts are emitted from exact
			// EdgeWriter per-(resource_type, match_basis) results below.
		}
	}
	for _, key := range sortedMetricKeys(writeResult.AdmittedByKey) {
		add(key.ResourceType, OutcomeAdmitted, key.MatchBasis, int64(writeResult.AdmittedByKey[key]))
	}
	for _, key := range sortedMetricKeys(writeResult.MissingByKey) {
		add(key.ResourceType, OutcomeEndpointMissing, key.MatchBasis, int64(writeResult.MissingByKey[key]))
	}
	if deletedCount > 0 {
		add("all", OutcomeRetracted, "none", int64(deletedCount))
	}
}

func sortedMetricKeys(m map[EdgeMetricKey]int) []EdgeMetricKey {
	if len(m) == 0 {
		return nil
	}
	keys := make([]EdgeMetricKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].ResourceType != keys[j].ResourceType {
			return keys[i].ResourceType < keys[j].ResourceType
		}
		return keys[i].MatchBasis < keys[j].MatchBasis
	})
	return keys
}

type cloudResourceOwnershipNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e cloudResourceOwnershipNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"canonical cloud resource nodes not committed for cloud resource ownership scope %s generation %s",
		e.scopeID,
		e.generationID,
	)
}

func (cloudResourceOwnershipNodesNotReadyError) Retryable() bool { return true }

func (cloudResourceOwnershipNodesNotReadyError) FailureClass() string {
	return CloudResourceOwnershipNodesNotReadyFailureClass
}
