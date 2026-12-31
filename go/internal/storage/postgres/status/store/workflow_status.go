// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/snapshot"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	// WorkflowCoordinatorCollectorInstancesQuery lists collector instances for the coordinator snapshot.
	WorkflowCoordinatorCollectorInstancesQuery = `
SELECT
    instance_id,
    collector_kind,
    mode,
    enabled,
    bootstrap,
    claims_enabled,
    COALESCE(display_name, ''),
    last_observed_at,
    updated_at,
    deactivated_at,
    (configuration->'scan_interval')::text,
    configuration::text
FROM collector_instances
ORDER BY collector_kind ASC, instance_id ASC
`
	workflowCoordinatorRunStatusCountsQuery = `
SELECT status, COUNT(*) AS count
FROM workflow_runs
GROUP BY status
ORDER BY status
`
	// workflowPendingItemActivePredicateSQL excludes pending workflow_work_items
	// owned by disabled, claims-disabled, or deactivated collector_instances
	// rows, while keeping pending items on live enabled, claims-enabled
	// instances visible at any age so a genuine >7-day backlog still surfaces as
	// stalled. Pending rows whose collector_instance_id is absent from
	// collector_instances stay visible for a 7-day startup grace window and are
	// excluded once orphaned beyond 7 days (#13681).
	workflowPendingItemActivePredicateSQL = `(
        EXISTS (
          SELECT 1
          FROM collector_instances AS inst
          WHERE inst.instance_id = workflow_work_items.collector_instance_id
            AND inst.collector_kind = workflow_work_items.collector_kind
            AND inst.enabled
            AND inst.claims_enabled
            AND inst.deactivated_at IS NULL
        )
        OR (
          COALESCE(visible_at, created_at) >= $1::timestamptz - INTERVAL '7 days'
          AND NOT EXISTS (
            SELECT 1
            FROM collector_instances AS inst
            WHERE inst.instance_id = workflow_work_items.collector_instance_id
              AND inst.collector_kind = workflow_work_items.collector_kind
          )
        )
      )`
	workflowCoordinatorWorkItemStatusCountsQuery = `
SELECT status, COUNT(*) AS count
FROM workflow_work_items
WHERE status <> 'pending'
   OR (
        ` + workflowPendingItemActivePredicateSQL + `
      )
GROUP BY status
ORDER BY status
`
	workflowCoordinatorCompletenessCountsQuery = `
SELECT status, COUNT(*) AS count
FROM workflow_run_completeness
GROUP BY status
ORDER BY status
`
	workflowCoordinatorClaimSnapshotQuery = `
SELECT
    (SELECT COUNT(*)
     FROM workflow_claims
     WHERE status = 'active') AS active_claim_count,
    (SELECT COUNT(*)
     FROM workflow_claims
     WHERE status = 'active'
       AND lease_expires_at < $1) AS overdue_claim_count,
    GREATEST(
      COALESCE(
        EXTRACT(
          EPOCH FROM (
            $1 - (
              SELECT MIN(COALESCE(visible_at, created_at))
              FROM workflow_work_items
              WHERE status = 'pending'
                AND ` + workflowPendingItemActivePredicateSQL + `
            )
          )
        ),
        0
      ),
      0
    ) AS oldest_pending_age_seconds
`
	// workflowCoordinatorRecentFailuresQuery counts failures whose row was last
	// updated within the recent window ($1 = cutoff). It drives the degraded
	// health state so a recovered stack reports healthy again instead of
	// staying degraded on aged all-time failures. Each subquery is served by the
	// existing (status, updated_at DESC) indexes on its table.
	workflowCoordinatorRecentFailuresQuery = `
SELECT
    (SELECT COUNT(*)
     FROM workflow_runs
     WHERE status = 'failed'
       AND updated_at >= $1) AS recent_failed_runs,
    (SELECT COUNT(*)
     FROM workflow_run_completeness
     WHERE status = 'blocked'
       AND updated_at >= $1) AS recent_blocked_completeness,
    (SELECT COUNT(*)
     FROM workflow_work_items
     WHERE status IN ('failed_terminal', 'expired')
       AND updated_at >= $1) AS recent_terminal_work_items
`
)

// defaultCoordinatorRecentFailureWindow bounds how far back a workflow failure
// counts toward the degraded health state. Failures older than this window are
// treated as aged history and surfaced only as cumulative detail.
const defaultCoordinatorRecentFailureWindow = 30 * time.Minute

// ReadCoordinatorSnapshot reads the coordinator status snapshot at asOf.
// sourceBackpressure carries the per-source slowdown thresholds (#10882)
// the source_pacing rows evaluate the stuck flag from. Callers without
// operator configuration pass the zero value, which leaves stuck
// unevaluated; the status summary writer loads them from its own env and
// stores the verdict with the row.
func ReadCoordinatorSnapshot(ctx context.Context, queryer db.Queryer, asOf time.Time, sourceBackpressure workflow.SourceBackpressureConfig) (*statuspkg.CoordinatorSnapshot, error) {
	instances, err := ListCoordinatorCollectorInstances(ctx, queryer)
	if err != nil {
		return nil, err
	}
	runCounts, err := listNamedCounts(ctx, queryer, workflowCoordinatorRunStatusCountsQuery, "list workflow run status counts")
	if err != nil {
		return nil, err
	}
	workItemCounts, err := listNamedCounts(ctx, queryer, workflowCoordinatorWorkItemStatusCountsQuery, "list workflow work-item status counts", asOf.UTC())
	if err != nil {
		return nil, err
	}
	completenessCounts, err := listNamedCounts(ctx, queryer, workflowCoordinatorCompletenessCountsQuery, "list workflow completeness counts")
	if err != nil {
		return nil, err
	}
	activeClaims, overdueClaims, oldestPendingAge, err := readWorkflowCoordinatorClaimSnapshot(ctx, queryer, asOf)
	if err != nil {
		return nil, err
	}
	recentFailures, err := readWorkflowCoordinatorRecentFailures(ctx, queryer, asOf, defaultCoordinatorRecentFailureWindow)
	if err != nil {
		return nil, err
	}
	backpressure, err := ReadWorkflowCollectorBackpressureStatus(ctx, queryer, asOf)
	if err != nil {
		return nil, err
	}
	sourcePacing, err := readSourcePacingStatus(ctx, queryer, asOf, sourceBackpressure)
	if err != nil {
		return nil, err
	}
	terminalFailures, err := ReadWorkflowCollectorTerminalFailures(ctx, queryer, instances, asOf)
	if err != nil {
		return nil, err
	}
	if len(instances) == 0 && len(runCounts) == 0 && len(workItemCounts) == 0 && len(completenessCounts) == 0 && activeClaims == 0 && overdueClaims == 0 && oldestPendingAge == 0 && len(backpressure) == 0 && len(sourcePacing) == 0 {
		return nil, nil
	}

	return &statuspkg.CoordinatorSnapshot{
		CollectorInstances:        instances,
		RunStatusCounts:           runCounts,
		WorkItemStatusCounts:      workItemCounts,
		CompletenessCounts:        completenessCounts,
		CollectorBackpressure:     backpressure,
		SourcePacing:              sourcePacing,
		CollectorTerminalFailures: terminalFailures,
		ActiveClaims:              activeClaims,
		OverdueClaims:             overdueClaims,
		OldestPendingAge:          oldestPendingAge,
		RecentFailures:            recentFailures,
	}, nil
}

// readWorkflowCoordinatorRecentFailures counts workflow failures whose row was
// last updated within window before asOf. The result drives the degraded health
// state; cumulative totals remain on the snapshot for operator detail. A nil
// window or non-positive window yields the package default.
func readWorkflowCoordinatorRecentFailures(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
	window time.Duration,
) (*statuspkg.CoordinatorRecentFailures, error) {
	if window <= 0 {
		window = defaultCoordinatorRecentFailureWindow
	}
	cutoff := asOf.UTC().Add(-window)

	rows, err := queryer.QueryContext(ctx, workflowCoordinatorRecentFailuresQuery, cutoff)
	if err != nil {
		return nil, fmt.Errorf("read workflow coordinator recent failures: %w", err)
	}
	defer func() { _ = rows.Close() }()

	recent := &statuspkg.CoordinatorRecentFailures{Window: window}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read workflow coordinator recent failures: %w", err)
		}
		return recent, nil
	}

	var failedRuns, blockedCompleteness, terminalWorkItems int64
	if err := rows.Scan(&failedRuns, &blockedCompleteness, &terminalWorkItems); err != nil {
		return nil, fmt.Errorf("read workflow coordinator recent failures: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read workflow coordinator recent failures: %w", err)
	}
	recent.FailedRuns = int(failedRuns)
	recent.BlockedCompleteness = int(blockedCompleteness)
	recent.TerminalWorkItems = int(terminalWorkItems)
	return recent, nil
}

// ListCoordinatorCollectorInstances lists the collector instances the
// coordinator snapshot and the root package's terminal-failure
// acknowledgement reads share, in collector-kind and instance order.
func ListCoordinatorCollectorInstances(ctx context.Context, queryer db.Queryer) ([]collector.InstanceSummary, error) {
	rows, err := queryer.QueryContext(ctx, WorkflowCoordinatorCollectorInstancesQuery)
	if err != nil {
		return nil, fmt.Errorf("list coordinator collector instances: %w", err)
	}
	defer func() { _ = rows.Close() }()

	instances := make([]collector.InstanceSummary, 0)
	var malformedScanIntervals []string
	for rows.Next() {
		var instance collector.InstanceSummary
		var deactivatedAt sql.NullTime
		var scanInterval sql.NullString
		var configuration string
		if err := rows.Scan(
			&instance.InstanceID,
			&instance.CollectorKind,
			&instance.Mode,
			&instance.Enabled,
			&instance.Bootstrap,
			&instance.ClaimsEnabled,
			&instance.DisplayName,
			&instance.LastObservedAt,
			&instance.UpdatedAt,
			&deactivatedAt,
			&scanInterval,
			&configuration,
		); err != nil {
			return nil, fmt.Errorf("list coordinator collector instances: %w", err)
		}
		// The component activation marker is a boolean, never a label value:
		// the configuration text is parsed here and dropped, so only the
		// bounded flag reaches the status layer (#8951). The derivation is the
		// one the coordinator stores as the #11715 projection.
		projection := pgshared.DeriveCollectorInstanceProjection(configuration, scanInterval)
		instance.ExtensionHosted = projection.ExtensionHosted
		if deactivatedAt.Valid {
			instance.DeactivatedAt = deactivatedAt.Time.UTC()
		}
		// The coordinator rejects a malformed value at startup; here it only
		// sizes a status window, so it falls back to the floor.
		if projection.ScanIntervalMalformed {
			malformedScanIntervals = append(malformedScanIntervals, instance.InstanceID)
		}
		instance.ScanInterval = projection.ScanInterval
		instances = append(instances, instance)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list coordinator collector instances: %w", err)
	}
	if len(malformedScanIntervals) > 0 {
		slog.DebugContext(ctx, "collector scan_interval unreadable; terminal failure window uses the floor",
			slog.Int("malformed_scan_interval_instances", len(malformedScanIntervals)),
			slog.Any("collector_instance_ids", malformedScanIntervals),
			slog.Duration("window_floor", defaultCoordinatorRecentFailureWindow))
	}
	return instances, nil
}

func readWorkflowCoordinatorClaimSnapshot(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) (int, int, time.Duration, error) {
	rows, err := queryer.QueryContext(ctx, workflowCoordinatorClaimSnapshotQuery, asOf.UTC())
	if err != nil {
		return 0, 0, 0, fmt.Errorf("read workflow coordinator claim snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, 0, 0, fmt.Errorf("read workflow coordinator claim snapshot: %w", err)
		}
		return 0, 0, 0, nil
	}

	var activeClaims int
	var overdueClaims int
	var oldestPendingAgeSeconds float64
	if err := rows.Scan(&activeClaims, &overdueClaims, &oldestPendingAgeSeconds); err != nil {
		return 0, 0, 0, fmt.Errorf("read workflow coordinator claim snapshot: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("read workflow coordinator claim snapshot: %w", err)
	}
	return activeClaims, overdueClaims, scalars.DurationFromSeconds(oldestPendingAgeSeconds), nil
}

// CoordinatorSummarySourceSHA256 returns the hex SHA-256 of everything the
// stored coordinator_snapshot row depends on: the text of every statement
// ReadCoordinatorSnapshot runs, the two window rules that size the recent and
// terminal-failure lookbacks, and the entry encoding (#8828). The periodic
// status summary writer stores it with the row and the reader compares it with
// its own value, so a row computed by another version of any statement is never
// decoded: a rolling upgrade falls back instead of mixing definitions.
func CoordinatorSummarySourceSHA256() string {
	return snapshot.SourceSHA256(coordinatorSummaryStatements()...)
}

// coordinatorSummaryStatements lists every statement and window rule the
// stored coordinator snapshot depends on, including the two the
// source_pacing section reads (#10882), so a change to any of them retires
// older stored rows.
func coordinatorSummaryStatements() []string {
	return []string{
		WorkflowCoordinatorCollectorInstancesQuery,
		workflowCoordinatorRunStatusCountsQuery,
		workflowCoordinatorWorkItemStatusCountsQuery,
		workflowCoordinatorCompletenessCountsQuery,
		workflowCoordinatorClaimSnapshotQuery,
		workflowCoordinatorRecentFailuresQuery,
		WorkflowCollectorBackpressureQuery,
		WorkflowCollectorBackpressureFailureClassQuery,
		WorkflowCollectorTerminalFailuresQuery,
		pgshared.SourceClaimableSignalQuery,
		pgshared.SourceBackpressureLatchQuery,
		defaultCoordinatorRecentFailureWindow.String(),
		fmt.Sprint(terminalFailureWindowCycles),
	}
}

// ReadCoordinatorSummaryEntries runs the live coordinator read, byte for byte
// the one the status snapshot runs, with asOf as the snapshot clock and returns
// its result as stored entries for the status summary writer (#8828). The
// entries are decoded again before they are returned, so a snapshot the reader
// could not decode is an error here and is never stored. A deployment with no
// coordinator state is the live read's nil snapshot and stores no entries.
func ReadCoordinatorSummaryEntries(ctx context.Context, queryer db.Queryer, asOf time.Time) ([]summary.Entry, error) {
	return ReadCoordinatorSummaryEntriesWithConfig(ctx, queryer, asOf, workflow.SourceBackpressureConfig{})
}

// ReadCoordinatorSummaryEntriesWithConfig is ReadCoordinatorSummaryEntries for
// a writer that holds the per-source backpressure thresholds (#10882 F7): the
// source_pacing rows evaluate stuck against them and store the verdict, so a
// reader without the ESHU_SOURCE_BACKPRESSURE_* env still serves it. The zero
// config leaves stuck unevaluated.
func ReadCoordinatorSummaryEntriesWithConfig(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
	sourceBackpressure workflow.SourceBackpressureConfig,
) ([]summary.Entry, error) {
	live, err := ReadCoordinatorSnapshot(ctx, queryer, asOf.UTC(), sourceBackpressure)
	if err != nil {
		return nil, err
	}
	entries, err := snapshot.Encode(live)
	if err != nil {
		return nil, err
	}
	if _, err := snapshot.Decode(entries); err != nil {
		return nil, fmt.Errorf("verify coordinator snapshot entries: %w", err)
	}
	return entries, nil
}
