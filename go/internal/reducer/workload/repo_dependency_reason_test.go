// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"strings"
	"testing"
)

const staleRuntimeServicesRepoReason = "Runtime services list declares repository dependency"

func TestMaterializeRepoDependenciesDoesNotHardcodeRuntimeServicesReason(t *testing.T) {
	t.Parallel()

	if strings.Contains(batchRepoDependencyUpsertCypher, staleRuntimeServicesRepoReason) {
		t.Fatalf("batchRepoDependencyUpsertCypher hardcodes misleading reason %q", staleRuntimeServicesRepoReason)
	}
	if !strings.Contains(batchRepoDependencyUpsertCypher, "rel.reason = row.reason") {
		t.Fatalf("batchRepoDependencyUpsertCypher must bind rel.reason = row.reason:\n%s", batchRepoDependencyUpsertCypher)
	}

	executor := &fakeNeo4jExecutor{}
	m := NewWorkloadMaterializer(executor)

	builtRows := BuildRepoDependencyRows(
		[]RepoDescriptor{{RepoID: "repo-a"}},
		map[string][]string{"repo-a": {"svc-b"}},
		map[string]string{"svc-b": "repo-b"},
	)
	if len(builtRows) != 1 {
		t.Fatalf("len(builtRows) = %d, want 1", len(builtRows))
	}

	inputRows := append(builtRows,
		RepoDependencyRow{DependencyName: "svc-c", RepoID: "repo-a", TargetRepoID: "repo-c"},
		RepoDependencyRow{DependencyName: "svc-d", RepoID: "repo-a", TargetRepoID: "repo-d", Reason: "   "},
	)

	if _, err := m.MaterializeDependencies(context.Background(), inputRows, nil); err != nil {
		t.Fatalf("MaterializeDependencies() error = %v", err)
	}

	rows := rowsForCypher(t, executor.calls, "MERGE (source_repo)-[rel:DEPENDS_ON]->(target_repo)")
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3", len(rows))
	}
	wantReasons := []string{
		"Runtime services list declares dependency on svc-b",
		"Repository depends on target repository",
		"Repository depends on target repository",
	}
	for i, want := range wantReasons {
		gotReason, _ := rows[i]["reason"].(string)
		if gotReason != want {
			t.Fatalf("rows[%d][reason] = %q, want %q", i, gotReason, want)
		}
		if gotReason == "" || gotReason == staleRuntimeServicesRepoReason {
			t.Fatalf("rows[%d][reason] = %q must be non-empty and never %q", i, gotReason, staleRuntimeServicesRepoReason)
		}
	}
}
