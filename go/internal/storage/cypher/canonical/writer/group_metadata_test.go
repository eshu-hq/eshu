// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestCanonicalNodeWriterAnnotatesAtomicGroupStatementsWithPhaseMetadata(t *testing.T) {
	t.Parallel()

	exec := &mockGroupExecutor{}
	writer := NewCanonicalNodeWriter(exec, 2, nil)

	err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		RepoID:       "repo-1",
		RepoPath:     "/repo",
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-1",
			Name:   "repo",
			Path:   "/repo",
		},
		Directories: []canonical.DirectoryRow{
			{Path: "/repo/src", Name: "src", ParentPath: "/repo", RepoID: "repo-1", Depth: 0},
		},
		Files: []canonical.FileRow{
			{Path: "/repo/src/a.go", RelativePath: "src/a.go", Name: "a.go", Language: "go", RepoID: "repo-1", DirPath: "/repo/src"},
		},
		Entities: []canonical.EntityRow{
			{
				EntityID:     "function-1",
				Label:        "Function",
				EntityName:   "run",
				FilePath:     "/repo/src/a.go",
				RelativePath: "src/a.go",
				StartLine:    1,
				EndLine:      2,
				Language:     "go",
				RepoID:       "repo-1",
			},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	for _, stmt := range exec.groupStmts {
		if repositoryIDDetachDelete(stmt.Cypher) {
			t.Fatalf("atomic group deletes the Repository by id (#7285): %q", stmt.Cypher)
		}
	}
	assertGroupedStatementPhase(t, exec.groupStmts, "MATCH (r:Repository {path: $path})", "repository_cleanup")
	assertGroupedStatementPhase(t, exec.groupStmts, "MERGE (r:Repository", "repository")
	assertGroupedStatementPhase(t, exec.groupStmts, "MERGE (d:Directory", "directories")
	assertGroupedStatementPhase(t, exec.groupStmts, "MATCH (f:File {path: row.path})", sourcecypher.CanonicalPhaseFiles)
	assertGroupedStatementPhase(t, exec.groupStmts, "MERGE (f:File", sourcecypher.CanonicalPhaseFiles)
	assertGroupedStatementPhase(t, exec.groupStmts, "MERGE (n:Function", sourcecypher.CanonicalPhaseEntities)
}

func assertGroupedStatementPhase(t *testing.T, stmts []sourcecypher.Statement, cypherFragment string, wantPhase string) {
	t.Helper()

	for _, stmt := range stmts {
		if !strings.Contains(stmt.Cypher, cypherFragment) {
			continue
		}
		if got := stmt.Parameters[sourcecypher.StatementMetadataPhaseKey]; got != wantPhase {
			t.Fatalf("statement %q phase = %#v, want %#v", cypherFragment, got, wantPhase)
		}
		return
	}
	t.Fatalf("grouped statement containing %q not found", cypherFragment)
}
