// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package status projects raw Go data-plane runtime counts into an
// operator-facing status report.
package status

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
)

const (
	healthHealthy     = "healthy"
	healthProgressing = "progressing"
	healthDegraded    = "degraded"
	healthStalled     = "stalled"
)

// StageStatusCount captures one stage/status bucket from the work queue.
type StageStatusCount struct {
	Stage  string
	Status string
	Count  int
}

// ScopeActivitySnapshot captures the incremental-refresh operator counters
// that distinguish active scopes from scopes with a newer pending generation.
type ScopeActivitySnapshot struct {
	Active    int
	Changed   int
	Unchanged int
}

// QueueSnapshot captures aggregate queue pressure and progress signals.
type QueueSnapshot struct {
	Total                                 int
	Outstanding                           int
	Pending                               int
	InFlight                              int
	Retrying                              int
	Succeeded                             int
	Failed                                int
	DeadLetter                            int
	ProvenanceEdgeIdentityUpgradeApplied  bool
	ProvenanceEdgeIdentityUpgradeRequired int
	OldestOutstandingAge                  time.Duration
	OverdueClaims                         int
}

// DomainBacklog captures backlog depth for one reducer or projection domain.
type DomainBacklog struct {
	Domain      string
	Outstanding int
	InFlight    int
	Retrying    int
	Failed      int
	DeadLetter  int
	OldestAge   time.Duration
}

// LoadReport reads one snapshot through the shared reader contract and
// projects it into an operator-facing report.
func LoadReport(ctx context.Context, reader Reader, asOf time.Time, opts Options) (Report, error) {
	if reader == nil {
		return Report{}, fmt.Errorf("status reader is required")
	}

	raw, err := reader.ReadStatusSnapshot(ctx, asOf.UTC())
	if err != nil {
		return Report{}, fmt.Errorf("read status snapshot: %w", err)
	}

	return BuildReport(raw, opts), nil
}

// LoadReportWithSelection reads one snapshot limited to selection and
// projects it into an operator-facing report. Sections the selection omits
// stay at their zero value, so callers must render only the sections they
// requested.
func LoadReportWithSelection(
	ctx context.Context,
	reader Reader,
	asOf time.Time,
	opts Options,
	selection SnapshotSelection,
) (Report, error) {
	if reader == nil {
		return Report{}, fmt.Errorf("status reader is required")
	}

	raw, err := reader.ReadStatusSnapshotFiltered(ctx, asOf.UTC(), selection)
	if err != nil {
		return Report{}, fmt.Errorf("read status snapshot: %w", err)
	}

	return BuildReport(raw, opts), nil
}

// LoadSemanticExtractionStatus reads only the semantic section. It never
// projects a partial RawSnapshot as a full operator health report.
func LoadSemanticExtractionStatus(ctx context.Context, reader Reader, asOf time.Time) (semantic.ExtractionStatus, error) {
	if reader == nil {
		return semantic.ExtractionStatus{}, fmt.Errorf("status reader is required")
	}
	raw, err := reader.ReadStatusSnapshotFiltered(ctx, asOf.UTC(), SemanticOnlySnapshotSelection())
	if err != nil {
		return semantic.ExtractionStatus{}, fmt.Errorf("read status snapshot: %w", err)
	}
	return semantic.NormalizeExtractionStatus(raw.SemanticExtraction), nil
}

// BuildReport projects one raw substrate snapshot into an operator-facing
// report.
func BuildReport(raw RawSnapshot, opts Options) Report {
	if opts.StallAfter <= 0 {
		opts.StallAfter = DefaultOptions().StallAfter
	}
	if opts.DomainLimit <= 0 {
		opts.DomainLimit = DefaultOptions().DomainLimit
	}

	scopeTotals := shared.CountMap(raw.ScopeCounts)
	generationTotals := shared.CountMap(raw.GenerationCounts)
	scopeActivity := raw.ScopeActivity
	if scopeActivity == (ScopeActivitySnapshot{}) {
		scopeActivity = deriveScopeActivity(scopeTotals, generationTotals)
	} else if scopeActivity.Unchanged == 0 {
		scopeActivity.Unchanged = scopeUnchangedCount(scopeActivity.Active, scopeActivity.Changed)
	}
	generationHistory := raw.GenerationHistory
	if generationHistoryIsZero(generationHistory) {
		generationHistory = deriveGenerationHistory(generationTotals)
	}
	stageSummaries := summarizeStages(raw.StageCounts)
	queueSnapshot := normalizeQueueSnapshot(raw.Queue)
	domainBacklogs, domainBacklogsTruncated := topDomainBacklogs(normalizeDomainBacklogs(raw.DomainBacklogs), opts.DomainLimit)
	producerActivity := normalizeProducerActivitySnapshot(raw.ProducerActivity)
	coordinator := cloneCoordinatorSnapshot(raw.Coordinator)
	flowSummaries := buildFlowSummaries(scopeTotals, generationTotals, stageSummaries, queueSnapshot, domainBacklogs)

	return Report{
		AsOf:                           raw.AsOf,
		Health:                         evaluateHealth(queueSnapshot, generationTotals, domainBacklogs, producerActivity, coordinator, raw.CollectorGenerationDeadLetters, raw.SupplyChainStuckPartials, raw.AsOf, opts),
		FlowSummaries:                  flowSummaries,
		Queue:                          queueSnapshot,
		RetryPolicies:                  cloneRetryPolicies(raw.RetryPolicies),
		ScopeActivity:                  scopeActivity,
		GenerationHistory:              generationHistory,
		GenerationTransitions:          generation.CloneTransitions(raw.GenerationTransitions),
		ScopeTotals:                    scopeTotals,
		GenerationTotals:               generationTotals,
		RepositorySelection:            cloneRepositorySelectionCounts(raw.RepositorySelection),
		StageSummaries:                 stageSummaries,
		DomainBacklogs:                 domainBacklogs,
		DomainBacklogsTruncated:        domainBacklogsTruncated,
		DomainBacklogsLimit:            opts.DomainLimit,
		QueueBlockages:                 queue.CloneBlockages(raw.QueueBlockages),
		LatestQueueFailure:             queue.CloneFailure(raw.LatestQueueFailure),
		Coordinator:                    coordinator,
		RegistryCollectors:             cloneRegistryCollectorSnapshots(raw.RegistryCollectors),
		AWSCloudScans:                  cloud.CloneAWSScanStatuses(raw.AWSCloudScans),
		AWSFreshness:                   cloud.CloneAWSFreshnessSnapshot(raw.AWSFreshness),
		InfraInventory:                 cloneInfraInventorySnapshot(raw.InfraInventory),
		VulnerabilitySources:           collector.CloneVulnerabilitySourceStates(raw.VulnerabilitySources),
		SemanticExtraction:             semantic.NormalizeExtractionStatus(raw.SemanticExtraction),
		AnswerNarration:                normalizeAnswerNarrationStatus(raw.AnswerNarration),
		ActiveWorkSource:               raw.ActiveWorkSource,
		TerraformStateSource:           raw.TerraformStateSource,
		CoordinatorSource:              raw.CoordinatorSource,
		CollectorGenerationDeadLetters: collector.CloneGenerationDeadLetterSnapshot(raw.CollectorGenerationDeadLetters),
		CollectorFactEvidence:          collector.CloneFactEvidence(raw.CollectorFactEvidence),
		SupplyChainStuckPartials:       cloneStuckPartialScopes(raw.SupplyChainStuckPartials),
		AWSCloudScansTruncated:         raw.AWSCloudScansTruncated,
		AWSCloudScanLimit:              raw.AWSCloudScanLimit,
		TerraformState:                 terraformStateReport(raw),
	}
}

// terraformStateReport projects the Terraform-state evidence, bounding recent
// warnings across all locators first so the sorted rows, the by-kind grouping,
// and the summary counts all derive from the same bounded set.
func terraformStateReport(raw RawSnapshot) tfstate.Report {
	warnings, truncated := tfstate.BoundRecentWarnings(raw.TerraformStateRecentWarnings)
	return tfstate.Report{
		LastSerials:             tfstate.SortSerials(raw.TerraformStateLastSerials),
		RecentWarnings:          tfstate.SortWarnings(warnings),
		RecentWarningsTruncated: truncated,
		WarningsByKind:          tfstate.GroupWarningsByKind(warnings),
		WarningSummary:          tfstate.SummarizeWarnings(warnings),
	}
}

func deriveScopeActivity(scopeTotals map[string]int, generationTotals map[string]int) ScopeActivitySnapshot {
	activeScopes := scopeTotals["active"]
	pendingGenerations := generationTotals["pending"]
	if pendingGenerations > activeScopes {
		pendingGenerations = activeScopes
	}

	return ScopeActivitySnapshot{
		Active:    activeScopes,
		Changed:   pendingGenerations,
		Unchanged: scopeUnchangedCount(activeScopes, pendingGenerations),
	}
}

// cloneRepositorySelectionCounts copies the selection aggregate section so
// later reader mutations cannot alias the report (#8454).
func cloneRepositorySelectionCounts(counts RepositorySelectionCounts) RepositorySelectionCounts {
	return RepositorySelectionCounts{
		States:          cloneCounts(counts.States),
		Classifications: cloneCounts(counts.Classifications),
	}
}

// repositorySelectionText renders the selection aggregate text line. Empty
// sections render "": the text surface omits them.
func repositorySelectionText(counts RepositorySelectionCounts) string {
	if counts.Empty() {
		return ""
	}
	return fmt.Sprintf("Repository selection: %s; classifications: %s",
		shared.FormatTotals(counts.States), shared.FormatTotals(counts.Classifications))
}

// RenderText returns a compact admin-panel-style text summary.
func RenderText(report Report) string {
	// Project the collector evidence once: the three readbacks below all
	// consume the same slice of the report.
	evidence := report.CollectorEvidence()

	lines := []string{
		fmt.Sprintf("Version: %s", buildinfo.AppVersion()),
		fmt.Sprintf("Health: %s", report.Health.State),
		fmt.Sprintf(
			"Queue: outstanding=%d in_flight=%d retrying=%d dead_letter=%d failed=%d oldest=%s overdue_claims=%d",
			report.Queue.Outstanding,
			report.Queue.InFlight,
			report.Queue.Retrying,
			report.Queue.DeadLetter,
			report.Queue.Failed,
			report.Queue.OldestOutstandingAge,
			report.Queue.OverdueClaims,
		),
		fmt.Sprintf(
			"Provenance edge identity upgrade: applied=%t required=%d",
			report.Queue.ProvenanceEdgeIdentityUpgradeApplied,
			report.Queue.ProvenanceEdgeIdentityUpgradeRequired,
		),
		fmt.Sprintf("Retry policies: %s", retryPoliciesText(report.RetryPolicies)),
		fmt.Sprintf(
			"Scope activity: %s",
			scopeActivityText(report.ScopeActivity),
		),
		fmt.Sprintf("Scope statuses: %s", shared.FormatTotals(report.ScopeTotals)),
		fmt.Sprintf("Generation history: %s", generationHistoryText(report.GenerationHistory)),
		fmt.Sprintf("Generation transitions: %s", generation.TransitionsText(report.GenerationTransitions)),
	}

	// The selection section renders only when the reader surfaced selection
	// evidence (#8454); empty sections stay out of the text surface so
	// existing goldens and narrow terminals are unaffected.
	if text := repositorySelectionText(report.RepositorySelection); text != "" {
		lines = append(lines, text)
	}

	if len(report.Health.Reasons) > 0 {
		lines = append(lines, fmt.Sprintf("Reasons: %s", strings.Join(report.Health.Reasons, "; ")))
	}
	if latestFailure := queue.FailureText(report.LatestQueueFailure); latestFailure != "" {
		lines = append(lines, fmt.Sprintf("Latest queue failure: %s", latestFailure))
	}
	lines = append(lines, queue.RenderBlockageLines(report.QueueBlockages)...)
	lines = append(lines, renderCoordinatorLines(report.Coordinator)...)
	lines = append(lines, collector.RenderRuntimeStatusLines(collector.RuntimeStatuses(evidence))...)
	lines = append(lines, collector.RenderPromotionProofLines(collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    collector.PresentCatalog(evidence),
		AsOf:       report.AsOf,
		StaleAfter: collector.DefaultPromotionStaleAfter,
	}))...)
	lines = append(lines, renderRegistryCollectorLines(report.RegistryCollectors)...)
	lines = append(lines, cloud.RenderAWSScanLines(report.AWSCloudScans)...)
	lines = append(lines, cloud.RenderAWSFreshnessLines(report.AWSFreshness)...)
	lines = append(lines, renderInfraInventoryLines(report.InfraInventory)...)
	lines = append(lines, collector.RenderVulnerabilitySourceLines(report.VulnerabilitySources)...)
	lines = append(lines, semantic.RenderExtractionLine(report.SemanticExtraction))
	lines = append(lines, collector.RenderGenerationDeadLetterLine(report.CollectorGenerationDeadLetters))
	lines = append(lines, renderStuckPartialLines(report.SupplyChainStuckPartials)...)
	if report.AWSCloudScansTruncated {
		lines = append(lines, fmt.Sprintf("AWS cloud scans truncated: limit=%d", report.AWSCloudScanLimit))
	}
	lines = append(lines, renderFlowLines(report.FlowSummaries)...)
	if len(report.StageSummaries) > 0 {
		lines = append(lines, "Stages:")
		for _, row := range report.StageSummaries {
			lines = append(
				lines,
				fmt.Sprintf(
					"  %s pending=%d claimed=%d running=%d retrying=%d succeeded=%d dead_letter=%d failed=%d",
					row.Stage,
					row.Pending,
					row.Claimed,
					row.Running,
					row.Retrying,
					row.Succeeded,
					row.DeadLetter,
					row.Failed,
				),
			)
		}
	}
	if len(report.DomainBacklogs) > 0 {
		lines = append(lines, "Domains:")
		for _, row := range report.DomainBacklogs {
			lines = append(
				lines,
				fmt.Sprintf(
					"  %s outstanding=%d in_flight=%d retrying=%d dead_letter=%d failed=%d oldest=%s",
					row.Domain,
					row.Outstanding,
					row.InFlight,
					row.Retrying,
					row.DeadLetter,
					row.Failed,
					row.OldestAge,
				),
			)
		}
	}
	if report.DomainBacklogsTruncated {
		lines = append(lines, fmt.Sprintf("Domain backlogs truncated: limit=%d", report.DomainBacklogsLimit))
	}

	return strings.Join(lines, "\n")
}

func summarizeStages(rows []StageStatusCount) []StageSummary {
	byStage := make(map[string]*StageSummary, len(rows))
	for _, row := range rows {
		stageName := strings.TrimSpace(row.Stage)
		if stageName == "" {
			continue
		}
		stageSummary, ok := byStage[stageName]
		if !ok {
			stageSummary = &StageSummary{Stage: stageName}
			byStage[stageName] = stageSummary
		}
		switch strings.TrimSpace(row.Status) {
		case "pending":
			stageSummary.Pending += row.Count
		case "claimed":
			stageSummary.Claimed += row.Count
		case "running":
			stageSummary.Running += row.Count
		case "retrying":
			stageSummary.Retrying += row.Count
		case "succeeded":
			stageSummary.Succeeded += row.Count
		case "failed":
			stageSummary.Failed += row.Count
		case "dead_letter":
			stageSummary.DeadLetter += row.Count
		}
	}

	stageNames := make([]string, 0, len(byStage))
	for stageName := range byStage {
		stageNames = append(stageNames, stageName)
	}
	sort.Strings(stageNames)

	summaries := make([]StageSummary, 0, len(stageNames))
	for _, stageName := range stageNames {
		summaries = append(summaries, *byStage[stageName])
	}

	return summaries
}

// topDomainBacklogs returns the top limit domain backlogs by outstanding
// work, and whether more non-empty domains existed than limit. Callers that
// snapshot the result into a downstream artifact MUST propagate the
// truncated bool rather than let a capped list read as complete (#4045
// review).
func topDomainBacklogs(rows []DomainBacklog, limit int) (result []DomainBacklog, truncated bool) {
	filtered := make([]DomainBacklog, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Domain) == "" {
			continue
		}
		filtered = append(filtered, row)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Outstanding != filtered[j].Outstanding {
			return filtered[i].Outstanding > filtered[j].Outstanding
		}
		if filtered[i].OldestAge != filtered[j].OldestAge {
			return filtered[i].OldestAge > filtered[j].OldestAge
		}
		return filtered[i].Domain < filtered[j].Domain
	})
	if len(filtered) > limit {
		return filtered[:limit], true
	}

	return filtered, false
}

func cloneCounts(values map[string]int) map[string]int {
	if len(values) == 0 {
		return map[string]int{}
	}
	cloned := make(map[string]int, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

// CollectorEvidence projects the report down to the slice the collector
// readbacks consume. It lives on Report because the leaf must not name it:
// the root aggregates every family into Report, so a leaf taking one would be
// an import cycle. Callers pass the result to [collector.RuntimeStatuses] and
// [collector.PromotionProofs]. A nil Coordinator yields nil Instances, which
// the readbacks treat the same as a coordinator with no registrations.
func (r Report) CollectorEvidence() collector.Evidence {
	evidence := collector.Evidence{
		AsOf:                 r.AsOf,
		AWSScans:             r.AWSCloudScans,
		VulnerabilitySources: r.VulnerabilitySources,
		FactEvidence:         r.CollectorFactEvidence,
	}
	if r.Coordinator != nil {
		evidence.Instances = r.Coordinator.CollectorInstances
		evidence.TerminalFailures = r.Coordinator.CollectorTerminalFailures
	}
	return evidence
}
