// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

func loadStatusReportFiltered(
	ctx context.Context,
	reader status.Reader,
	asOf time.Time,
	opts status.Options,
	selection status.SnapshotSelection,
) (status.RawSnapshot, status.Report, error) {
	if reader == nil {
		return status.RawSnapshot{}, status.Report{}, fmt.Errorf("status reader is required")
	}
	raw, err := reader.ReadStatusSnapshotFiltered(ctx, asOf.UTC(), selection)
	if err != nil {
		return status.RawSnapshot{}, status.Report{}, fmt.Errorf("read status snapshot: %w", err)
	}
	return raw, status.BuildReport(raw, opts), nil
}

// pipelineStatusSelection is the snapshot selection for GET
// /api/v0/status/pipeline. The pipeline payload renders collector_runtimes
// (collector fact evidence) and terraform_state (Terraform-state serials and
// warnings), and never renders RegistryCollectors (only status.RenderJSON /
// status.RenderText admin surfaces do). Omitting the registry collector read
// skips the registryMetadataTargetStatusQuery scan over fact_records without
// changing a rendered byte (#11824).
func pipelineStatusSelection() status.SnapshotSelection {
	return status.SnapshotSelection{
		IncludeCollectorFactEvidence: true,
		IncludeRegistryCollectors:    false,
		SkipTerraformStateEvidence:   false,
	}
}

// operatorStatusSelection is the snapshot selection for status routes that
// render collector, queue, health, readiness, or governance sections from the
// full report but never read Report.TerraformState or the registry collector
// snapshots: operations, hosted readiness, operator control plane, collectors,
// collector readiness, governance, and answer narration. It omits the
// Terraform-state serial and warning reads (#7009), so a failure in those reads
// no longer fails these routes and they skip the warning scan over fact_records.
// It also omits the registry collector snapshots: no route served through this
// selection renders RegistryCollectors (only status.RenderJSON/RenderText admin
// surfaces do, and they do not use this selection), so every snapshot skips the
// registryMetadataTargetStatusQuery scan over fact_records. At the QA shape
// (~89M fact_records rows) that scan alone costs ~0.9s warm on a read replica
// against the 5s statusSnapshotLimit, tripping 500s on slow samples (#10973).
func operatorStatusSelection() status.SnapshotSelection {
	return status.SnapshotSelection{
		IncludeCollectorFactEvidence: true,
		SkipTerraformStateEvidence:   true,
	}
}

// causalityStatusSelection is the snapshot selection for GET
// /api/v0/status/freshness-causality, which renders generations, transitions,
// domain backlogs, queue, and coordinator sections only: neither collector
// fact evidence nor registry snapshots (#10973).
func causalityStatusSelection() status.SnapshotSelection {
	return status.SnapshotSelection{
		SkipTerraformStateEvidence: true,
	}
}

// ingesterStatusSelection is the snapshot selection for the ingester list and
// repository ingester detail routes. They render health, queue, coordinator,
// scope, stage, and backlog sections only, so they skip the fact_records
// aggregates (#3368) and the Terraform-state reads (#7009).
func ingesterStatusSelection() status.SnapshotSelection {
	return status.SnapshotSelection{}.WithoutTerraformStateEvidence()
}

// statusReportToMap converts a status.Report to a JSON-friendly map.
func statusReportToMap(r status.Report) map[string]any {
	return statusReportToMapWithAWS(r, r.DomainBacklogs, r.QueueBlockages)
}

func statusReportToMapWithRaw(r status.Report, raw status.RawSnapshot) map[string]any {
	return statusReportToMapWithAWS(r, raw.DomainBacklogs, raw.QueueBlockages)
}

func statusReportToMapWithAWS(
	r status.Report,
	awsDomains []status.DomainBacklog,
	awsBlockages []queue.Blockage,
) map[string]any {
	result := map[string]any{
		"version":                           buildinfo.AppVersion(),
		"as_of":                             r.AsOf.Format(time.RFC3339),
		"health":                            healthToMap(r.Health),
		"coordinator":                       coordinatorToMap(r.Coordinator),
		"collector_runtimes":                collectorRuntimeStatusesToSlice(collector.RuntimeStatuses(r.CollectorEvidence())),
		"queue":                             queueToMap(r.Queue),
		"scope_activity":                    scopeActivityToMap(r.ScopeActivity),
		"generation_history":                generationHistoryToMap(r.GenerationHistory),
		"generation_transitions":            generationTransitionsToSlice(r.GenerationTransitions),
		"scope_totals":                      r.ScopeTotals,
		"generation_totals":                 r.GenerationTotals,
		"stage_summaries":                   stageSummariesToSlice(r.StageSummaries),
		"domain_backlogs":                   domainBacklogsToSlice(r.DomainBacklogs, r.QueueBlockages),
		"domain_backlogs_truncated":         r.DomainBacklogsTruncated,
		"domain_backlogs_limit":             domainBacklogsLimitForAPI(r),
		"queue_blockages":                   queueBlockagesToSlice(r.QueueBlockages),
		"aws_materialization":               awsMaterializationStatusToMap(awsDomains, awsBlockages),
		"semantic_extraction":               semanticExtractionStatusToMap(r.SemanticExtraction),
		"collector_generation_dead_letters": collectorGenerationDeadLettersToMap(r.CollectorGenerationDeadLetters),
		"flow_summaries":                    flowSummariesToSlice(r.FlowSummaries),
		"retry_policies":                    retryPoliciesToSlice(r.RetryPolicies),
	}
	result["terraform_state"] = terraformStateStatusToMap(r.TerraformState)
	withActiveWorkSource(result, r.ActiveWorkSource)
	withTerraformStateSource(result, r.TerraformStateSource)
	withCoordinatorSource(result, r.CoordinatorSource)

	return result
}

// withCoordinatorSource adds the coordinator_source object (#8828) that says
// whether the coordinator section (collector instances, work-item, run, and
// completeness counts, claims, backpressure) came from the stored
// coordinator_snapshot row or the live workflow statements, and how old it is.
// It has the shape and the closed value sets of active_work_source. It adds no
// key when the status reader reports no source. It returns payload for chaining.
func withCoordinatorSource(payload map[string]any, source status.ActiveWorkSource) map[string]any {
	if view := source.JSON(); view != nil {
		payload["coordinator_source"] = view
	}
	return payload
}

// withActiveWorkSource adds the active_work_source object (#7009) that says
// whether the queue, stage, backlog, blockage, and failure sections came from
// the stored summary or the live statement and how old they are. It adds no key
// when the status reader reports no source, so a reader that predates the
// marker leaves the payload unchanged. It returns payload for chaining.
func withActiveWorkSource(payload map[string]any, source status.ActiveWorkSource) map[string]any {
	if view := source.JSON(); view != nil {
		payload["active_work_source"] = view
	}
	return payload
}

// healthToMap converts a HealthSummary to a map.
func healthToMap(h status.HealthSummary) map[string]any {
	return map[string]any{
		"state":   h.State,
		"reasons": h.Reasons,
	}
}

// queueToMap converts a QueueSnapshot to a map.
func queueToMap(q status.QueueSnapshot) map[string]any {
	return map[string]any{
		"total":                     q.Total,
		"outstanding":               q.Outstanding,
		"pending":                   q.Pending,
		"in_flight":                 q.InFlight,
		"retrying":                  q.Retrying,
		"succeeded":                 q.Succeeded,
		"dead_letter":               q.DeadLetter,
		"failed":                    q.Failed,
		"oldest_outstanding_age":    q.OldestOutstandingAge.Seconds(),
		"oldest_outstanding_age_ms": q.OldestOutstandingAge.Milliseconds(),
		"overdue_claims":            q.OverdueClaims,
	}
}

func collectorGenerationDeadLettersToMap(
	s collector.GenerationDeadLetterSnapshot,
) map[string]any {
	return map[string]any{
		"dead_letter":               s.DeadLetter,
		"replay_requested":          s.ReplayRequested,
		"replay_attempts":           s.ReplayAttempts,
		"oldest_dead_letter_age":    s.OldestDeadLetterAge.Seconds(),
		"oldest_dead_letter_age_ms": s.OldestDeadLetterAge.Milliseconds(),
	}
}

// scopeActivityToMap converts a ScopeActivitySnapshot to a map.
func scopeActivityToMap(s status.ScopeActivitySnapshot) map[string]any {
	return map[string]any{
		"active":    s.Active,
		"changed":   s.Changed,
		"unchanged": s.Unchanged,
	}
}

// generationHistoryToMap converts a GenerationHistorySnapshot to a map.
func generationHistoryToMap(g status.GenerationHistorySnapshot) map[string]any {
	return map[string]any{
		"active":     g.Active,
		"pending":    g.Pending,
		"completed":  g.Completed,
		"superseded": g.Superseded,
		"failed":     g.Failed,
		"other":      g.Other,
	}
}

// stageSummariesToSlice converts []StageSummary to a slice of maps.
func stageSummariesToSlice(stages []status.StageSummary) []map[string]any {
	if len(stages) == 0 {
		return []map[string]any{}
	}

	result := make([]map[string]any, 0, len(stages))
	for _, s := range stages {
		result = append(result, map[string]any{
			"stage":       s.Stage,
			"pending":     s.Pending,
			"claimed":     s.Claimed,
			"running":     s.Running,
			"retrying":    s.Retrying,
			"succeeded":   s.Succeeded,
			"dead_letter": s.DeadLetter,
			"failed":      s.Failed,
		})
	}
	return result
}

// domainBacklogsToSlice converts []DomainBacklog to a slice of maps.
func domainBacklogsToSlice(domains []status.DomainBacklog, blockages []queue.Blockage) []map[string]any {
	if len(domains) == 0 {
		return []map[string]any{}
	}

	blockedByDomain := queueBlockageCountsByDomain(blockages)
	result := make([]map[string]any, 0, len(domains))
	for _, d := range domains {
		result = append(result, domainBacklogToMap(d, domainBacklogBuckets(d, blockedByDomain[d.Domain])))
	}
	return result
}

// domainBacklogsLimitForAPI zeroes the reported cap unless BuildReport
// actually truncated the domain list, mirroring status.RenderJSON's
// domainBacklogsLimitJSON so a client cannot read an untruncated response as
// capped at whatever DomainLimit happened to be configured.
func domainBacklogsLimitForAPI(r status.Report) int {
	if !r.DomainBacklogsTruncated {
		return 0
	}
	return r.DomainBacklogsLimit
}

func queueBlockagesToSlice(blockages []queue.Blockage) []map[string]any {
	if len(blockages) == 0 {
		return []map[string]any{}
	}

	result := make([]map[string]any, 0, len(blockages))
	for _, blockage := range blockages {
		result = append(result, map[string]any{
			"stage":           blockage.Stage,
			"domain":          blockage.Domain,
			"conflict_domain": blockage.ConflictDomain,
			"conflict_key":    blockage.ConflictKey,
			"holder_domain":   blockage.HolderDomain,
			"blocked":         blockage.Blocked,
			"oldest_age":      blockage.OldestAge.Seconds(),
		})
	}
	return result
}

// flowSummariesToSlice converts []FlowSummary to a slice of maps.
func flowSummariesToSlice(flows []status.FlowSummary) []map[string]any {
	if len(flows) == 0 {
		return []map[string]any{}
	}

	result := make([]map[string]any, 0, len(flows))
	for _, f := range flows {
		result = append(result, map[string]any{
			"lane":     f.Lane,
			"source":   f.Source,
			"progress": f.Progress,
			"backlog":  f.Backlog,
		})
	}
	return result
}

// coordinatorCollectorInstanceLimit caps collector_instances on every route
// that renders the coordinator section. The registry grows with the fleet, so
// the array is bounded after a deterministic (collector_kind, instance_id) sort
// and collector_instances_truncated reports the cut.
const coordinatorCollectorInstanceLimit = 200

// coordinatorCollectorBackpressureLimit caps collector_backpressure, one row
// per collector instance and source system, after a deterministic sort.
// collector_backpressure_truncated reports the cut.
const coordinatorCollectorBackpressureLimit = 200

// coordinatorSourcePacingLimit caps source_pacing, one row per source system,
// after a deterministic source_system sort. source_pacing_truncated reports the
// cut.
const coordinatorSourcePacingLimit = 200

// capCoordinatorRows sorts a copy of rows with less, then keeps at most limit
// of them. It reports whether rows were dropped, so the caller can set the
// matching truncation signal instead of truncating silently.
func capCoordinatorRows[T any](rows []T, limit int, less func(a, b T) bool) ([]T, bool) {
	sorted := append([]T(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return less(sorted[i], sorted[j]) })
	if len(sorted) <= limit {
		return sorted, false
	}
	return sorted[:limit], true
}

func coordinatorToMap(snapshot *status.CoordinatorSnapshot) map[string]any {
	if snapshot == nil {
		return map[string]any{}
	}

	keptInstances, instancesTruncated := capCoordinatorRows(
		snapshot.CollectorInstances, coordinatorCollectorInstanceLimit,
		func(a, b collector.InstanceSummary) bool {
			if a.CollectorKind != b.CollectorKind {
				return a.CollectorKind < b.CollectorKind
			}
			return a.InstanceID < b.InstanceID
		})
	instances := make([]map[string]any, 0, len(keptInstances))
	for _, instance := range keptInstances {
		instances = append(instances, map[string]any{
			"instance_id":      instance.InstanceID,
			"collector_kind":   instance.CollectorKind,
			"mode":             instance.Mode,
			"enabled":          instance.Enabled,
			"bootstrap":        instance.Bootstrap,
			"claims_enabled":   instance.ClaimsEnabled,
			"display_name":     instance.DisplayName,
			"last_observed_at": instance.LastObservedAt.Format(time.RFC3339),
			"updated_at":       instance.UpdatedAt.Format(time.RFC3339),
			"deactivated_at":   nullableRFC3339(instance.DeactivatedAt),
		})
	}

	keptBackpressure, backpressureTruncated := capCoordinatorRows(
		snapshot.CollectorBackpressure, coordinatorCollectorBackpressureLimit,
		func(a, b collector.BackpressureSnapshot) bool {
			if a.CollectorKind != b.CollectorKind {
				return a.CollectorKind < b.CollectorKind
			}
			if a.CollectorInstanceID != b.CollectorInstanceID {
				return a.CollectorInstanceID < b.CollectorInstanceID
			}
			return a.SourceSystem < b.SourceSystem
		})
	backpressure := make([]map[string]any, 0, len(keptBackpressure))
	for _, bp := range keptBackpressure {
		backpressure = append(backpressure, map[string]any{
			"collector_kind":        bp.CollectorKind,
			"collector_instance_id": bp.CollectorInstanceID,
			"pending":               bp.Pending,
			"claimed":               bp.Claimed,
			"retrying":              bp.Retrying,
			"dead_letter":           bp.DeadLetter,
		})
	}

	keptPacing, pacingTruncated := capCoordinatorRows(
		snapshot.SourcePacing, coordinatorSourcePacingLimit,
		func(a, b collector.SourcePacingSnapshot) bool { return a.SourceSystem < b.SourceSystem })
	sourcePacing := make([]map[string]any, 0, len(keptPacing))
	for _, pacing := range keptPacing {
		entry := map[string]any{
			"source_system":        pacing.SourceSystem,
			"slowed":               pacing.Slowed,
			"oldest_claimable_age": pacing.OldestClaimableAge.Seconds(),
			"claimable_depth":      pacing.ClaimableDepth,
		}
		if pacing.Reason != "" {
			entry["reason"] = pacing.Reason
		}
		if !pacing.EngagedSince.IsZero() {
			entry["engaged_since"] = pacing.EngagedSince.Format(time.RFC3339)
		}
		if pacing.Stuck {
			entry["stuck"] = true
		}
		sourcePacing = append(sourcePacing, entry)
	}

	result := map[string]any{
		"collector_instances":     instances,
		"collector_backpressure":  backpressure,
		"source_pacing":           sourcePacing,
		"run_status_counts":       namedCountsToSlice(snapshot.RunStatusCounts),
		"work_item_status_counts": namedCountsToSlice(snapshot.WorkItemStatusCounts),
		"completeness_counts":     namedCountsToSlice(snapshot.CompletenessCounts),
		"active_claims":           snapshot.ActiveClaims,
		"overdue_claims":          snapshot.OverdueClaims,
		"oldest_pending_age":      snapshot.OldestPendingAge.Seconds(),
	}
	if instancesTruncated {
		result["collector_instances_truncated"] = true
	}
	if backpressureTruncated {
		result["collector_backpressure_truncated"] = true
	}
	if pacingTruncated {
		result["source_pacing_truncated"] = true
	}
	if recent := snapshot.RecentFailures; recent != nil {
		result["recent_failures"] = map[string]any{
			"window_seconds":       recent.Window.Seconds(),
			"failed_runs":          recent.FailedRuns,
			"blocked_completeness": recent.BlockedCompleteness,
			"terminal_work_items":  recent.TerminalWorkItems,
		}
	}
	return result
}

func namedCountsToSlice(rows []shared.NamedCount) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, map[string]any{
			"name":  row.Name,
			"count": row.Count,
		})
	}
	return result
}

func nullableRFC3339(value time.Time) any {
	return querycontract.NullableRFC3339(value)
}
