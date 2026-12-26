// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// TestSchemaStatementsForBackendUsesModernFulltextFormOnNeo4j pins #7675:
// Neo4j removed db.index.fulltext.createNodeIndex in 5.0, so the Neo4j
// statement list must carry the CREATE FULLTEXT INDEX form that actually
// runs, never the removed procedure.
func TestSchemaStatementsForBackendUsesModernFulltextFormOnNeo4j(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	joined := strings.Join(stmts, "\n")
	for _, want := range []string{
		"CREATE FULLTEXT INDEX code_search_index",
		"CREATE FULLTEXT INDEX infra_search_index",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("Neo4j statement list missing %q", want)
		}
	}
	if strings.Contains(joined, "db.index.fulltext.createNodeIndex") {
		t.Errorf("Neo4j statement list still carries the removed procedure form")
	}
}

// TestEnsureSchemaNeverAttemptsTheRemovedProcedureOnNeo4j proves the #7675
// execution half: a Neo4j schema apply attempts only the modern form, so a
// clean backend sees no ProcedureNotFound failure and no fallback attempt.
func TestEnsureSchemaNeverAttemptsTheRemovedProcedureOnNeo4j(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := EnsureSchemaWithBackend(context.Background(), executor, logger, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	for _, stmt := range executor.calls {
		if strings.Contains(stmt.Cypher, "db.index.fulltext.createNodeIndex") {
			t.Fatalf("Neo4j apply attempted the removed procedure: %s", stmt.Cypher)
		}
	}
	var modern int
	for _, stmt := range executor.calls {
		if strings.Contains(stmt.Cypher, "CREATE FULLTEXT INDEX") {
			modern++
		}
	}
	if want := len(schemaFulltextIndexes) + len(neo4jInfraSearchKeyIndexes) + len(neo4jDocumentationWorkItemKeyIndexes); modern != want {
		t.Fatalf("Neo4j apply attempted %d modern full-text forms, want %d", modern, want)
	}
}
