// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/multicloud"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// MaterializationDomainDefinition returns the additive definition for the
// provider-neutral runtime drift publication path (issues #1997, #1998,
// #5759). The domain consumes admitted multi_cloud_runtime_drift candidates
// keyed on canonical cloud_resource_uid and writes durable reducer facts for
// GCP and Azure through the same drift vocabulary AWS uses; AWS itself stays
// exclusively DomainAWSCloudRuntimeDrift's (excludeAWSOwnedRows drops any
// AWS-provider row the shared evidence loader also resolves). Like the AWS
// drift domain it deliberately does not declare graph writes until the drift
// node and query surface shape are frozen in the active ADR.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainMultiCloudRuntimeDrift,
		Summary: "publish admitted multi-cloud runtime orphan, unmanaged, ambiguous, and unknown drift findings as canonical reducer facts",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
			CounterEmit:    true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "multi_cloud_runtime_drift",
			SourceLayers: []truth.Layer{
				truth.LayerSourceDeclaration,
				truth.LayerAppliedDeclaration,
				truth.LayerObservedResource,
			},
		},
	}
}

// MultiCloudRuntimeDriftEvidenceLoader supplies the joined provider-neutral
// cloud, Terraform-state, and Terraform-config rows classified by the
// multi_cloud_runtime_drift rule pack. Rows are keyed on canonical
// cloud_resource_uid so AWS, GCP, and Azure share one join.
type MultiCloudRuntimeDriftEvidenceLoader interface {
	// LoadMultiCloudRuntimeDriftEvidence returns one row per canonical identity
	// in the runtime scope. Implementations must keep the join bounded to the
	// supplied scope generation and active IaC/state facts for matching
	// identities, and must not fabricate canonical uids for unresolved rows.
	LoadMultiCloudRuntimeDriftEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]multicloud.Row, error)
}

// MultiCloudRuntimeDriftFindingWriter publishes admitted provider-neutral runtime
// drift candidates into the durable canonical truth surface.
type MultiCloudRuntimeDriftFindingWriter interface {
	// WriteMultiCloudRuntimeDriftFindings persists the admitted candidates. The
	// writer must be idempotent by candidate identity so reducer retries and
	// replays do not duplicate findings.
	WriteMultiCloudRuntimeDriftFindings(
		ctx context.Context,
		write MultiCloudRuntimeDriftWrite,
	) (MultiCloudRuntimeDriftWriteResult, error)
}

// MultiCloudRuntimeDriftWrite is the durable publication request for one
// multi-cloud runtime drift reducer intent.
type MultiCloudRuntimeDriftWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Candidates   []model.Candidate
	Summary      multicloud.Summary
}

// MultiCloudRuntimeDriftWriteResult summarizes durable multi-cloud runtime drift
// publication.
type MultiCloudRuntimeDriftWriteResult struct {
	CanonicalIDs    []string
	CanonicalWrites int
	EvidenceSummary string
}

// MultiCloudRuntimeDriftHandler evaluates provider-neutral runtime drift evidence
// and publishes admitted orphan/unmanaged/ambiguous/unknown findings as durable
// reducer facts. It mirrors AWSCloudRuntimeDriftHandler but joins on canonical
// cloud_resource_uid so providers share one drift path.
type MultiCloudRuntimeDriftHandler struct {
	EvidenceLoader MultiCloudRuntimeDriftEvidenceLoader
	Writer         MultiCloudRuntimeDriftFindingWriter
	Instruments    *telemetry.Instruments
	Logger         *slog.Logger
	// Now supplies the batch-duration clock for the per-batch INFO summary.
	// Left nil it falls back to the process clock; tests inject a
	// deterministic one. It never touches finding identity or write ordering.
	Now func() time.Time
}

// Handle executes one multi-cloud runtime drift publication intent.
func (h MultiCloudRuntimeDriftHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainMultiCloudRuntimeDrift {
		return reducercontract.Result{}, fmt.Errorf(
			"multi_cloud_runtime_drift handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.EvidenceLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("multi cloud runtime drift evidence loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("multi cloud runtime drift writer is required")
	}

	batchStart := factwrite.Now(h.Now)
	rows, err := h.EvidenceLoader.LoadMultiCloudRuntimeDriftEvidence(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load multi cloud runtime drift evidence: %w", err)
	}
	rows = excludeAWSOwnedRows(rows)

	candidates := multicloud.BuildCandidates(rows, intent.ScopeID)
	pack := rules.MultiCloudRuntimeDriftRulePack()
	evaluation, err := engine.Evaluate(pack, candidates)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("evaluate multi cloud runtime drift rule pack: %w", err)
	}

	admitted := admittedMultiCloudRuntimeDriftCandidates(evaluation)
	ambiguousAbstained := countAmbiguousMultiCloudRuntimeDriftCandidates(evaluation)
	if ambiguousAbstained > 0 && h.Logger != nil {
		h.Logger.LogAttrs(ctx, slog.LevelWarn, "multi cloud runtime drift candidates abstained as ambiguous",
			log.Domain(string(intent.Domain)),
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.String("drift.pack", rules.MultiCloudRuntimeDriftPackName),
			slog.Int("ambiguous_abstained", ambiguousAbstained),
		)
	}
	summary := summarizeMultiCloudRuntimeDriftCandidates(admitted)

	writeResult, err := h.Writer.WriteMultiCloudRuntimeDriftFindings(ctx, MultiCloudRuntimeDriftWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Candidates:   admitted,
		Summary:      summary,
	})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write multi cloud runtime drift findings: %w", err)
	}

	multicloud.RecordEvaluation(ctx, h.Instruments, evaluation)
	h.logAdmittedBatch(ctx, intent, len(candidates), admitted, summary, writeResult.CanonicalWrites, factwrite.Now(h.Now).Sub(batchStart))

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   intent.Domain,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: multiCloudRuntimeDriftSummary(
			len(candidates),
			summary,
			writeResult.CanonicalWrites,
		),
		CanonicalWrites: writeResult.CanonicalWrites,
	}, nil
}

// excludeAWSOwnedRows drops AWS-provider rows before multi-cloud candidate
// construction (issue #5759 provider partitioning). DomainAWSCloudRuntimeDrift
// already publishes AWS runtime-drift findings end-to-end
// (reducer_aws_cloud_runtime_drift_finding); DomainMultiCloudRuntimeDrift owns
// GCP and Azure. PostgresMultiCloudRuntimeDriftEvidenceLoader's SQL
// deliberately joins all three providers' inventory facts into one
// cloud_resource_uid keyspace (see multiCloudSourceFactProvider in
// go/internal/storage/postgres/cloud/drift/multi_cloud_runtime_evidence.go) so AWS,
// GCP, and Azure state/config resolution share one implementation -- not
// because multi-cloud should ALSO publish an AWS finding. Without this filter,
// a scope that carries both AWS and GCP/Azure facts (which enqueues this
// domain for its GCP/Azure coverage; see
// projector/cloud/runtime.BuildReducerIntent)
// would silently republish every AWS orphaned/unmanaged/ambiguous/unknown
// finding a second time under reducer_multi_cloud_runtime_drift_finding,
// duplicating what list_aws_runtime_drift_findings already reports for the
// same resource.
func excludeAWSOwnedRows(rows []multicloud.Row) []multicloud.Row {
	if len(rows) == 0 {
		return rows
	}
	out := make([]multicloud.Row, 0, len(rows))
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.Provider), cloudinventory.ProviderAWS) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func countAmbiguousMultiCloudRuntimeDriftCandidates(evaluation engine.Evaluation) int {
	n := 0
	for _, result := range evaluation.Results {
		if result.Candidate.State == model.CandidateStateAmbiguous {
			n++
		}
	}
	return n
}

func admittedMultiCloudRuntimeDriftCandidates(evaluation engine.Evaluation) []model.Candidate {
	out := make([]model.Candidate, 0, len(evaluation.Results))
	for _, result := range evaluation.Results {
		if result.Candidate.State == model.CandidateStateAdmitted {
			out = append(out, result.Candidate)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CorrelationKey != out[j].CorrelationKey {
			return out[i].CorrelationKey < out[j].CorrelationKey
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func multiCloudRuntimeDriftSummary(
	evaluated int,
	summary multicloud.Summary,
	canonicalWrites int,
) string {
	return fmt.Sprintf(
		"multi cloud runtime drift evaluated=%d orphaned=%d unmanaged=%d ambiguous=%d unknown=%d "+
			"image_version_drift=%d value_comparison_inconclusive=%d canonical_writes=%d",
		evaluated,
		summary.OrphanedResources,
		summary.UnmanagedResources,
		summary.AmbiguousResources,
		summary.UnknownResources,
		summary.ImageVersionDriftResources,
		summary.ValueComparisonInconclusiveResources,
		canonicalWrites,
	)
}

func summarizeMultiCloudRuntimeDriftCandidates(candidates []model.Candidate) multicloud.Summary {
	var summary multicloud.Summary
	for _, candidate := range candidates {
		switch cloudruntime.FindingKind(multicloud.FindingKindFromCandidate(candidate)) {
		case cloudruntime.FindingKindOrphanedCloudResource:
			summary.OrphanedResources++
		case cloudruntime.FindingKindUnmanagedCloudResource:
			summary.UnmanagedResources++
		case cloudruntime.FindingKindAmbiguousCloudResource:
			summary.AmbiguousResources++
		case cloudruntime.FindingKindUnknownCloudResource:
			summary.UnknownResources++
		case cloudruntime.FindingKindImageVersionDrift:
			summary.ImageVersionDriftResources++
		case cloudruntime.FindingKindValueComparisonInconclusive:
			summary.ValueComparisonInconclusiveResources++
		}
	}
	return summary
}

// logAdmittedBatch writes one DEBUG line per admitted finding and a single
// INFO batch summary. The per-finding line used to be INFO, and at production
// volume it rotated the engine startup evidence out of the retained container
// log within minutes (#7989). Admitted-finding volume stays visible without
// log lines through eshu_dp_correlation_rule_matches_total and the
// orphan/unmanaged counters RecordEvaluation already emits.
func (h MultiCloudRuntimeDriftHandler) logAdmittedBatch(
	ctx context.Context,
	intent reducercontract.Intent,
	evaluated int,
	candidates []model.Candidate,
	summary multicloud.Summary,
	canonicalWrites int,
	duration time.Duration,
) {
	if h.Logger == nil {
		return
	}
	for _, candidate := range candidates {
		attrs := []slog.Attr{
			log.Domain(string(intent.Domain)),
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.String("drift.pack", rules.MultiCloudRuntimeDriftPackName),
			slog.String("drift.kind", multicloud.FindingKindFromCandidate(candidate)),
			slog.String("drift.provider", multicloud.ProviderFromCandidate(candidate)),
		}
		attrs = append(attrs, telemetry.SafeResourceLogAttrs(candidate.CorrelationKey)...)
		h.Logger.LogAttrs(ctx, slog.LevelDebug, "multi cloud runtime drift finding admitted", attrs...)
	}
	h.Logger.LogAttrs(ctx, slog.LevelInfo, "multi cloud runtime drift batch admitted",
		log.Domain(string(intent.Domain)),
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("drift.pack", rules.MultiCloudRuntimeDriftPackName),
		slog.Int("evaluated", evaluated),
		slog.Int("admitted", len(candidates)),
		slog.Int("canonical_writes", canonicalWrites),
		slog.Duration("duration", duration),
		slog.Int("orphaned", summary.OrphanedResources),
		slog.Int("unmanaged", summary.UnmanagedResources),
		slog.Int("ambiguous", summary.AmbiguousResources),
		slog.Int("unknown", summary.UnknownResources),
		slog.Int("image_version_drift", summary.ImageVersionDriftResources),
		slog.Int("value_comparison_inconclusive", summary.ValueComparisonInconclusiveResources),
	)
}

func multiCloudRuntimeFindingKind(candidate model.Candidate) string {
	return strings.TrimSpace(multicloud.FindingKindFromCandidate(candidate))
}
