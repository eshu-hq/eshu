// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingReducerStatementExecutor struct {
	calls []sourcecypher.Statement
}

func (e *recordingReducerStatementExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.calls = append(e.calls, stmt)
	return nil
}

func TestSemanticEntityWriterForGraphBackendKeepsBroadRetractForNeo4j(t *testing.T) {
	t.Parallel()

	executor := &recordingReducerStatementExecutor{}
	writer, err := semanticEntityWriterForGraphBackend(executor, 100, nil)
	if err != nil {
		t.Fatalf("semanticEntityWriterForGraphBackend() error = %v", err)
	}

	_, err = writer.WriteSemanticEntities(context.Background(), semantic.EntityWrite{
		RepoIDs: []string{"repo-1"},
		Rows: []semantic.EntityRow{
			semanticFunctionRow("function-go-1"),
		},
	})
	if err != nil {
		t.Fatalf("WriteSemanticEntities() error = %v", err)
	}

	// The Neo4j factory keeps the broad (non-label-scoped) dedicated
	// CONTAINS edge retract (#8359): a stamped edge retract, a node-scoped
	// edge retract for pre-stamp edges, and the edgeless-node reap. Since
	// #10110 it also clears stale semantic properties from canonical-owned
	// nodes (one REMOVE per owned label) instead of deleting them. Nodes
	// are never DETACH DELETEd: they are shared with the canonical writer.
	var broad, clears int
	var sawStampedEdgeRetract, sawNodeScopedEdgeRetract, sawReap bool
	for _, call := range executor.calls {
		if call.Operation != sourcecypher.OperationCanonicalRetract {
			continue
		}
		if strings.Contains(call.Cypher, "DETACH DELETE") {
			t.Fatalf("Neo4j retract cypher = %q, want no DETACH DELETE on shared nodes", call.Cypher)
		}
		if strings.Contains(call.Cypher, "REMOVE n.") {
			clears++
			if !strings.Contains(call.Cypher, "WHERE n.repo_id IN $repo_ids") || strings.Contains(call.Cypher, "DELETE") {
				t.Fatalf("Neo4j clear cypher = %q, want repo-scoped REMOVE with no DELETE", call.Cypher)
			}
			continue
		}
		broad++
		if !strings.Contains(call.Cypher, ":Annotation|Typedef|TypeAlias") {
			t.Fatalf("Neo4j retract cypher = %q, want broad pipe-label retract", call.Cypher)
		}
		switch {
		case strings.Contains(call.Cypher, "[rel:CONTAINS]") && strings.Contains(call.Cypher, "rel.evidence_source"):
			sawStampedEdgeRetract = true
		case strings.Contains(call.Cypher, "[rel:CONTAINS]") && strings.Contains(call.Cypher, "n.evidence_source"):
			sawNodeScopedEdgeRetract = true
		case strings.Contains(call.Cypher, "NOT EXISTS") && strings.Contains(call.Cypher, "DELETE n"):
			sawReap = true
		default:
			t.Fatalf("Neo4j retract cypher = %q, want stamped edge retract, node-scoped edge retract, or edgeless reap", call.Cypher)
		}
	}
	if broad != 3 || clears != 9 {
		t.Fatalf("Neo4j retracts: broad=%d clears=%d, want broad=3 clears=9", broad, clears)
	}
	if !sawStampedEdgeRetract {
		t.Fatal("missing broad stamped CONTAINS edge retract")
	}
	if !sawNodeScopedEdgeRetract {
		t.Fatal("missing broad node-scoped CONTAINS edge retract")
	}
	if !sawReap {
		t.Fatal("missing broad edgeless-node reap")
	}
}

func semanticFunctionRow(id string) semantic.EntityRow {
	return semantic.EntityRow{
		RepoID:       "repo-1",
		EntityID:     id,
		EntityType:   "Function",
		EntityName:   id,
		FilePath:     "/repo/main.go",
		RelativePath: "main.go",
		Language:     "go",
		StartLine:    1,
		EndLine:      2,
	}
}

func semanticVariableRow(id string) semantic.EntityRow {
	return semantic.EntityRow{
		RepoID:       "repo-1",
		EntityID:     id,
		EntityType:   "Variable",
		EntityName:   id,
		FilePath:     "/repo/main.go",
		RelativePath: "main.go",
		Language:     "go",
		StartLine:    1,
		EndLine:      1,
	}
}

func semanticModuleRow(id string) semantic.EntityRow {
	return semantic.EntityRow{
		RepoID:       "repo-1",
		EntityID:     id,
		EntityType:   "Module",
		EntityName:   id,
		FilePath:     "/repo/main.ts",
		RelativePath: "main.ts",
		Language:     "typescript",
		StartLine:    1,
		EndLine:      1,
	}
}
