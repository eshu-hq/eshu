// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

func TestBatchMergeEntitiesUIDRows(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchEntityRow{
		{
			FilePath:   "/repo/main.go",
			Name:       "main",
			LineNumber: 1,
			UID:        "func:main",
			Extra:      map[string]any{"lang": "go"},
		},
		{
			FilePath:   "/repo/main.go",
			Name:       "init",
			LineNumber: 5,
			UID:        "func:init",
			Extra:      map[string]any{"lang": "go"},
		},
	}

	err := BatchMergeEntities(context.Background(), executor, "Function", rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("BatchMergeEntities() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MERGE (n:Function {uid: row.uid})") {
		t.Fatalf("cypher missing UID merge: %s", executor.calls[0].Cypher)
	}
	if !strings.Contains(executor.calls[0].Cypher, "n.`lang` = row.`lang`") {
		t.Fatalf("cypher missing extra property: %s", executor.calls[0].Cypher)
	}

	batchRows, ok := executor.calls[0].Parameters["rows"].([]map[string]any)
	if !ok {
		t.Fatalf("rows type = %T, want []map[string]any", executor.calls[0].Parameters["rows"])
	}
	if len(batchRows) != 2 {
		t.Fatalf("batch rows = %d, want 2", len(batchRows))
	}
}

func TestBatchMergeEntitiesNameRows(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchEntityRow{
		{
			FilePath:   "/repo/app.py",
			Name:       "MyClass",
			LineNumber: 10,
		},
	}

	err := BatchMergeEntities(context.Background(), executor, "Class", rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("BatchMergeEntities() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if !strings.Contains(executor.calls[0].Cypher, "name: row.name, path: row.file_path, line_number: row.line_number") {
		t.Fatalf("cypher missing name identity merge: %s", executor.calls[0].Cypher)
	}
}

func TestBatchMergeEntitiesMixedIdentity(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchEntityRow{
		{FilePath: "/repo/a.go", Name: "Foo", LineNumber: 1, UID: "func:Foo"},
		{FilePath: "/repo/b.go", Name: "Bar", LineNumber: 2},
	}

	err := BatchMergeEntities(context.Background(), executor, "Function", rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("BatchMergeEntities() error = %v, want nil", err)
	}

	// Should produce two separate queries: one for UID, one for name.
	if got, want := len(executor.calls), 2; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
}

func TestBatchMergeEntitiesChunking(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := make([]BatchEntityRow, 5)
	for i := range rows {
		rows[i] = BatchEntityRow{
			FilePath:   "/repo/main.go",
			Name:       "fn",
			LineNumber: i + 1,
			UID:        "uid",
		}
	}

	// Batch size of 2 should create 3 chunks: [2, 2, 1].
	err := BatchMergeEntities(context.Background(), executor, "Function", rows, 2)
	if err != nil {
		t.Fatalf("BatchMergeEntities() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 3; got != want {
		t.Fatalf("executor calls = %d, want %d (chunked)", got, want)
	}
}

func TestBatchMergeEntitiesEmptyRows(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	err := BatchMergeEntities(context.Background(), executor, "Function", nil, DefaultBatchSize)
	if err != nil {
		t.Fatalf("error = %v, want nil for empty rows", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor calls = %d, want 0", len(executor.calls))
	}
}

func TestBatchMergeEntitiesRejectsInvalidLabel(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	err := BatchMergeEntities(context.Background(), executor, "bad label", []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil for invalid label")
	}
}

func TestBatchMergeEntitiesRequiresExecutor(t *testing.T) {
	t.Parallel()

	err := BatchMergeEntities(context.Background(), nil, "Function", []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "executor is required") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestBatchMergeEntitiesPropagatesError(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{errAtCall: errors.New("write failed")}
	err := BatchMergeEntities(context.Background(), executor, "Function", []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestBatchMergeEntitiesDefaultBatchSize(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1},
	}

	// Pass batchSize=0 to trigger default.
	err := BatchMergeEntities(context.Background(), executor, "Function", rows, 0)
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("executor calls = %d, want 1", len(executor.calls))
	}
}

func TestBatchMergeFiles(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchFileRow{
		{
			FilePath:     "/repo/main.go",
			Name:         "main.go",
			RelativePath: "main.go",
			Language:     "go",
			IsDependency: false,
		},
		{
			FilePath:     "/repo/lib/util.go",
			Name:         "util.go",
			RelativePath: "lib/util.go",
			Language:     "go",
			IsDependency: true,
		},
	}

	err := BatchMergeFiles(context.Background(), executor, rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("BatchMergeFiles() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MERGE (f:File {path: row.file_path})") {
		t.Fatalf("cypher missing File merge: %s", executor.calls[0].Cypher)
	}
}

func TestBatchMergeFilesEmpty(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	err := BatchMergeFiles(context.Background(), executor, nil, DefaultBatchSize)
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor calls = %d, want 0", len(executor.calls))
	}
}

func TestBatchMergeFilesRequiresExecutor(t *testing.T) {
	t.Parallel()

	err := BatchMergeFiles(context.Background(), nil, []BatchFileRow{
		{FilePath: "/f", Name: "f"},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
}

func TestBatchMergeRelationships(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchRelationshipRow{
		{
			SourceLabel: "Class",
			SourceKey:   map[string]any{"name": "Child", "path": "/repo/a.py"},
			TargetLabel: "Class",
			TargetKey:   map[string]any{"name": "Parent", "path": "/repo/b.py"},
			RelType:     "INHERITS",
		},
	}

	err := BatchMergeRelationships(context.Background(), executor, rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("BatchMergeRelationships() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MERGE (src)-[rel:INHERITS]->(tgt)") {
		t.Fatalf("cypher missing INHERITS merge: %s", executor.calls[0].Cypher)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MATCH (src:Class") {
		t.Fatalf("cypher missing source match: %s", executor.calls[0].Cypher)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MATCH (tgt:Class") {
		t.Fatalf("cypher missing target match: %s", executor.calls[0].Cypher)
	}
}

func TestBatchMergeRelationshipsWithProperties(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := []BatchRelationshipRow{
		{
			SourceLabel: "Function",
			SourceKey:   map[string]any{"name": "caller", "path": "/repo/a.go"},
			TargetLabel: "Function",
			TargetKey:   map[string]any{"name": "callee", "path": "/repo/b.go"},
			RelType:     "CALLS",
			RelProps:    map[string]any{"confidence": 0.95},
		},
	}

	err := BatchMergeRelationships(context.Background(), executor, rows, DefaultBatchSize)
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}

	if !strings.Contains(executor.calls[0].Cypher, "rel.`confidence` = row.rel_confidence") {
		t.Fatalf("cypher missing rel property SET: %s", executor.calls[0].Cypher)
	}
}

func TestBatchMergeRelationshipsEmpty(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	err := BatchMergeRelationships(context.Background(), executor, nil, DefaultBatchSize)
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor calls = %d, want 0", len(executor.calls))
	}
}

func TestBatchMergeRelationshipsRequiresExecutor(t *testing.T) {
	t.Parallel()

	err := BatchMergeRelationships(context.Background(), nil, []BatchRelationshipRow{
		{
			SourceLabel: "A",
			SourceKey:   map[string]any{"name": "a"},
			TargetLabel: "B",
			TargetKey:   map[string]any{"name": "b"},
			RelType:     "REL",
		},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
}

func TestBatchMergeRelationshipsRejectsInvalidLabels(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}

	tests := []struct {
		name        string
		sourceLabel string
		targetLabel string
		relType     string
	}{
		{"bad source", "bad label", "Target", "REL"},
		{"bad target", "Source", "bad label", "REL"},
		{"bad reltype", "Source", "Target", "bad rel"},
	}
	for _, tt := range tests {
		err := BatchMergeRelationships(context.Background(), executor, []BatchRelationshipRow{
			{
				SourceLabel: tt.sourceLabel,
				SourceKey:   map[string]any{"name": "a"},
				TargetLabel: tt.targetLabel,
				TargetKey:   map[string]any{"name": "b"},
				RelType:     tt.relType,
			},
		}, DefaultBatchSize)
		if err == nil {
			t.Errorf("%s: error = nil, want non-nil", tt.name)
		}
	}
}

func TestBatchMergeRelationshipsChunking(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	rows := make([]BatchRelationshipRow, 5)
	for i := range rows {
		rows[i] = BatchRelationshipRow{
			SourceLabel: "A",
			SourceKey:   map[string]any{"name": "a"},
			TargetLabel: "B",
			TargetKey:   map[string]any{"name": "b"},
			RelType:     "REL",
		}
	}

	err := BatchMergeRelationships(context.Background(), executor, rows, 2)
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if got, want := len(executor.calls), 3; got != want {
		t.Fatalf("executor calls = %d, want %d (chunked)", got, want)
	}
}

func TestCollectExtraKeys(t *testing.T) {
	t.Parallel()

	rows := []BatchEntityRow{
		{Extra: map[string]any{"lang": "go", "source": "code"}},
		{Extra: map[string]any{"lang": "py", "docstring": "doc"}},
		{Extra: nil},
	}
	keys := collectExtraKeys(rows)
	if len(keys) != 3 {
		t.Fatalf("len = %d, want 3", len(keys))
	}
	// Should be sorted.
	if keys[0] != "docstring" || keys[1] != "lang" || keys[2] != "source" {
		t.Fatalf("keys = %v, want [docstring lang source]", keys)
	}
}

func TestSortStringSet(t *testing.T) {
	t.Parallel()

	result := sortStringSet(map[string]struct{}{
		"zebra": {},
		"alpha": {},
		"mid":   {},
	})
	if len(result) != 3 {
		t.Fatalf("len = %d, want 3", len(result))
	}
	if result[0] != "alpha" || result[1] != "mid" || result[2] != "zebra" {
		t.Fatalf("result = %v", result)
	}
}

func TestSortStringSetEmpty(t *testing.T) {
	t.Parallel()

	result := sortStringSet(nil)
	if result != nil {
		t.Fatalf("result = %v, want nil", result)
	}
}

// TestBatchMergeEntitiesUIDErrorPropagates pins that a failing executor on
// the UID-identity path surfaces a wrapped batch uid entity merge error,
// mirroring TestBatchMergeEntitiesPropagatesError on the name-identity path.
func TestBatchMergeEntitiesUIDErrorPropagates(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{errAtCall: errors.New("uid write failed")}
	err := BatchMergeEntities(context.Background(), executor, "Function", []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1, UID: "func:n"},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "batch uid entity merge") {
		t.Fatalf("error = %q, want batch uid entity merge wrap", err.Error())
	}
}

// TestBatchMergeEntitiesRejectsInvalidExtraKey pins that an extra property
// key outside the Cypher-safe alphabet aborts the merge before any write.
func TestBatchMergeEntitiesRejectsInvalidExtraKey(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{}
	err := BatchMergeEntities(context.Background(), executor, "Function", []BatchEntityRow{
		{FilePath: "/f", Name: "n", LineNumber: 1, Extra: map[string]any{"bad key": "v"}},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil for invalid extra key")
	}
	if !strings.Contains(err.Error(), "invalid Cypher property key") {
		t.Fatalf("error = %q, want invalid Cypher property key", err.Error())
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor calls = %d, want 0", len(executor.calls))
	}
}

// TestBatchMergeFilesPropagatesError pins that a failing executor surfaces
// a wrapped batch file merge error.
func TestBatchMergeFilesPropagatesError(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{errAtCall: errors.New("file write failed")}
	err := BatchMergeFiles(context.Background(), executor, []BatchFileRow{
		{FilePath: "/f", Name: "f"},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "batch file merge") {
		t.Fatalf("error = %q, want batch file merge wrap", err.Error())
	}
}

// TestBatchMergeRelationshipsPropagatesError pins that a failing executor
// surfaces a wrapped batch relationship merge error naming the rel type.
func TestBatchMergeRelationshipsPropagatesError(t *testing.T) {
	t.Parallel()

	executor := &batchRecordingExecutor{errAtCall: errors.New("rel write failed")}
	err := BatchMergeRelationships(context.Background(), executor, []BatchRelationshipRow{
		{
			SourceLabel: "Class",
			SourceKey:   map[string]any{"name": "Child"},
			TargetLabel: "Class",
			TargetKey:   map[string]any{"name": "Parent"},
			RelType:     "INHERITS",
		},
	}, DefaultBatchSize)
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "batch relationship merge INHERITS") {
		t.Fatalf("error = %q, want batch relationship merge wrap", err.Error())
	}
}

type batchRecordingExecutor struct {
	calls     []sdkgraph.CypherStatement
	errAtCall error
}

func (r *batchRecordingExecutor) ExecuteCypher(_ context.Context, stmt sdkgraph.CypherStatement) error {
	r.calls = append(r.calls, stmt)
	if r.errAtCall != nil {
		return r.errAtCall
	}
	return nil
}

func TestCloneStringMapSemantics(t *testing.T) {
	if got := cloneStringMap(nil); got != nil {
		t.Fatalf("cloneStringMap(nil) = %v, want nil", got)
	}
	if got := cloneStringMap(map[string]string{}); got == nil || len(got) != 0 {
		t.Fatalf("cloneStringMap(empty) = %v, want non-nil empty", got)
	}
	src := map[string]string{"k": "v"}
	got := cloneStringMap(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

func TestBuildEntityMergeStatementUIDIdentity(t *testing.T) {
	t.Parallel()

	stmt, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Function",
		FilePath:   "/repo/src/main.go",
		Name:       "main",
		LineNumber: 10,
		UID:        "func:main:main.go:10",
		Extra: map[string]any{
			"lang":   "go",
			"source": "func main() {}",
		},
	})
	if err != nil {
		t.Fatalf("BuildEntityMergeStatement() error = %v, want nil", err)
	}

	if !strings.Contains(stmt.Cypher, "MERGE (n:Function {uid: $uid})") {
		t.Fatalf("Cypher missing UID identity MERGE: %s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MERGE (f)-[:CONTAINS]->(n)") {
		t.Fatalf("Cypher missing CONTAINS edge: %s", stmt.Cypher)
	}
	if stmt.Parameters["uid"] != "func:main:main.go:10" {
		t.Fatalf("uid = %v", stmt.Parameters["uid"])
	}
	if stmt.Parameters["file_path"] != "/repo/src/main.go" {
		t.Fatalf("file_path = %v", stmt.Parameters["file_path"])
	}
	if stmt.Parameters["lang"] != "go" {
		t.Fatalf("lang = %v", stmt.Parameters["lang"])
	}
}

func TestBuildEntityMergeStatementNameIdentity(t *testing.T) {
	t.Parallel()

	stmt, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Class",
		FilePath:   "/repo/src/app.py",
		Name:       "MyClass",
		LineNumber: 5,
	})
	if err != nil {
		t.Fatalf("BuildEntityMergeStatement() error = %v, want nil", err)
	}

	if !strings.Contains(stmt.Cypher, "name: $name, path: $file_path, line_number: $line_number") {
		t.Fatalf("Cypher missing name identity MERGE: %s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MERGE (n:Class") {
		t.Fatalf("Cypher missing Class label: %s", stmt.Cypher)
	}
}

func TestBuildEntityMergeStatementExtraProperties(t *testing.T) {
	t.Parallel()

	stmt, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Variable",
		FilePath:   "/repo/src/config.py",
		Name:       "MAX_RETRIES",
		LineNumber: 1,
		Extra: map[string]any{
			"lang":      "python",
			"docstring": "Maximum retry count",
			"value":     "3",
		},
	})
	if err != nil {
		t.Fatalf("BuildEntityMergeStatement() error = %v, want nil", err)
	}

	// Extra properties should be in the SET clause.
	for _, key := range []string{"docstring", "lang", "value"} {
		if !strings.Contains(stmt.Cypher, "n.`"+key+"`") {
			t.Errorf("SET clause missing property %q: %s", key, stmt.Cypher)
		}
		if _, ok := stmt.Parameters[key]; !ok {
			t.Errorf("Parameters missing key %q", key)
		}
	}
}

func TestBuildEntityMergeStatementRejectsInvalidLabel(t *testing.T) {
	t.Parallel()

	_, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Bad Label!",
		FilePath:   "/repo/test.py",
		Name:       "foo",
		LineNumber: 1,
	})
	if err == nil {
		t.Fatal("error = nil, want non-nil for invalid label")
	}
	if !strings.Contains(err.Error(), "invalid Cypher label") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestBuildEntityMergeStatementRejectsInvalidPropertyKey(t *testing.T) {
	t.Parallel()

	_, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Function",
		FilePath:   "/repo/test.py",
		Name:       "foo",
		LineNumber: 1,
		Extra: map[string]any{
			"valid_key":  "ok",
			"bad key!!!": "not ok",
		},
	})
	if err == nil {
		t.Fatal("error = nil, want non-nil for invalid property key")
	}
	if !strings.Contains(err.Error(), "invalid Cypher property key") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestBuildEntityMergeStatementRejectsEmptyFilePath(t *testing.T) {
	t.Parallel()

	_, err := BuildEntityMergeStatement(EntityProps{
		Label:      "Function",
		Name:       "foo",
		LineNumber: 1,
	})
	if err == nil {
		t.Fatal("error = nil, want non-nil for empty file_path")
	}
	if !strings.Contains(err.Error(), "file_path must not be empty") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestMergeEntityExecutesStatement(t *testing.T) {
	t.Parallel()

	executor := &entityRecordingExecutor{}
	err := MergeEntity(context.Background(), executor, EntityProps{
		Label:      "Function",
		FilePath:   "/repo/main.go",
		Name:       "main",
		LineNumber: 1,
		UID:        "func:main",
	})
	if err != nil {
		t.Fatalf("MergeEntity() error = %v, want nil", err)
	}

	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if !strings.Contains(executor.calls[0].Cypher, "MERGE (n:Function") {
		t.Fatalf("cypher missing Function MERGE: %s", executor.calls[0].Cypher)
	}
}

func TestMergeEntityRequiresExecutor(t *testing.T) {
	t.Parallel()

	err := MergeEntity(context.Background(), nil, EntityProps{
		Label:      "Function",
		FilePath:   "/repo/main.go",
		Name:       "main",
		LineNumber: 1,
	})
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "executor is required") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestMergeEntityPropagatesExecutorError(t *testing.T) {
	t.Parallel()

	executor := &entityRecordingExecutor{errAtCall: errors.New("neo4j down")}
	err := MergeEntity(context.Background(), executor, EntityProps{
		Label:      "Function",
		FilePath:   "/repo/main.go",
		Name:       "main",
		LineNumber: 1,
	})
	if err == nil {
		t.Fatal("error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "neo4j down") {
		t.Fatalf("error = %q, want propagated error", err.Error())
	}
}

func TestValidateCypherLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		label   string
		wantErr bool
	}{
		{"Function", false},
		{"K8sResource", false},
		{"_private", false},
		{"Bad Label", true},
		{"123invalid", true},
		{"label;inject", true},
		{"", true},
	}
	for _, tt := range tests {
		err := ValidateCypherLabel(tt.label)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateCypherLabel(%q) error = %v, wantErr = %v", tt.label, err, tt.wantErr)
		}
	}
}

func TestValidateCypherPropertyKeys(t *testing.T) {
	t.Parallel()

	if err := ValidateCypherPropertyKeys([]string{"name", "lang", "line_number"}); err != nil {
		t.Fatalf("error = %v for valid keys", err)
	}
	if err := ValidateCypherPropertyKeys([]string{"valid", "bad key"}); err == nil {
		t.Fatal("error = nil, want non-nil for invalid key")
	}
}

type entityRecordingExecutor struct {
	calls     []sdkgraph.CypherStatement
	errAtCall error
}

func (r *entityRecordingExecutor) ExecuteCypher(_ context.Context, stmt sdkgraph.CypherStatement) error {
	r.calls = append(r.calls, stmt)
	if r.errAtCall != nil {
		return r.errAtCall
	}
	return nil
}

func TestMaterializationScopeGenerationKey(t *testing.T) {
	t.Parallel()

	got := Materialization{
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
	}

	if want := "scope-123:generation-456"; got.ScopeGenerationKey() != want {
		t.Fatalf("Materialization.ScopeGenerationKey() = %q, want %q", got.ScopeGenerationKey(), want)
	}
}

func TestMaterializationCloneCopiesRecords(t *testing.T) {
	t.Parallel()

	original := Materialization{
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		Records: []Record{
			{
				RecordID: "node-1",
				Kind:     "repository",
				Deleted:  false,
				Attributes: map[string]string{
					"name": "eshu",
				},
			},
		},
	}

	cloned := original.Clone()
	cloned.Records[0].Attributes["name"] = "mutated"

	if got, want := original.Records[0].Attributes["name"], "eshu"; got != want {
		t.Fatalf("original record attribute = %q, want %q", got, want)
	}
}

func TestMemoryWriterStoresClone(t *testing.T) {
	t.Parallel()

	writer := &MemoryWriter{}
	got, err := writer.Write(context.Background(), Materialization{
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		Records: []Record{{
			RecordID: "node-1",
			Kind:     "repository",
			Attributes: map[string]string{
				"name": "eshu",
			},
		}},
	})
	if err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if got.RecordCount != 1 {
		t.Fatalf("Write().RecordCount = %d, want 1", got.RecordCount)
	}

	writer.Writes[0].Records[0].Attributes["name"] = "mutated"
	if got := writer.Writes[0].Records[0].Attributes["name"]; got != "mutated" {
		t.Fatalf("stored write mutation did not persist, got %q", got)
	}
}
