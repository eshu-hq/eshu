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

const (
	shimA2vThresholdSHA256     = "f2944e8375104e814d7bafcbb5b2c5bb4277306a5808c1a9493ed25f2896c2bf" // s5_a2v_T.sql, T=0.4 (#11233)
	shimA2vForcedGroupedSHA256 = "8b8df1dda3057db0014426bba56009e09966479eb904d5a8fa7fa94f1b4e340a" // s5_a2v_g.sql (#11233)
	shimA2vForcedDetailSHA256  = "2f77b45e25ff59849545edb190461c65c32c4240c85d0b58d4d2e33f4f18ac22" // s5_a2v_d.sql (#11233)
	shimA2vMutDropHistorySHA   = "aa20911ed6eb6502841322ec79613e5d3fc3171fa702b7d087776354a2c21b05" // s5_mut_a2v_b_drop_hist_notin.sql (#11233)
	shimA2vMutGateNullSHA      = "f2eb3a69d861ba93622810d7578f3782f11bace3b2040e5909b723b3eb6500b5" // s5_mut_a2v_c_gate_null.sql (#11233)
	shimA2vMutGroupedNullSHA   = "202a56fa3b3edfc1c80d3a18875064103039c68d36ce275cd6511f88e5bd497a" // s5_mut_a2v_c2_grouped_null.sql (#11233)
)

// Forced-branch threshold literals of the shim's _g/_d renderings: the MCV
// frequency sum is always in [0, 1], so "< 2" always groups and "< -1" never
// does. Same pg_stats lookup, only the literal differs.
const (
	activeWorkForceGrouped = "2"
	activeWorkForceDetail  = "-1"
)

// activeWorkSummaryModeUnion is the result-stream arm of the mode section.
const activeWorkSummaryModeUnion = "UNION ALL\nSELECT '" + activeWorkSectionMode + "', ordinal, section_json::text FROM active_work_mode\n"

// replaceOnce replaces old with replacement when old occurs exactly once.
func replaceOnce(query, old, replacement string) (string, error) {
	if n := strings.Count(query, old); n != 1 {
		return "", fmt.Errorf("anchor matched %d times, want 1: %q", n, old)
	}
	return strings.Replace(query, old, replacement, 1), nil
}

// activeWorkSummaryForcedGate renders the summary with the gate threshold
// literal replaced by activeWorkForceGrouped or activeWorkForceDetail. Test
// only: production never forces a branch.
func activeWorkSummaryForcedGate(query, threshold string) (string, error) {
	return replaceOnce(query, " < "+activeWorkGroupedThreshold+" AS grouped", " < "+threshold+" AS grouped")
}

// activeWorkGateMutant is one seeded S5 mutation (ruling D5.6) of the gated
// summary; wantEqual says whether it must still equal the oracle.
type activeWorkGateMutant struct {
	name             string
	old, replacement string
	wantEqual        bool
	shimSHA          string
}

// activeWorkGateMutants are mutations (b), (c), and (c2). Mutation (a), the
// forced wrong branch, is the forced renders every differential case runs.
func activeWorkGateMutants() []activeWorkGateMutant {
	history := "  WHERE status_group.status NOT IN " + activeWorkDetailStatuses + "\n  GROUP BY status_group.stage, status_group.status"
	return []activeWorkGateMutant{
		{
			name:        "(b) drop the history NOT IN (six) predicate",
			old:         history,
			replacement: "  GROUP BY status_group.stage, status_group.status",
			shimSHA:     shimA2vMutDropHistorySHA,
		},
		{
			name:        "(c) gate stats subquery returns NULL",
			old:         activeWorkLiveFractionEstimate + " < " + activeWorkGroupedThreshold + " AS grouped",
			replacement: "COALESCE((SELECT NULL::real), 0) < " + activeWorkGroupedThreshold + " AS grouped",
			wantEqual:   true,
			shimSHA:     shimA2vMutGateNullSHA,
		},
		{
			name:        "(c2) the grouped flag itself is NULL",
			old:         "), 0) < " + activeWorkGroupedThreshold + " AS grouped",
			replacement: "), 0) < " + activeWorkGroupedThreshold + " AND NULL AS grouped",
			shimSHA:     shimA2vMutGroupedNullSHA,
		},
	}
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

// statusSemanticsWorkItemIDs keeps the work_item_id field (the first
// "w-"-prefixed field) of each rendered row.
func statusSemanticsWorkItemIDs(rows []string) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		for _, field := range strings.Split(row, "|") {
			if strings.HasPrefix(field, "w-") {
				ids = append(ids, field)
				break
			}
		}
	}
	return ids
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
