// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestCanonicalNodeWriterRefreshesEntityContainmentWithLabelAnchors(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&mockExecutor{}, 500, nil)
	mat := canonical.CanonicalMaterialization{
		GenerationID: "gen-2",
		RepoID:       "repo-1",
		Entities: []canonical.EntityRow{
			{EntityID: "class-current", Label: "Class", EntityName: "Handler", FilePath: "/repos/my-repo/current.go"},
			{EntityID: "method-current", Label: "Function", EntityName: "ServeHTTP", FilePath: "/repos/my-repo/current.go", StartLine: 10},
			{EntityID: "function-empty", Label: "Function", EntityName: "topLevel", FilePath: "/repos/my-repo/current.go", StartLine: 30},
		},
		ClassMembers: []canonical.ClassMemberRow{
			{ClassName: "Handler", FunctionName: "ServeHTTP", FilePath: "/repos/my-repo/current.go", FunctionLine: 10},
		},
	}

	var classRefreshes int
	var functionRefreshes int
	for _, stmt := range writer.buildRetractStatements(mat) {
		if strings.Contains(stmt.Cypher, "MATCH (n {uid: row.parent_entity_id})") {
			t.Fatalf("entity containment refresh uses unlabelled uid anchor: %s", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "MATCH (n:Class {uid: row.parent_entity_id})-[r:CONTAINS]->(m)") {
			classRefreshes++
			continue
		}
		if strings.Contains(stmt.Cypher, "MATCH (n:Function {uid: row.parent_entity_id})-[r:CONTAINS]->(m)") {
			functionRefreshes++
			continue
		}
	}
	if classRefreshes != 1 {
		t.Fatalf("Class containment refresh statements = %d, want 1", classRefreshes)
	}
	if functionRefreshes != 1 {
		t.Fatalf("Function containment refresh statements = %d, want 1", functionRefreshes)
	}
}

func TestCanonicalNodeWriterRetractsStaleEntitiesWithLabelAnchors(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&mockExecutor{}, 500, nil)
	mat := canonical.CanonicalMaterialization{
		GenerationID: "gen-2",
		RepoID:       "repo-1",
		Entities: []canonical.EntityRow{
			{EntityID: "function-current", Label: "Function", EntityName: "main", FilePath: "/repos/my-repo/main.go"},
			{EntityID: "class-current", Label: "Class", EntityName: "Server", FilePath: "/repos/my-repo/main.go"},
			{EntityID: "k8s-current", Label: "K8sResource", EntityName: "deployment", FilePath: "/repos/my-repo/deploy.yaml"},
		},
	}

	var functionRetracts int
	var classRetracts int
	var k8sRetracts int
	for _, stmt := range writer.buildEntityRetractStatements(mat) {
		if strings.Contains(stmt.Cypher, "DETACH DELETE n") &&
			strings.Contains(stmt.Cypher, "MATCH (n)\nWHERE n.repo_id = $repo_id") {
			t.Fatalf("entity retract uses unlabelled node anchor: %s", stmt.Cypher)
		}
		switch {
		case strings.Contains(stmt.Cypher, "MATCH (n:Function)\nWHERE n.repo_id = $repo_id"):
			functionRetracts++
		case strings.Contains(stmt.Cypher, "MATCH (n:Class)\nWHERE n.repo_id = $repo_id"):
			classRetracts++
		case strings.Contains(stmt.Cypher, "MATCH (n:K8sResource)\nWHERE n.repo_id = $repo_id"):
			k8sRetracts++
		}
	}
	if functionRetracts != 1 {
		t.Fatalf("Function retract statements = %d, want 1", functionRetracts)
	}
	if classRetracts != 1 {
		t.Fatalf("Class retract statements = %d, want 1", classRetracts)
	}
	if k8sRetracts != 1 {
		t.Fatalf("K8sResource retract statements = %d, want 1", k8sRetracts)
	}
}

func TestCanonicalNodeWriterRetractsStaleEntitiesAfterCurrentEntityUpsert(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&mockExecutor{}, 500, nil)
	mat := canonical.CanonicalMaterialization{
		GenerationID: "gen-2",
		RepoID:       "repo-1",
		Entities: []canonical.EntityRow{
			{EntityID: "function-current", Label: "Function", EntityName: "main", FilePath: "/repos/my-repo/main.go"},
		},
	}

	phases := writer.buildPhases(mat)
	entityPhaseIdx := -1
	entityRetractPhaseIdx := -1
	for idx, phase := range phases {
		switch phase.name {
		case "entities":
			entityPhaseIdx = idx
		case "entity_retract":
			entityRetractPhaseIdx = idx
			for _, stmt := range phase.statements {
				if strings.Contains(stmt.Cypher, "IN $entity_ids") {
					t.Fatalf("post-entity retract should not use current-id exclusion: %s", stmt.Cypher)
				}
			}
		}
	}
	if entityPhaseIdx < 0 {
		t.Fatal("missing entities phase")
	}
	if entityRetractPhaseIdx < 0 {
		t.Fatal("missing entity_retract phase")
	}
	if entityRetractPhaseIdx <= entityPhaseIdx {
		t.Fatalf("entity_retract phase index = %d, entities index = %d; stale entity cleanup must run after current entity upsert",
			entityRetractPhaseIdx, entityPhaseIdx)
	}
}

func TestCanonicalNodeWriterRetractsStaleFilesFromRepositoryAnchor(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&mockExecutor{}, 500, nil)
	mat := canonical.CanonicalMaterialization{
		GenerationID: "gen-2",
		RepoID:       "repo-1",
		Files: []canonical.FileRow{
			{Path: "/repos/my-repo/current.go"},
		},
	}

	var fileRetract sourcecypher.Statement
	for _, stmt := range writer.buildRetractStatements(mat) {
		if strings.Contains(stmt.Cypher, "File") &&
			strings.Contains(stmt.Cypher, "DETACH DELETE f") {
			fileRetract = stmt
			break
		}
	}
	if fileRetract.Cypher == "" {
		t.Fatal("missing stale file retract statement")
	}
	if strings.HasPrefix(strings.TrimSpace(fileRetract.Cypher), "MATCH (f:File)") {
		t.Fatalf("file retract starts from broad File scan: %s", fileRetract.Cypher)
	}
	if !strings.Contains(fileRetract.Cypher, "MATCH (r:Repository {id: $repo_id})-[:REPO_CONTAINS]->(f:File)") {
		t.Fatalf("file retract Cypher = %q, want Repository-id anchored REPO_CONTAINS traversal", fileRetract.Cypher)
	}
	if !strings.Contains(fileRetract.Cypher, "f.repo_id = $repo_id") {
		t.Fatalf("file retract Cypher = %q, want repo_id guard on traversed File", fileRetract.Cypher)
	}
}

func TestCanonicalNodeRefreshStructuralEdgesSeedsFromFilePath(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		cypher string
		want   string
	}{
		{
			name:   "imports",
			cypher: node.RefreshCurrentFileImportEdgesCypher,
			want: `UNWIND $file_paths AS file_path
MATCH (f:File {path: file_path})
MATCH (f)-[r:IMPORTS]->(:Module)
DELETE r`,
		},
		{
			name:   "directory contains",
			cypher: node.RefreshCurrentDirectoryFileEdgesCypher,
			// Anchored on the File, reading the CONTAINS edge inbound. The
			// `(:Directory)-[r:CONTAINS]->(f)` form scanned the whole
			// Directory population per input row (issue #4207).
			want: `UNWIND $file_paths AS file_path
MATCH (f:File {path: file_path})
MATCH (f)<-[r:CONTAINS]-(:Directory)
DELETE r`,
		},
		{
			name:   "delta deleted directory edges",
			cypher: node.RetractDeltaDeletedDirectoryEdgesCypher,
			// Positive IN worklist, not an UNWIND seed: the UNWIND-seeded
			// compound shape costs ~90s per execution on the pinned
			// NornicDB v1.3.3 backend at 600k-node scale (issue #6715).
			// The traversal still expands from the bound `d`.
			want: `MATCH (d:Directory)
WHERE d.path IN $directory_paths
  AND d.repo_id = $repo_id
  AND d.evidence_source = 'projector/canonical'
MATCH (d)-[r:CONTAINS]-()
DELETE r`,
		},
		{
			name:   "delta deleted directories",
			cypher: node.RetractDeltaDeletedDirectoriesCypher,
			// Positive IN worklist (issue #6715): the UNWIND-seeded
			// compound shape costs ~87s per execution on v1.3.3.
			want: `MATCH (d:Directory)
WHERE d.path IN $directory_paths
  AND d.repo_id = $repo_id
  AND d.evidence_source = 'projector/canonical'
DETACH DELETE d`,
		},
		{
			name:   "directory parent contains",
			cypher: node.RefreshCurrentDirectoryParentEdgesCypher,
			// Anchored on the child Directory's indexed path, reading the
			// parent CONTAINS edge inbound (issue #4207).
			want: `UNWIND $rows AS row
MATCH (d:Directory {path: row.path})<-[r:CONTAINS]-(p:Directory)
WHERE d.repo_id = $repo_id
  AND d.evidence_source = 'projector/canonical'
  AND p.path <> row.parent_path
DELETE r`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.TrimSpace(tt.cypher)
			want := strings.TrimSpace(tt.want)
			if got != want {
				t.Fatalf("Cypher = %q, want indexed file seed shape %q", got, want)
			}
		})
	}
}

func TestCanonicalNodeRefreshDirectoryParentEdgesUsesCurrentDirectoryPaths(t *testing.T) {
	t.Parallel()

	exec := &mockExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-2",
		RepoID:       "repo-1",
		RepoPath:     "/repos/repo",
		Repository: &canonical.RepositoryRow{
			RepoID:    "repo-1",
			Name:      "repo",
			Path:      "/repos/repo",
			LocalPath: "/repos/repo",
		},
		Directories: []canonical.DirectoryRow{
			{Path: "/repos/repo/parent-a", Name: "parent-a", ParentPath: "/repos/repo", RepoID: "repo-1", Depth: 0},
			{Path: "/repos/repo/parent-b", Name: "parent-b", ParentPath: "/repos/repo", RepoID: "repo-1", Depth: 0},
			{Path: "/repos/repo/parent-a/child", Name: "child", ParentPath: "/repos/repo/parent-b", RepoID: "repo-1", Depth: 1},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	var refresh sourcecypher.Statement
	for _, call := range exec.calls {
		if strings.Contains(call.Cypher, "UNWIND $rows AS row") &&
			strings.Contains(call.Cypher, "p.path <> row.parent_path") {
			refresh = call
			break
		}
	}
	if refresh.Cypher == "" {
		t.Fatal("missing current-directory parent CONTAINS refresh statement")
	}
	got, ok := refresh.Parameters["rows"].([]map[string]any)
	if !ok {
		t.Fatalf("rows type = %T, want []map[string]any", refresh.Parameters["rows"])
	}
	want := []map[string]any{{
		"path":        "/repos/repo/parent-a/child",
		"parent_path": "/repos/repo/parent-b",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %#v, want %#v", got, want)
	}
	if _, ok := refresh.Parameters["generation_id"]; ok {
		t.Fatalf("generation_id parameter present for path-bounded parent refresh: %#v", refresh.Parameters)
	}
	if got := refresh.Parameters["repo_id"]; got != "repo-1" {
		t.Fatalf("repo_id = %v, want repo-1", got)
	}
}

func TestCanonicalNodeRefreshStructuralEdgesKeepFilePathChunks(t *testing.T) {
	t.Parallel()

	filePaths := make([]string, node.RefreshFilePathBatchSize+1)
	for i := range filePaths {
		filePaths[i] = fmt.Sprintf("/repo/file-%03d.go", i)
	}

	for _, tt := range []struct {
		name   string
		cypher string
	}{
		{name: "imports", cypher: node.RefreshCurrentFileImportEdgesCypher},
		{name: "directory contains", cypher: node.RefreshCurrentDirectoryFileEdgesCypher},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stmts := buildStringSliceRetractStatements(
				tt.cypher,
				"file_paths",
				filePaths,
				node.RefreshFilePathBatchSize,
			)
			if len(stmts) != 2 {
				t.Fatalf("statements = %d, want 2 chunks", len(stmts))
			}
			first, ok := stmts[0].Parameters["file_paths"].([]string)
			if !ok {
				t.Fatalf("first file_paths type = %T, want []string", stmts[0].Parameters["file_paths"])
			}
			second, ok := stmts[1].Parameters["file_paths"].([]string)
			if !ok {
				t.Fatalf("second file_paths type = %T, want []string", stmts[1].Parameters["file_paths"])
			}
			if len(first) != node.RefreshFilePathBatchSize {
				t.Fatalf("first chunk length = %d, want %d", len(first), node.RefreshFilePathBatchSize)
			}
			if len(second) != 1 {
				t.Fatalf("second chunk length = %d, want 1", len(second))
			}
		})
	}
}
