// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// Test-only aliases bound directly to the canonical definitions in
// status/store so root live proofs, plan tests, and test fakes cannot
// drift from shipped SQL. No SQL text is copied here.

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

var activeWorkSummaryQuery = statusstore.ActiveWorkSummaryQuery

// Test helpers shared with the leaf's gate and projection tests. The leaf
// carries the same helpers for its package tests; both compose only from
// the exported production fragments above.

// replaceOnce replaces old with replacement when old occurs exactly once.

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
