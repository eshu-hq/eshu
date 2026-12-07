// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

// TestGraphSummaryPacketDependencyCountUsesSharedEightTypes pins that the
// repo-anchored dependency_count statement in the graph summary packet
// splices exactly the #10826 shared 8-type alternation, so the summary
// agrees with the Postgres read-model count byte-for-byte. Hardcoding fewer
// types (notably dropping CORRELATES_DEPLOYABLE_UNIT) must turn this RED.
func TestGraphSummaryPacketDependencyCountUsesSharedEightTypes(t *testing.T) {
	t.Parallel()

	shared := repository.RepositoryDependencyRelationshipTypes()
	if len(shared) != 8 {
		t.Fatalf("shared dependency types = %q; want exactly 8", shared)
	}
	wantAlternation := strings.Join(shared, "|")
	if got := repository.RepositoryDependencyRelationshipCypherAlternation(); got != wantAlternation {
		t.Fatalf("shared cypher alternation = %q; want %q", got, wantAlternation)
	}

	var captured []string
	reader := &graphSummaryRecordingReader{
		recordOnly: &captured,
		single: func(string, map[string]any) (map[string]any, error) {
			return map[string]any{"count": int64(1)}, nil
		},
	}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	ecosystem, err := handler.graphSummaryRepoEcosystemMap(
		context.Background(), map[string]any{"repo_id": "repo-1"})
	if err != nil {
		t.Fatalf("graphSummaryRepoEcosystemMap: %v", err)
	}
	if got := ecosystem["dependency_count"]; got != 1 {
		t.Fatalf("ecosystem dependency_count = %#v, want 1", got)
	}

	var dep string
	for _, cypher := range captured {
		if strings.Contains(cypher, "count(DISTINCT dep)") {
			dep = cypher
		}
	}
	if dep == "" {
		t.Fatalf("no dependency_count statement issued; captured %d statements", len(captured))
	}
	bracketed := "[rel:" + wantAlternation + "]"
	if !strings.Contains(dep, bracketed) {
		t.Fatalf("dependency_count missing exactly the shared 8-type alternation %q:\n%s", bracketed, dep)
	}
	for _, relType := range shared {
		if !strings.Contains(dep, relType) {
			t.Fatalf("dependency_count missing dependency type %q:\n%s", relType, dep)
		}
	}
	if strings.Contains(dep, "CALLS") {
		t.Fatalf("dependency_count contains non-dependency type CALLS:\n%s", dep)
	}
}
