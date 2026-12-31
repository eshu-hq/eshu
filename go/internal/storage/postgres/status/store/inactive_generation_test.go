// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func TestStatusQueriesExcludeInactiveReducerGenerationsFromLiveReadiness(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"stageCountsQuery":        stageCountsQuery,
		"domainBacklogQuery":      domainBacklogQuery,
		"queueSnapshotQuery":      queueSnapshotQuery,
		"latestQueueFailureQuery": latestQueueFailureQuery,
	} {
		for _, want := range inactiveReducerGenerationPredicateFragments() {
			if !strings.Contains(query, want) {
				t.Fatalf("%s missing inactive-generation live-readiness predicate %q:\n%s", name, want, query)
			}
		}
	}

	if !strings.Contains(queueSnapshotQuery, "(SELECT COUNT(*) FROM fact_work_items) AS total_count") {
		t.Fatalf("queueSnapshotQuery must preserve audit total while excluding stale rows from live readiness:\n%s", queueSnapshotQuery)
	}
}

func TestStatusQueriesExcludeInactiveProjectorGenerationsFromLiveReadiness(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"ActiveFactWorkItemsScopeJoinWhere": pgshared.ActiveFactWorkItemsScopeJoinWhere,
		"ActiveFactWorkItemsPerRowCTE":      pgshared.ActiveFactWorkItemsPerRowCTE,
		"ActiveWorkSummaryScopeStateCTEs":   ActiveWorkSummaryScopeStateCTEs,
		"ActiveWorkSummaryQuery":            ActiveWorkSummaryQuery,
	} {
		if !strings.Contains(query, "stage IN ('reducer', 'projector')") {
			t.Fatalf("%s must exclude superseded generations for both reducer and projector stages:\n%s", name, query)
		}
	}
}

func inactiveReducerGenerationPredicateFragments() []string {
	return []string{
		"active_fact_work_items AS (",
		"FROM fact_work_items AS work",
		"FROM ingestion_scopes AS scope",
		"WHERE generation.generation_id = scope.active_generation_id",
		"work.stage IN ('reducer', 'projector')",
		"work.status IN ('pending', 'retrying', 'failed', 'dead_letter')",
		"stale_generation.ingested_at < scope_state.active_ingested_at",
		"stale_generation.generation_id < scope_state.present_active_generation_id",
		"FROM active_fact_work_items",
	}
}
