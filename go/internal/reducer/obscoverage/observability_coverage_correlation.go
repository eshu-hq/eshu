// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ObservabilityCoverageCorrelationOutcome names the reducer decision for one
// observability coverage candidate. The issue #391 outcomes mirror
// ServiceCatalogCorrelationOutcome (#390), and the Grafana-stack extension adds
// class-aware drift and permission-hidden states without promoting provider
// metadata into graph truth.
type ObservabilityCoverageCorrelationOutcome string

const (
	// ObservabilityCoverageExact means an observability object resolved to a
	// CloudResource target by a stable identity (ARN or bare resource id), so the
	// coverage is canonical truth, not provenance.
	ObservabilityCoverageExact ObservabilityCoverageCorrelationOutcome = "exact"
	// ObservabilityCoverageDerived means coverage is real but inferred through
	// deterministic normalization or a name-only anchor (such as an X-Ray service
	// name) rather than an exact resource identity.
	ObservabilityCoverageDerived ObservabilityCoverageCorrelationOutcome = "derived"
	// ObservabilityCoverageAmbiguous means an observability object's target
	// identity matched multiple active CloudResource nodes; no single target is
	// picked and candidates are recorded.
	ObservabilityCoverageAmbiguous ObservabilityCoverageCorrelationOutcome = "ambiguous"
	// ObservabilityCoverageUnresolved means the observability object is valid but
	// its target is not present as a CloudResource in this generation, or a
	// monitored resource has no resolving observability object (the coverage gap).
	ObservabilityCoverageUnresolved ObservabilityCoverageCorrelationOutcome = "unresolved"
	// ObservabilityCoverageStale means the observability object resolved only to a
	// tombstoned resource fact (a lingering alarm over a deleted resource — a real
	// drift signal).
	ObservabilityCoverageStale ObservabilityCoverageCorrelationOutcome = "stale"
	// ObservabilityCoverageRejected means the signal is too weak or unsafe to
	// promote, such as a metric-name-only alarm with no resolvable resource
	// dimension. Rejected decisions are suppressed, never promoted to covered.
	ObservabilityCoverageRejected ObservabilityCoverageCorrelationOutcome = "rejected"
	// ObservabilityCoverageDrifted means declared, applied, and observed
	// metadata disagree or a live provider source reports a manual resource.
	ObservabilityCoverageDrifted ObservabilityCoverageCorrelationOutcome = "drifted"
	// ObservabilityCoveragePermissionHidden means evidence exists but the source
	// reports that credentials or RBAC prevented reading the backing object.
	ObservabilityCoveragePermissionHidden ObservabilityCoverageCorrelationOutcome = "permission_hidden"
)

// ObservabilityCoverageCorrelationDecision records one bounded observability
// coverage decision: either a coverage edge candidate (observability object →
// monitored target) or a gap finding keyed on an uncovered target. Fields carry
// IDs and classifications only; no metric values or dashboard body JSON are ever
// ingested, so the "no health assertions from telemetry values" contract holds
// structurally.
type ObservabilityCoverageCorrelationDecision struct {
	Provider               string
	CoverageSignal         string
	ObservabilityObjectRef string
	ObservabilityUID       string
	TargetUID              string
	TargetServiceRef       string
	Outcome                ObservabilityCoverageCorrelationOutcome
	Reason                 string
	CoverageStatus         string
	ProvenanceOnly         bool
	ResolutionMode         string
	SourceClass            string
	SourceClasses          []string
	SourceKind             string
	SourceKinds            []string
	SourceOutcome          string
	SourceOutcomes         []string
	ResourceClass          string
	FreshnessState         string
	CandidateTargetUIDs    []string
	EvidenceFactIDs        []string
}

// ObservabilityCoverageCorrelationWrite carries decisions for durable
// publication for one scope generation.
type ObservabilityCoverageCorrelationWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Decisions    []ObservabilityCoverageCorrelationDecision
}

// ObservabilityCoverageCorrelationWriteResult summarizes durable coverage writes.
type ObservabilityCoverageCorrelationWriteResult struct {
	FactsWritten    int
	EvidenceSummary string
}

// ObservabilityCoverageCorrelationWriter persists reducer-owned observability
// coverage correlations. Implementations MUST be idempotent by the decision's
// stable identity so reducer retries and duplicate facts converge on one fact.
type ObservabilityCoverageCorrelationWriter interface {
	WriteObservabilityCoverageCorrelations(context.Context, ObservabilityCoverageCorrelationWrite) (ObservabilityCoverageCorrelationWriteResult, error)
}

// ObservabilityAssetsProjector projects one scope generation's observability.*
// facts into observability_assets_current (#12235) and answers the #12436
// zero-refresh probe (does the scope own any row, and is the generation
// still active?). *obsassets.Projector implements it.
type ObservabilityAssetsProjector interface {
	Project(ctx context.Context, req obsassets.Request) (obsassets.Result, error)
	ProbeScope(ctx context.Context, scopeID, generationID string) (obsassets.ScopeProbe, error)
}

// ObservabilityCoverageCorrelationHandler correlates which monitored
// CloudResource nodes or observability metadata sources have coverage evidence
// versus which are uncovered, emitting durable provenance-only reducer facts. It
// writes no COVERS graph edges; the separate materialization domain projects
// exact AWS COVERS edges after canonical node readiness. When TopologyWriter
// is wired it additionally materializes the #12236 observability topology
// (GrafanaDashboard, AlertRule, LokiLogStream, TempoService, and
// ObservabilitySource nodes plus their exact cross-domain bridges), which
// rides this handler because its intent triggers on observability.* facts
// and is not gated on the AWS canonical-nodes phase.
type ObservabilityCoverageCorrelationHandler struct {
	FactLoader      factload.FactLoader
	Writer          ObservabilityCoverageCorrelationWriter
	AssetsProjector ObservabilityAssetsProjector
	// TopologyWriter, when non-nil, materializes the #12236 Neo4j
	// observability topology for the generation. Nil keeps the handler
	// graph-free, matching pre-#12236 wiring.
	TopologyWriter ObservabilityTopologyWriter
	// CrossScopeTargets loads matching target aws_resource facts from active
	// sibling AWS scopes sharing the same (account_id, region) so alarm
	// dimension keys resolve across service slices (#12977). Nil keeps
	// resolution within intent.ScopeID.
	CrossScopeTargets cloudjoin.SiblingTargetLoader
	Instruments       *telemetry.Instruments
}

// Handle executes one observability coverage correlation reducer intent. It
// loads the scope generation's AWS and observability source facts, builds a
// bounded in-memory coverage index, classifies each observability object or
// metadata identity into a bounded outcome plus gap findings for uncovered
// targets, and writes durable provenance-only facts.
func (h ObservabilityCoverageCorrelationHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainObservabilityCoverageCorrelation {
		return reducercontract.Result{}, fmt.Errorf("observability_coverage_correlation handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("observability coverage correlation fact loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("observability coverage correlation writer is required")
	}
	result, done, priorRows, err := h.zeroRefreshGate(ctx, intent)
	if err != nil || done {
		return result, err
	}

	// The repository kind rides along only so a git delta generation (which
	// carries declared observability facts for changed files only) is
	// detectable below; the coverage builders ignore it.
	loadKinds := append(observabilityCoverageCorrelationFactKinds(), factload.FactKindRepository)
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, loadKinds)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load observability coverage correlation facts: %w", err)
	}

	// Sibling-service targets join the classifier as target-only candidates via
	// the separate siblings argument: the assets read-model projection and the
	// topology writer below keep reading the scope-local envelopes, so
	// cross-scope facts never leak into this scope's read model or topology.
	siblings, err := loadCrossScopeTargetResources(ctx, h.CrossScopeTargets, intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}

	decisions, quarantined, err := BuildObservabilityCoverageDecisionsWithSiblings(envelopes, siblings)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// partitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	zeroRefresh := h.isZeroRefresh(intent)
	projectionQuarantined, superseded, err := h.projectReadModelAndGraph(ctx, intent, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if superseded {
		if zeroRefresh {
			h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeSuperseded, priorRows)
		}
		return h.supersededResult(intent, "observability coverage: generation superseded at the fenced read-model write; no graph or coverage write"), nil
	}
	quarantined = factdecode.DedupeQuarantined(quarantined, projectionQuarantined)
	// Per-fact isolation: a malformed aws_resource/aws_relationship fact (a
	// missing required identity field) is quarantined as a visible input_invalid
	// dead-letter — counter + structured error log — while coverage still
	// classifies from every valid fact.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainObservabilityCoverageCorrelation, intent.ScopeID, intent.GenerationID, quarantined)
	counts := observabilityCoverageCounts(decisions)
	writeResult, err := h.Writer.WriteObservabilityCoverageCorrelations(ctx, ObservabilityCoverageCorrelationWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Decisions:    decisions,
	})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write observability coverage correlations: %w", err)
	}
	h.emitCounters(ctx, decisions)
	if zeroRefresh {
		// The fenced read-model prune, the topology retract, and the
		// coverage write all landed; count refreshed exactly once.
		h.recordZeroRefresh(ctx, intent, telemetry.ReadModelZeroRefreshOutcomeRefreshed, priorRows)
	}

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainObservabilityCoverageCorrelation,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: observabilityCoverageSummary(len(decisions), counts, writeResult.FactsWritten),
		CanonicalWrites: writeResult.FactsWritten,
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// emitCounters records the ObservabilityCoverageCorrelations counter dimensioned
// by domain, outcome, and coverage_signal so an operator can answer which
// bounded signal class is losing coverage at 3 AM.
func (h ObservabilityCoverageCorrelationHandler) emitCounters(
	ctx context.Context,
	decisions []ObservabilityCoverageCorrelationDecision,
) {
	if h.Instruments == nil || h.Instruments.ObservabilityCoverageCorrelations == nil {
		return
	}
	type signalOutcome struct {
		signal  string
		outcome ObservabilityCoverageCorrelationOutcome
	}
	counts := make(map[signalOutcome]int, len(decisions))
	for _, decision := range decisions {
		counts[signalOutcome{decision.CoverageSignal, decision.Outcome}]++
	}
	for key, count := range counts {
		h.Instruments.ObservabilityCoverageCorrelations.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainObservabilityCoverageCorrelation)),
			telemetry.AttrOutcome(string(key.outcome)),
			telemetry.AttrCoverageSignal(key.signal),
		))
	}
}

// BuildObservabilityCoverageDecisionsWithSiblings classifies observability
// coverage over scope-local envelopes plus sibling-service targets replayed
// from other scopes in the same (account_id, region) (#12977), without
// fabricating a covered edge from name coincidence or a metric-name-only
// signal. Siblings enter the index strictly as target-only candidates (never
// as observability objects, never as gap candidates, never as quarantine
// entries); see buildObservabilityCoverageIndexWithSiblings. A nil siblings
// slice is the single-scope classification. It is a pure function over fact
// envelopes (no I/O) so the outcome contract is table-test friendly. An
// aws_resource or aws_relationship fact missing a required identity field is
// skipped and returned in the []factdecode.QuarantinedFact slice (a per-fact
// input_invalid dead-letter) so the caller records it visibly while still
// classifying coverage from every valid fact, rather than aborting the whole
// intent or classifying against an empty-string node identity.
func BuildObservabilityCoverageDecisionsWithSiblings(
	local []facts.Envelope,
	siblings []facts.Envelope,
) ([]ObservabilityCoverageCorrelationDecision, []factdecode.QuarantinedFact, error) {
	index, quarantined, err := buildObservabilityCoverageIndexWithSiblings(local, siblings)
	if err != nil {
		return nil, nil, err
	}
	decisions := classifyObservabilityCoverage(index)
	metadataDecisions, metadataQuarantined, err := classifyObservabilityMetadataEvidence(local)
	if err != nil {
		return nil, nil, err
	}
	decisions = append(decisions, metadataDecisions...)
	quarantined = append(quarantined, metadataQuarantined...)
	sortObservabilityCoverageDecisions(decisions)
	return decisions, quarantined, nil
}

// observabilityDeltaGeneration reports whether any repository fact in the
// generation is flagged delta_generation by the git collector. Collector
// scopes (Grafana/Mimir/Loki/Tempo API snapshots) carry no repository fact
// and are always complete; git-declared scopes are complete only on a full
// snapshot.
func observabilityDeltaGeneration(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.FactKind == factload.FactKindRepository && payloadcore.DeltaPayloadBool(env.Payload, "delta_generation") {
			return true
		}
	}
	return false
}

func observabilityCoverageCorrelationFactKinds() []string {
	return []string{
		cloud.AWSResourceFactKind,
		cloud.AWSRelationshipFactKind,
		facts.ObservabilitySourceInstanceFactKind,
		facts.ObservabilityDeclaredFolderFactKind,
		facts.ObservabilityDeclaredDashboardFactKind,
		facts.ObservabilityDeclaredDatasourceFactKind,
		facts.ObservabilityDeclaredAlertRuleFactKind,
		facts.ObservabilityDeclaredScrapeConfigFactKind,
		facts.ObservabilityDeclaredMetricRuleFactKind,
		facts.ObservabilityDeclaredMetricRouteFactKind,
		facts.ObservabilityDeclaredLogRouteFactKind,
		facts.ObservabilityDeclaredTraceRouteFactKind,
		facts.ObservabilityAppliedResourceFactKind,
		facts.ObservabilityAppliedSyncStateFactKind,
		facts.ObservabilityObservedDashboardFactKind,
		facts.ObservabilityObservedTargetFactKind,
		facts.ObservabilityObservedRuleFactKind,
		facts.ObservabilityObservedLogSignalFactKind,
		facts.ObservabilityObservedTraceSignalFactKind,
		facts.ObservabilityCoverageWarningFactKind,
		facts.ObservabilityContactPointFactKind,
		facts.ObservabilityActiveAlertFactKind,
		facts.ObservabilityServiceGraphEdgeFactKind,
	}
}

func observabilityCoverageOutcomes() []ObservabilityCoverageCorrelationOutcome {
	return []ObservabilityCoverageCorrelationOutcome{
		ObservabilityCoverageExact,
		ObservabilityCoverageDerived,
		ObservabilityCoverageAmbiguous,
		ObservabilityCoverageUnresolved,
		ObservabilityCoverageStale,
		ObservabilityCoverageRejected,
		ObservabilityCoverageDrifted,
		ObservabilityCoveragePermissionHidden,
	}
}

func observabilityCoverageCounts(
	decisions []ObservabilityCoverageCorrelationDecision,
) map[ObservabilityCoverageCorrelationOutcome]int {
	counts := make(map[ObservabilityCoverageCorrelationOutcome]int, len(observabilityCoverageOutcomes()))
	for _, decision := range decisions {
		counts[decision.Outcome]++
	}
	return counts
}

func observabilityCoverageSummary(
	evaluated int,
	counts map[ObservabilityCoverageCorrelationOutcome]int,
	factsWritten int,
) string {
	return fmt.Sprintf(
		"observability coverage correlation evaluated=%d exact=%d derived=%d ambiguous=%d unresolved=%d stale=%d rejected=%d drifted=%d permission_hidden=%d facts_written=%d",
		evaluated,
		counts[ObservabilityCoverageExact],
		counts[ObservabilityCoverageDerived],
		counts[ObservabilityCoverageAmbiguous],
		counts[ObservabilityCoverageUnresolved],
		counts[ObservabilityCoverageStale],
		counts[ObservabilityCoverageRejected],
		counts[ObservabilityCoverageDrifted],
		counts[ObservabilityCoveragePermissionHidden],
		factsWritten,
	)
}
