// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func legacyOrderRow(id, entityType string) semantic.EntityRow {
	return semantic.EntityRow{
		RepoID:       "repo-1",
		EntityID:     id,
		EntityType:   entityType,
		EntityName:   id,
		FilePath:     "/repo/main.go",
		RelativePath: "main.go",
		Language:     "go",
		StartLine:    1,
		EndLine:      2,
	}
}

func upsertsByLabel(calls []sourcecypher.Statement) map[string]string {
	upserts := map[string]string{}
	for _, call := range calls {
		if call.Operation != sourcecypher.OperationCanonicalUpsert {
			continue
		}
		label, _ := call.Parameters[sourcecypher.StatementMetadataEntityLabelKey].(string)
		if label != "" {
			upserts[label] = call.Cypher
		}
	}
	return upserts
}

// TestSemanticEntityLegacyOrderMatchesCanonicalOwnedTemplates pins #10110 at
// the writer seam: canonical-ownership mode enriches canonical-owned labels
// by uid with MATCH without re-owning File containment or evidence_source,
// while semantic-owned labels (Variable, Module) keep the MATCH-File-first
// template (no fileless nodes).
func TestSemanticEntityLegacyOrderMatchesCanonicalOwnedTemplates(t *testing.T) {
	t.Parallel()

	rows := []semantic.EntityRow{
		legacyOrderRow("function-go-1", "Function"),
		legacyOrderRow("variable-go-1", "Variable"),
		legacyOrderRow("module-go-1", "Module"),
	}

	legacyExec := &recordingExecutor{}
	result, err := NewSemanticEntityWriterWithCanonicalNodeRowsLegacyOrder(legacyExec, 100).WriteSemanticEntities(
		context.Background(), semantic.EntityWrite{RepoIDs: []string{"repo-1"}, SkipRetract: true, Rows: rows},
	)
	if err != nil {
		t.Fatalf("legacy-order WriteSemanticEntities() error = %v", err)
	}
	if got, want := result.CanonicalWrites, 3; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d", got, want)
	}

	legacy := upsertsByLabel(legacyExec.calls)
	fnCypher := legacy["Function"]
	if !strings.Contains(fnCypher, "UNWIND $rows AS row\nMATCH (n:Function {uid: row.entity_id})") {
		t.Fatalf("Function upsert = %q, want canonical MATCH shape", fnCypher)
	}
	if strings.Contains(fnCypher, "MERGE (n:Function") || strings.Contains(fnCypher, "MATCH (f:File") ||
		strings.Contains(fnCypher, "MERGE (f)-[rel:CONTAINS]->(n)") || strings.Contains(fnCypher, "n.evidence_source = row.evidence_source") {
		t.Fatalf("Function upsert = %q, want canonical-owned enrichment without MERGE/File CONTAINS/evidence_source overwrite", fnCypher)
	}
	if !strings.HasPrefix(legacy["Variable"], "UNWIND $rows AS row\nMATCH (f:File {path: row.file_path})\nMERGE (n:Variable {uid: row.entity_id})") {
		t.Fatalf("Variable upsert legacy-order = %q, want legacy MATCH-File-first template", legacy["Variable"])
	}
	if legacy["Variable"] != semanticVariableUpsertCypher {
		t.Fatalf("Variable upsert legacy-order = %q, want the untouched legacy template", legacy["Variable"])
	}
	if legacy["Module"] != semanticModuleUpsertCypher {
		t.Fatalf("Module upsert legacy-order = %q, want the untouched legacy template", legacy["Module"])
	}
}

// TestSemanticEntityCanonicalNodeRowsRewritesOnlyCanonicalOwnedLabels proves
// semanticEntityCanonicalNodeRowsUpsertCypher strips File containment and
// evidence_source only for canonical-owned labels and leaves semantic-owned
// labels (Variable, Module) untouched (#5156).
func TestSemanticEntityCanonicalNodeRowsRewritesOnlyCanonicalOwnedLabels(t *testing.T) {
	t.Parallel()

	if semanticEntityCanonicalNodeOwnedLabel("Variable") {
		t.Fatal("Variable must remain semantic-owned (#5156)")
	}
	if semanticEntityCanonicalNodeOwnedLabel("Module") {
		t.Fatal("Module must remain semantic-owned")
	}

	for _, plan := range semanticEntityPlans() {
		t.Run(plan.label, func(t *testing.T) {
			t.Parallel()

			cypher := semanticEntityCanonicalNodeRowsUpsertCypher(plan.label, plan.cypher)
			if semanticEntityCanonicalNodeOwnedLabel(plan.label) {
				if strings.Contains(cypher, "MATCH (f:File") ||
					strings.Contains(cypher, "MERGE (f)-[rel:CONTAINS]->(n)") {
					t.Fatalf("cypher = %q, want no file containment for canonical-owned %s", cypher, plan.label)
				}
				if strings.Contains(cypher, "n.evidence_source = row.evidence_source") {
					t.Fatalf("cypher = %q, want canonical evidence_source preserved for %s", cypher, plan.label)
				}
				return
			}
			if cypher != plan.cypher {
				t.Fatalf("cypher = %q, want untouched template for semantic-owned %s", cypher, plan.label)
			}
		})
	}
}

// TestSemanticEntityWriterWithParameterizedRowsAvoidsInlineSemanticMetadata
// pins the singleton parameterized-properties write mode.
func TestSemanticEntityWriterWithParameterizedRowsAvoidsInlineSemanticMetadata(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewSemanticEntityWriterWithParameterizedRows(executor, 0)
	const docstring = "buildCallChainCypher uses shortestPath((start)-[*]->(end)) for graph traversal."

	result, err := writer.WriteSemanticEntities(context.Background(), semantic.EntityWrite{
		RepoIDs: []string{"repo-1"},
		Rows: []semantic.EntityRow{
			{
				RepoID:       "repo-1",
				EntityID:     "function-go-1",
				EntityType:   "Function",
				EntityName:   "buildCallChainCypher",
				FilePath:     "/repo/go/internal/query/code_call_chain.go",
				RelativePath: "go/internal/query/code_call_chain.go",
				Language:     "go",
				StartLine:    22,
				EndLine:      178,
				Metadata: map[string]any{
					"docstring":     docstring,
					"class_context": "CodeHandler",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteSemanticEntities() error = %v", err)
	}
	if got, want := result.CanonicalWrites, 1; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d", got, want)
	}
	upserts := semanticNonRetractCalls(executor.calls)
	if got, want := len(upserts), 1; got != want {
		t.Fatalf("upsert calls = %d, want %d", got, want)
	}
	stmt := upserts[0]
	if strings.Contains(stmt.Cypher, "shortestPath") {
		t.Fatalf("upsert cypher inlined shortestPath metadata: %s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "SET n += $properties") {
		t.Fatalf("upsert cypher = %q, want parameterized properties merge", stmt.Cypher)
	}
	properties, ok := stmt.Parameters["properties"].(map[string]any)
	if !ok || properties["docstring"] != docstring || properties["class_context"] != "CodeHandler" {
		t.Fatalf("properties = %#v, want docstring and class_context", stmt.Parameters["properties"])
	}
}

// TestSemanticEntityWriterSkipsRetractWhenRequested verifies SkipRetract omits
// all retract statements.
func TestSemanticEntityWriterSkipsRetractWhenRequested(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewSemanticEntityWriterWithBatchedProperties(executor, 100)

	result, err := writer.WriteSemanticEntities(context.Background(), semantic.EntityWrite{
		RepoIDs:     []string{"repo-1"},
		SkipRetract: true,
		Rows:        []semantic.EntityRow{legacyOrderRow("function-go-1", "Function")},
	})
	if err != nil {
		t.Fatalf("WriteSemanticEntities() error = %v", err)
	}
	if got, want := result.CanonicalWrites, 1; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d", got, want)
	}
	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if got, want := executor.calls[0].Operation, sourcecypher.OperationCanonicalUpsert; got != want {
		t.Fatalf("call[0].Operation = %q, want %q", got, want)
	}
}

// TestSemanticEntityLegacyOrderRetractsBroadPlusClears pins the Neo4j
// retract shape: 3 broad statements + 9 REMOVE clears, full and delta.
func TestSemanticEntityLegacyOrderRetractsBroadPlusClears(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		write semantic.EntityWrite
		scope string
	}{
		{
			name:  "full",
			write: semantic.EntityWrite{RepoIDs: []string{"repo-1"}, Rows: []semantic.EntityRow{legacyOrderRow("function-go-1", "Function")}},
			scope: "n.repo_id IN $repo_ids",
		},
		{
			name: "delta",
			write: semantic.EntityWrite{
				RepoIDs:         []string{"repo-1"},
				Rows:            []semantic.EntityRow{legacyOrderRow("function-go-1", "Function")},
				DeltaProjection: true,
				DeltaFilePaths:  []string{"/repo/main.go"},
			},
			scope: "n.path IN $file_paths",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			executor := &recordingExecutor{}
			if _, err := NewSemanticEntityWriterWithCanonicalNodeRowsLegacyOrder(executor, 100).WriteSemanticEntities(context.Background(), tt.write); err != nil {
				t.Fatalf("WriteSemanticEntities() error = %v", err)
			}
			var broad, clears int
			for _, call := range executor.calls {
				if call.Operation != sourcecypher.OperationCanonicalRetract {
					continue
				}
				if !strings.Contains(call.Cypher, tt.scope) {
					t.Fatalf("retract = %q, want scope %q", call.Cypher, tt.scope)
				}
				switch {
				case strings.Contains(call.Cypher, ":Annotation|Typedef|TypeAlias"):
					broad++
				case strings.Contains(call.Cypher, "REMOVE n."):
					clears++
				default:
					t.Fatalf("retract = %q, want broad retract or canonical-node clear", call.Cypher)
				}
			}
			if broad != 3 || clears != 9 {
				t.Fatalf("retracts: broad=%d clears=%d, want broad=3 clears=9", broad, clears)
			}
		})
	}
}
