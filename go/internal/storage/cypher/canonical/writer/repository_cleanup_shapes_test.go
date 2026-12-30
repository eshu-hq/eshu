// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// cleanupStatements runs the production writer for a re-keyed repository and
// returns the path-conflict cleanup statements it sent.
func cleanupStatements(t *testing.T) []sourcecypher.Statement {
	t.Helper()
	exec := &mockExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)
	if err := writer.Write(context.Background(), retirementMaterialization(false, false)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	var out []sourcecypher.Statement
	for _, stmt := range exec.calls {
		if stmt.Cypher == node.RepositoryPathCleanupCypher {
			out = append(out, stmt)
		}
	}
	return out
}

// TestRepositoryPathCleanupShapesRetireTheSameSet pins the exact shape of
// RepositoryPathCleanupCypher: path anchor, id guard, incident-edge collection,
// DETACH DELETE, and RETURN record.
func TestRepositoryPathCleanupShapesRetireTheSameSet(t *testing.T) {
	t.Parallel()
	attributed := strings.Join(strings.Fields(node.RepositoryPathCleanupCypher), " ")
	bare := strings.Join(strings.Fields(node.RepositoryPathCleanupBareCypher), " ")

	const matchAndGuard = "MATCH (r:Repository {path: $path}) WHERE r.id <> $repo_id"
	const deleteClause = "DETACH DELETE r"
	if bare != matchAndGuard+" "+deleteClause {
		t.Fatalf("bare shape = %q, want exactly %q", bare, matchAndGuard+" "+deleteClause)
	}
	if !strings.HasPrefix(attributed, matchAndGuard+" ") {
		t.Fatalf("attributed shape = %q, want the same anchor and guard prefix %q", attributed, matchAndGuard)
	}
	rest := strings.TrimPrefix(attributed, matchAndGuard+" ")
	before, after, ok := strings.Cut(rest, " "+deleteClause)
	if !ok {
		t.Fatalf("attributed shape has no %q: %q", deleteClause, attributed)
	}
	const collection = "OPTIONAL MATCH (r)-[rel]-(other) WITH r, r.id AS retired_id, collect(CASE WHEN rel IS NULL THEN NULL ELSE " +
		"{t: type(rel), dir: CASE WHEN startNode(rel) = r THEN 'out' ELSE 'in' END, src: rel.evidence_source} END) AS dropped"
	if before != collection {
		t.Fatalf("attributed collection = %q, want exactly %q; it must not change the retired set", before, collection)
	}
	if after != " RETURN retired_id, dropped" {
		t.Fatalf("attributed tail after the delete = %q, want %q", after, " RETURN retired_id, dropped")
	}
}

// TestRepositoryPathCleanupUsesAttributedShape pins that the canonical writer
// emits the attributed repository path-conflict cleanup statement.
func TestRepositoryPathCleanupUsesAttributedShape(t *testing.T) {
	t.Parallel()
	stmts := cleanupStatements(t)
	if len(stmts) != 1 {
		t.Fatalf("cleanup statements = %d, want 1", len(stmts))
	}
	if stmts[0].Cypher != node.RepositoryPathCleanupCypher {
		t.Fatal("default writer must emit the attributed shape")
	}
	if stmts[0].Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("operation = %v, want %v", stmts[0].Operation, sourcecypher.OperationCanonicalRetract)
	}
}
