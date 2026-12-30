// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"reflect"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/inheritance"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// TestInheritanceRetractCoversEveryWriteEndpointLabel closes a coverage gap
// raised in review on #5120: the retract's per-child-label set
// (InheritanceRetractChildLabels) must include every label the WRITE path can
// create an inheritance edge from (inheritanceEndpointLabels, the independent
// source of truth). Without this link, a label added to the write set but not
// the retract set would let edges from that label be written yet never retracted,
// and neither the (self-referential) single-label guard nor the Class-only live
// test would catch it — the replay-coverage dashboard would stay green while
// production kept stale edges.
func TestInheritanceRetractCoversEveryWriteEndpointLabel(t *testing.T) {
	t.Parallel()

	retractSet := make(map[string]bool, len(inheritance.InheritanceRetractChildLabels))
	for _, label := range inheritance.InheritanceRetractChildLabels {
		retractSet[label] = true
	}
	for label := range inheritanceEndpointLabels {
		if !retractSet[label] {
			t.Errorf("write-path inheritance endpoint label %q has no retract statement: add it to InheritanceRetractChildLabels, or its edges are written but never retracted", label)
		}
	}
}

// TestInheritanceRetractStatementsUseSingleChildLabel guards the #5116/#4367 fix:
// the inheritance retract must emit one statement per child label with a
// single-label `(child:Label)` anchor. On NornicDB a node-label disjunction
// matches zero rows, and on v1.1.11 an unlabeled `(child)` scan drops some
// labels, so a single combined statement under-deletes. The live proof is
// TestReducerInheritanceEdgeRetractGraphTruth in internal/replay/offlinetier.
func TestInheritanceRetractStatementsUseSingleChildLabel(t *testing.T) {
	t.Parallel()

	for _, build := range []struct {
		name  string
		stmts []sourcecypher.Statement
	}{
		{"repo", sourcecypher.BuildRetractInheritanceEdgeStatements([]string{"r"}, "reducer/inheritance")},
		{"file", sourcecypher.BuildRetractInheritanceEdgeStatementsByFilePath([]string{"p"}, "reducer/inheritance")},
	} {
		if len(build.stmts) != len(inheritance.InheritanceRetractChildLabels) {
			t.Fatalf("%s: %d statements, want %d (one per child label)", build.name, len(build.stmts), len(inheritance.InheritanceRetractChildLabels))
		}
		for _, label := range inheritance.InheritanceRetractChildLabels {
			want := "MATCH (child:" + label + ")-[rel:INHERITS|OVERRIDES|ALIASES|IMPLEMENTS]->()"
			found := false
			for _, stmt := range build.stmts {
				if strings.Contains(stmt.Cypher, want) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: no per-label retract statement for child label %q (want %q)", build.name, label, want)
			}
		}
		for _, stmt := range build.stmts {
			if strings.Contains(stmt.Cypher, "(child)-[rel:") {
				t.Errorf("%s: unlabeled child scan reintroduced (#5116): %q", build.name, stmt.Cypher)
			}
		}
	}
}

func TestBuildRetractInheritanceEdgeStatements(t *testing.T) {
	t.Parallel()

	stmts := sourcecypher.BuildRetractInheritanceEdgeStatements([]string{"repo-1"}, "reducer/inheritance")
	if len(stmts) != len(inheritance.InheritanceRetractChildLabels) {
		t.Fatalf("statements = %d, want %d", len(stmts), len(inheritance.InheritanceRetractChildLabels))
	}
	for _, stmt := range stmts {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
		}
		if !strings.Contains(stmt.Cypher, "child.repo_id IN $repo_ids") {
			t.Fatalf("cypher = %q, want repo_id filter", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "child.path IN $file_paths") {
			t.Fatalf("cypher = %q, want no file-path filter", stmt.Cypher)
		}
		gotRepos, ok := stmt.Parameters["repo_ids"].([]string)
		if !ok || !reflect.DeepEqual(gotRepos, []string{"repo-1"}) {
			t.Fatalf("repo_ids = %#v", stmt.Parameters["repo_ids"])
		}
	}
}

func TestBuildRetractInheritanceEdgeStatementsByFilePath(t *testing.T) {
	t.Parallel()

	stmts := sourcecypher.BuildRetractInheritanceEdgeStatementsByFilePath([]string{"/repo/src/child.go"}, "reducer/inheritance")
	if len(stmts) != len(inheritance.InheritanceRetractChildLabels) {
		t.Fatalf("statements = %d, want %d", len(stmts), len(inheritance.InheritanceRetractChildLabels))
	}
	for _, stmt := range stmts {
		if !strings.Contains(stmt.Cypher, "child.path IN $file_paths") {
			t.Fatalf("cypher = %q, want child.path file-scope filter", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "child.repo_id IN $repo_ids") {
			t.Fatalf("cypher = %q, want no repo-wide child filter", stmt.Cypher)
		}
		if _, ok := stmt.Parameters["repo_ids"]; ok {
			t.Fatalf("repo_ids unexpectedly present: %#v", stmt.Parameters)
		}
		gotPaths, ok := stmt.Parameters["file_paths"].([]string)
		if !ok || !reflect.DeepEqual(gotPaths, []string{"/repo/src/child.go"}) {
			t.Fatalf("file_paths = %#v", stmt.Parameters["file_paths"])
		}
	}
}

func TestEdgeWriterRetractEdgesInheritanceDeltaUsesFileScope(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"repo_id":          "repo-a",
				"delta_projection": true,
				"delta_file_paths": []string{"/repo/src/child.go"},
			},
		},
	}

	err := writer.RetractEdges(context.Background(), reducercontract.DomainInheritanceEdges, rows, "reducer/inheritance")
	if err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}
	// One statement per child label (#5116/#4367), each in its own call (the
	// recordingExecutor is not a GroupExecutor, so they run sequentially).
	if got, want := len(executor.calls), len(inheritance.InheritanceRetractChildLabels); got != want {
		t.Fatalf("executor calls = %d, want %d (one per child label)", got, want)
	}
	for _, stmt := range executor.calls {
		if strings.Contains(stmt.Cypher, "child.repo_id IN $repo_ids") {
			t.Fatalf("delta retract cypher = %q, want no repo-wide child filter", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "child.path IN $file_paths") {
			t.Fatalf("delta retract cypher = %q, want child.path file-scope filter", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "(child)-[rel:") {
			t.Fatalf("delta retract cypher uses unlabeled child scan: %q", stmt.Cypher)
		}
		if _, ok := stmt.Parameters["repo_ids"]; ok {
			t.Fatalf("repo_ids unexpectedly present in delta retract parameters: %#v", stmt.Parameters)
		}
		filePaths, ok := stmt.Parameters["file_paths"].([]string)
		if !ok || strings.Join(filePaths, ",") != "/repo/src/child.go" {
			t.Fatalf("file_paths = %#v", stmt.Parameters["file_paths"])
		}
	}
}

func TestEdgeWriterRetractEdgesInheritanceRepoScope(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "repo-a", Payload: wholeScopeRefreshPayload("repo-a")},
	}

	err := writer.RetractEdges(context.Background(), reducercontract.DomainInheritanceEdges, rows, "reducer/inheritance")
	if err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}
	// Statement counts and Cypher text read the same when repo_ids binds an
	// EMPTY list, so pin the binding itself (#6166).
	assertBoundRepoIDs(t, executor.calls, []string{"repo-a"})
	if got, want := len(executor.calls), len(inheritance.InheritanceRetractChildLabels); got != want {
		t.Fatalf("executor calls = %d, want %d (one per child label)", got, want)
	}
	for _, stmt := range executor.calls {
		if !strings.Contains(stmt.Cypher, "child.repo_id IN $repo_ids") {
			t.Fatalf("repo retract cypher = %q, want repo_id filter", stmt.Cypher)
		}
	}
}

func TestEdgeWriterRetractEdgesInheritanceRejectsDeltaWithoutFilePaths(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"repo_id":          "repo-a",
				"delta_projection": true,
			},
		},
	}

	err := writer.RetractEdges(context.Background(), reducercontract.DomainInheritanceEdges, rows, "reducer/inheritance")
	if err == nil {
		t.Fatal("RetractEdges() error = nil, want malformed delta scope error")
	}
	if got := len(executor.calls); got != 0 {
		t.Fatalf("executor calls = %d, want 0 for malformed delta scope", got)
	}
}
