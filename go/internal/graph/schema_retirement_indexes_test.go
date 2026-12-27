// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import "testing"

// TestSchemaStatementsIncludeRetirementRetractLookupIndexes pins the two
// indexes the #8659 graph retraction seeks: file_repo_id backs the G5f
// repo-anchored File retract, and parameter_path backs the G5p root-prefix
// Parameter retract.
func TestSchemaStatementsIncludeRetirementRetractLookupIndexes(t *testing.T) {
	t.Parallel()

	neo4jStmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v, want nil", err)
	}
	assertContainsStatement(t, neo4jStmts,
		"CREATE INDEX file_repo_id IF NOT EXISTS FOR (f:File) ON (f.repo_id)")
	assertContainsStatement(t, neo4jStmts,
		"CREATE INDEX parameter_path IF NOT EXISTS FOR (p:Parameter) ON (p.path)")
}
