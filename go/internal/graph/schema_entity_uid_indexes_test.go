// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"slices"
	"testing"
)

// unconstrainedUIDIndexStatements are the #7057 uid indexes on the uid-keyed
// labels that carry no uid constraint. DocumentationSection left this list in
// #12263 when it gained a uid uniqueness constraint. Their uids reach API callers
// as relationship neighbour ids, and the Neo4j entity-id anchor seeks them
// through these indexes instead of scanning every node.
var unconstrainedUIDIndexStatements = []string{
	"CREATE INDEX rationale_uid IF NOT EXISTS FOR (r:Rationale) ON (r.uid)",
}

func TestSchemaUnconstrainedUIDIndexesPresentOnNeo4j(t *testing.T) {
	t.Parallel()

	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	for _, stmt := range unconstrainedUIDIndexStatements {
		if !slices.Contains(neo4j, stmt) {
			t.Errorf("neo4j schema missing %q", stmt)
		}
	}
}

func TestEnsureSchemaAppliesUnconstrainedUIDIndexesOnNeo4j(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{}
	if err := EnsureSchemaWithBackend(context.Background(), executor, nil, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	executed := make([]string, 0, len(executor.calls))
	for _, call := range executor.calls {
		executed = append(executed, call.Cypher)
	}
	for _, stmt := range unconstrainedUIDIndexStatements {
		if !slices.Contains(executed, stmt) {
			t.Errorf("neo4j did not execute %q", stmt)
		}
	}
	want, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	for _, stmt := range want {
		if !slices.Contains(executed, stmt) {
			t.Errorf("neo4j: EnsureSchema never executed listed statement %q", stmt)
		}
	}
}
