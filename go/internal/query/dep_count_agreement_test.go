// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql/driver"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/repository"
)

// TestRepositoryDependencyCountAgreesWithGraphFallbackForCorrelatesOnly is the
// #10826 regression test: a repository whose only resolved rows are
// CORRELATES_DEPLOYABLE_UNIT must count them in the Postgres read model,
// exactly as the graph fallback already does. The scripted content DB answers
// the dependency query only when its text carries CORRELATES_DEPLOYABLE_UNIT,
// so the pre-fix 7-type SQL fails here (red); the graph fake answers the 8-type
// fallback the same way. Both counts must be non-zero and equal.
func TestRepositoryDependencyCountAgreesWithGraphFallbackForCorrelatesOnly(t *testing.T) {
	t.Parallel()
	db := openContentReaderTestDB(t, []contentReaderQueryResult{
		{columns: []string{"scope_id"}, rows: [][]driver.Value{{"scope-a"}}, queryContains: []string{"FROM ingestion_scopes"}, wantArgs: []driver.Value{"repo-a"}},
		{columns: []string{"count"}, rows: [][]driver.Value{{int64(0)}}, queryContains: []string{"reducer_platform_materialization"}, wantArgs: []driver.Value{"scope-a"}},
		{columns: []string{"count"}, rows: [][]driver.Value{{int64(2)}}, queryContains: []string{"FROM resolved_relationships", "CORRELATES_DEPLOYABLE_UNIT"}, wantArgs: []driver.Value{"repo-a"}},
	})
	readModel, err := NewContentReader(db).RepositoryReadModelCounts(t.Context(), "repo-a")
	if err != nil {
		t.Fatalf("RepositoryReadModelCounts = %v; want the 8-type SQL to answer", err)
	}
	graphReader := fakeRepoGraphReader{
		run: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if !strings.Contains(cypher, "CORRELATES_DEPLOYABLE_UNIT") {
				t.Fatalf("graph fallback cypher missing CORRELATES_DEPLOYABLE_UNIT: %s", cypher)
			}
			return []map[string]any{
				{"type": "CORRELATES_DEPLOYABLE_UNIT", "target_name": "dep-1", "target_id": "dep-1"},
				{"type": "CORRELATES_DEPLOYABLE_UNIT", "target_name": "dep-2", "target_id": "dep-2"},
			}, nil
		},
	}
	deps, degraded, _ := repository.QueryRepoDependenciesBounded(t.Context(), graphReader, map[string]any{"repo_id": "repo-a"})
	if degraded {
		t.Fatal("graph fallback degraded; want the 8-type fallback to answer")
	}
	if !readModel.Available || readModel.DependencyCount == 0 || len(deps) == 0 {
		t.Fatalf("read-model = %+v, graph rows = %d; want both non-zero", readModel, len(deps))
	}
	if readModel.DependencyCount != len(deps) {
		t.Fatalf("read-model count = %d, graph fallback count = %d; want agreement", readModel.DependencyCount, len(deps))
	}
}
