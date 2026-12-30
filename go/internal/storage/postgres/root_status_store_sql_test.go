// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// Test-only aliases bound directly to the canonical definitions in
// status/store so root live proofs, plan tests, and test fakes cannot
// drift from shipped SQL. No SQL text is copied here.
type activeWorkSummary = statusstore.ActiveWorkSummary

const (
	activeWorkDetailStatuses                       = statusstore.ActiveWorkDetailStatuses
	activeWorkGroupedThreshold                     = statusstore.ActiveWorkGroupedThreshold
	activeWorkLiveFractionEstimate                 = statusstore.ActiveWorkLiveFractionEstimate
	activeWorkModeDetail                           = statusstore.ActiveWorkModeDetail
	activeWorkModeGrouped                          = statusstore.ActiveWorkModeGrouped
	activeWorkSectionBacklog                       = statusstore.ActiveWorkSectionBacklog
	activeWorkSectionBlockage                      = statusstore.ActiveWorkSectionBlockage
	activeWorkSectionMode                          = statusstore.ActiveWorkSectionMode
	activeWorkSectionQueue                         = statusstore.ActiveWorkSectionQueue
	activeWorkSectionStage                         = statusstore.ActiveWorkSectionStage
	activeWorkSummaryHistoryCTEs                   = statusstore.ActiveWorkSummaryHistoryCTEs
	activeWorkSummaryModeCTE                       = statusstore.ActiveWorkSummaryModeCTE
	activeWorkSummaryModeSection                   = statusstore.ActiveWorkSummaryModeSection
	activeWorkSummaryQueueSelect                   = statusstore.ActiveWorkSummaryQueueSelect
	activeWorkSummaryScopeStateCTEs                = statusstore.ActiveWorkSummaryScopeStateCTEs
	activeWorkSummaryStageCountsSelect             = statusstore.ActiveWorkSummaryStageCountsSelect
	activeWorkSummaryWorkInput                     = statusstore.ActiveWorkSummaryWorkInput
	awsCloudScanStatusQuery                        = statusstore.AWSCloudScanStatusQuery
	awsWarningPerRowLimit                          = statusstore.AWSWarningPerRowLimit
	changedSinceClassificationCTEs                 = statusstore.ChangedSinceClassificationCTEs
	changedSinceDeltaActiveQuery                   = statusstore.ChangedSinceDeltaActiveQuery
	changedSinceDeltaQuery                         = statusstore.ChangedSinceDeltaQuery
	changedSinceExcludeReducerDerivedKinds         = statusstore.ChangedSinceExcludeReducerDerivedKinds
	changedSincePayloadDigestInput                 = statusstore.ChangedSincePayloadDigestInput
	collectorFactEvidenceQuery                     = statusstore.CollectorFactEvidenceQuery
	collectorGenerationDeadLetterStatusQuery       = statusstore.CollectorGenerationDeadLetterStatusQuery
	domainBacklogCTEs                              = statusstore.DomainBacklogCTEs
	domainBacklogOrder                             = statusstore.DomainBacklogOrder
	domainBacklogSelect                            = statusstore.DomainBacklogSelect
	generationTransitionsQuery                     = statusstore.GenerationTransitionsQuery
	latestQueueFailureOrder                        = statusstore.LatestQueueFailureOrder
	latestQueueFailureSelect                       = statusstore.LatestQueueFailureSelect
	producerActivityQuery                          = statusstore.ProducerActivityQuery
	queueSnapshotSelect                            = statusstore.QueueSnapshotSelect
	reducerConflictBlockageLimit                   = statusstore.ReducerConflictBlockageLimit
	reducerConflictBlockageOrder                   = statusstore.ReducerConflictBlockageOrder
	reducerConflictBlockageSelect                  = statusstore.ReducerConflictBlockageSelect
	reducerConflictBlockedCTE                      = statusstore.ReducerConflictBlockedCTE
	reducerConflictInflightLeasesCTE               = statusstore.ReducerConflictInflightLeasesCTE
	registryMetadataTargetStatusQuery              = statusstore.RegistryMetadataTargetStatusQuery
	registryWarningSkippedCountsQuery              = statusstore.RegistryWarningSkippedCountsQuery
	stageCountsOrder                               = statusstore.StageCountsOrder
	stageCountsSelect                              = statusstore.StageCountsSelect
	supplyChainImpactStuckPartialStatusQuery       = statusstore.SupplyChainImpactStuckPartialStatusQuery
	workflowCollectorBackpressureFailureClassQuery = statusstore.WorkflowCollectorBackpressureFailureClassQuery
	workflowCollectorBackpressureQuery             = statusstore.WorkflowCollectorBackpressureQuery
	workflowCollectorTerminalFailuresQuery         = statusstore.WorkflowCollectorTerminalFailuresQuery
	workflowCoordinatorCollectorInstancesQuery     = statusstore.WorkflowCoordinatorCollectorInstancesQuery
)

var (
	activeWorkSummaryQuery         = statusstore.ActiveWorkSummaryQuery
	latestStatusReadinessMigration = struct {
		path     string
		checksum string
	}{
		path:     statusstore.LatestStatusReadinessMigration.Path,
		checksum: statusstore.LatestStatusReadinessMigration.Checksum,
	}
	listGenerationLifecycleQuery             = statusstore.ListGenerationLifecycleQuery
	reducerConflictBlockageCTEs              = statusstore.ReducerConflictBlockageCTEs
	applyChangedSinceCount                   = statusstore.ApplyChangedSinceCount
	changedSinceClassificationCount          = statusstore.ChangedSinceClassificationCount
	firstString                              = statusstore.FirstString
	listGenerationTransitions                = statusstore.ListGenerationTransitions
	readAWSCloudScanStatuses                 = statusstore.ReadAWSCloudScanStatuses
	readActiveWorkSummary                    = statusstore.ReadActiveWorkSummary
	readCoordinatorSnapshot                  = statusstore.ReadCoordinatorSnapshot
	readCoordinatorSnapshotFromClaimPlane    = statusstore.ReadCoordinatorSnapshotFromClaimPlane
	readRegistryCollectorSnapshots           = statusstore.ReadRegistryCollectorSnapshots
	registryCollectorSnapshotsFromClaimPlane = statusstore.RegistryCollectorSnapshotsFromClaimPlane
	readRegistryMetadataTargetCounts         = statusstore.ReadRegistryMetadataTargetCounts
	readWorkflowCollectorBackpressureStatus  = statusstore.ReadWorkflowCollectorBackpressureStatus
	readWorkflowCollectorTerminalFailures    = statusstore.ReadWorkflowCollectorTerminalFailures
	selectServiceChangedSinceLineage         = statusstore.SelectServiceChangedSinceLineage
)

// Test helpers shared with the leaf's gate and projection tests. The leaf
// carries the same helpers for its package tests; both compose only from
// the exported production fragments above.

// replaceOnce replaces old with replacement when old occurs exactly once.
func replaceOnce(query, old, replacement string) (string, error) {
	if n := strings.Count(query, old); n != 1 {
		return "", fmt.Errorf("anchor matched %d times, want 1: %q", n, old)
	}
	return strings.Replace(query, old, replacement, 1), nil
}

// TestActiveWorkSummaryIsTheMeasuredA2vRender binds the shipped statement to
// the S5 shim text after restoring its historical threshold. The forced
// renders remain byte-identical, and the gate mutations stay pinned.

// statusSemanticsRows renders every row as pipe-joined text so the expected
// rows stay readable; numeric ages are rounded to whole seconds.
func statusSemanticsRows(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query: %v\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		fields := make([]string, len(values))
		for i, value := range values {
			switch typed := value.(type) {
			case float64:
				fields[i] = fmt.Sprintf("%.0f", typed)
			case string:
				// pgx renders numeric EXTRACT(EPOCH ...) results as text.
				fields[i] = typed
				if parsed, parseErr := strconv.ParseFloat(typed, 64); parseErr == nil && strings.Contains(typed, ".") {
					fields[i] = fmt.Sprintf("%.0f", parsed)
				}
			case time.Time:
				fields[i] = typed.UTC().Format(time.RFC3339)
			default:
				fields[i] = fmt.Sprint(typed)
			}
		}
		out = append(out, strings.Join(fields, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

var (
	readinessBaseline001FullChecksum     = statusstore.ReadinessBaseline001FullChecksum
	readinessBaseline001DeferredChecksum = statusstore.ReadinessBaseline001DeferredChecksum
	readinessBaseline002Checksum         = statusstore.ReadinessBaseline002Checksum
)

type recordingQueryer struct {
	queries []string
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &fakeRows{}, nil
}
