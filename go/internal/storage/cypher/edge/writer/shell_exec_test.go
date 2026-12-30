// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func TestEdgeWriterWriteEdgesShellExec(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"source_entity_id":   "function:archive",
				"target_entity_id":   "shell-command:abc123",
				"source_entity_type": "Function",
				"target_entity_type": "ShellCommand",
				"repo_id":            "repo-a",
				"source_path":        "/repo/cmd/archive/main.go",
				"line_number":        8,
				"api":                "os/exec.CommandContext",
				"language":           "go",
				"relationship_type":  "EXECUTES_SHELL",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainShellExec, rows, "reducer/shell-exec"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	cypher := executor.calls[0].Cypher
	for _, want := range []string{
		"MATCH (source:Function {uid: row.source_entity_id})",
		"MERGE (target:ShellCommand {uid: row.target_entity_id})",
		"MERGE (source)-[rel:EXECUTES_SHELL]->(target)",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher missing %q: %s", want, cypher)
		}
	}
	params := executor.calls[0].Parameters["rows"].([]map[string]any)[0]
	if _, ok := params["command"]; ok {
		t.Fatalf("shell exec row persisted raw command text: %#v", params)
	}
}

func TestEdgeWriterRetractEdgesShellExecDeltaUsesFileScope(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"repo_id":            "repo-a",
				"delta_projection":   true,
				"delta_file_paths":   []any{"/repo/cmd/archive/main.go"},
				"target_entity_id":   "shell-command:abc123",
				"source_entity_id":   "function:archive",
				"relationship_type":  "EXECUTES_SHELL",
				"source_entity_type": "Function",
				"target_entity_type": "ShellCommand",
			},
		},
	}

	if err := writer.RetractEdges(context.Background(), reducercontract.DomainShellExec, rows, "reducer/shell-exec"); err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}

	// Edge delete, then indexed NOT EXISTS orphan ShellCommand cleanup (no Reader calls).
	if got, want := len(executor.calls), 2; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if got := len(executor.readCalls); got != 0 {
		t.Fatalf("reader calls = %d, want 0 (cleanup runs natively in Cypher)", got)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MATCH (target:ShellCommand {path: file_path})") {
		t.Fatalf("delta retract did not anchor by target.path: %s", executor.calls[0].Cypher)
	}
	assertShellExecRetractScopesEvidenceSource(t, executor.calls[0], "file_paths")
	assertShellExecOrphanCleanupStatement(t, executor.calls[1], "file_paths", "MATCH (target:ShellCommand {path: file_path})")
}

func TestEdgeWriterRetractEdgesShellExecWholeRepoUsesIndexedNotExists(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			RepositoryID: "repo-a",
			Payload:      wholeScopeRefreshPayload("repo-a"),
		},
	}

	if err := writer.RetractEdges(context.Background(), reducercontract.DomainShellExec, rows, "reducer/shell-exec"); err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}

	if got, want := len(executor.calls), 2; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if got := len(executor.readCalls); got != 0 {
		t.Fatalf("reader calls = %d, want 0", got)
	}
	assertBoundRepoIDs(t, executor.calls, []string{"repo-a"})
	assertShellExecOrphanCleanupStatement(t, executor.calls[1], "repo_ids", "MATCH (target:ShellCommand {repo_id: repo_id})")
}

func TestBuildRetractShellExecEdgesUsesRepoAnchoredShellCommandLookup(t *testing.T) {
	t.Parallel()

	stmt := BuildRetractShellExecEdges([]string{"repo-a"}, "reducer/shell-exec")
	if !strings.Contains(stmt.Cypher, "UNWIND $repo_ids AS repo_id") {
		t.Fatalf("cypher = %q, want repo_id unwind", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH (target:ShellCommand {repo_id: repo_id})") {
		t.Fatalf("cypher = %q, want indexed ShellCommand repo_id anchor", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH ()-[rel:EXECUTES_SHELL]->(target)") {
		t.Fatalf("cypher = %q, want target-bound EXECUTES_SHELL expansion", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "MATCH (source:Function {repo_id: repo_id})") {
		t.Fatalf("cypher = %q, want ShellCommand anchor instead of Function fan-out", stmt.Cypher)
	}
	if strings.HasPrefix(strings.TrimSpace(stmt.Cypher), "MATCH ()-[rel:") {
		t.Fatalf("cypher starts from unbound relationship scan: %q", stmt.Cypher)
	}
	assertShellExecRetractScopesEvidenceSource(t, stmt, "repo_ids")
}

func TestBuildRetractShellExecEdgesByFilePathUsesPathAnchoredShellCommandLookup(t *testing.T) {
	t.Parallel()

	stmt := BuildRetractShellExecEdgesByFilePath([]string{"/repo/cmd/archive/main.go"}, "reducer/shell-exec")
	if !strings.Contains(stmt.Cypher, "UNWIND $file_paths AS file_path") {
		t.Fatalf("cypher = %q, want file path unwind", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH (target:ShellCommand {path: file_path})") {
		t.Fatalf("cypher = %q, want indexed ShellCommand path anchor", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH ()-[rel:EXECUTES_SHELL]->(target)") {
		t.Fatalf("cypher = %q, want target-bound EXECUTES_SHELL expansion", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "source.path IN $file_paths") {
		t.Fatalf("cypher = %q, want bound path lookup rather than post-match IN filter", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "MATCH (source:Function {path: file_path})") {
		t.Fatalf("cypher = %q, want ShellCommand anchor instead of Function fan-out", stmt.Cypher)
	}
	if strings.HasPrefix(strings.TrimSpace(stmt.Cypher), "MATCH ()-[rel:") {
		t.Fatalf("cypher starts from unbound relationship scan: %q", stmt.Cypher)
	}
	assertShellExecRetractScopesEvidenceSource(t, stmt, "file_paths")
}

func TestShellCommandOrphanCleanupStatementsUseIndexedNotExistsNoDetach(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		cypher string
		anchor string
		unwind string
	}{
		"by_repo": {
			cypher: cleanupOrphanShellCommandsByRepoCypher,
			anchor: "MATCH (target:ShellCommand {repo_id: repo_id})",
			unwind: "UNWIND $repo_ids AS repo_id",
		},
		"by_file": {
			cypher: cleanupOrphanShellCommandsByFileCypher,
			anchor: "MATCH (target:ShellCommand {path: file_path})",
			unwind: "UNWIND $file_paths AS file_path",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, want := range []string{
				tc.unwind,
				tc.anchor,
				"WHERE target.evidence_source = $evidence_source",
				"AND NOT EXISTS { MATCH (target)-[]-() }",
				"DELETE target",
			} {
				if !strings.Contains(tc.cypher, want) {
					t.Fatalf("cypher = %q, want %q", tc.cypher, want)
				}
			}
			if strings.Contains(tc.cypher, "DETACH DELETE") {
				t.Fatalf("cypher = %q, must not use DETACH DELETE", tc.cypher)
			}
		})
	}
}

func TestEdgeWriterRetractEdgesShellExecRunsSequentialOrderedCleanup(t *testing.T) {
	t.Parallel()

	executor := &sqlSequentialRecordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			RepositoryID: "repo-a",
			Payload:      wholeScopeRefreshPayload("repo-a"),
		},
	}

	if err := writer.RetractEdges(context.Background(), reducercontract.DomainShellExec, rows, "reducer/shell-exec"); err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}
	if got := len(executor.groupCalls); got != 0 {
		t.Fatalf("ExecuteGroup calls = %d, want 0", got)
	}
	stmts := executor.calls
	if got, want := len(stmts), 2; got != want {
		t.Fatalf("sequential statement count = %d, want %d", got, want)
	}
	if !strings.Contains(stmts[0].Cypher, "MATCH ()-[rel:EXECUTES_SHELL]->(target)") {
		t.Fatalf("first statement should retract EXECUTES_SHELL relationships: %s", stmts[0].Cypher)
	}
	assertBoundRepoIDs(t, stmts, []string{"repo-a"})
	assertShellExecOrphanCleanupStatement(t, stmts[1], "repo_ids", "MATCH (target:ShellCommand {repo_id: repo_id})")
}

func assertShellExecRetractScopesEvidenceSource(t *testing.T, stmt sourcecypher.Statement, scopeParam string) {
	t.Helper()

	if !strings.Contains(stmt.Cypher, "evidence_source = $evidence_source") {
		t.Fatalf("cypher = %q, want evidence_source predicate", stmt.Cypher)
	}
	if got, want := stmt.Parameters["evidence_source"], "reducer/shell-exec"; got != want {
		t.Fatalf("evidence_source = %#v, want %#v", got, want)
	}
	if _, ok := stmt.Parameters[scopeParam]; !ok {
		t.Fatalf("%s parameter missing: %#v", scopeParam, stmt.Parameters)
	}
}

func assertShellExecOrphanCleanupStatement(t *testing.T, stmt sourcecypher.Statement, scopeParam, wantAnchor string) {
	t.Helper()

	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
	}
	if !strings.Contains(stmt.Cypher, wantAnchor) {
		t.Fatalf("cleanup cypher = %q, want anchor %q", stmt.Cypher, wantAnchor)
	}
	if !strings.Contains(stmt.Cypher, "NOT EXISTS { MATCH (target)-[]-() }") {
		t.Fatalf("cleanup cypher = %q, want NOT EXISTS orphan guard", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "DELETE target") {
		t.Fatalf("cleanup cypher = %q, want DELETE target", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "DETACH DELETE") {
		t.Fatalf("cleanup cypher = %q, want orphan-only DELETE not DETACH DELETE", stmt.Cypher)
	}
	assertShellExecRetractScopesEvidenceSource(t, stmt, scopeParam)
}
