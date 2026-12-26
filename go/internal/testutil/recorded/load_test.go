// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadFileAndFromSource(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "sample.go")
	srcBody := []byte("package p\n")
	if err := os.WriteFile(srcPath, srcBody, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	sum := sha256.Sum256(srcBody)
	fixPath := filepath.Join(dir, "sample.fixture.json")
	raw, err := json.Marshal(FileFixture{
		SchemaVersion: "1",
		Language:      "go",
		SourceFile:    "sample.go",
		SourceSHA256:  hex.EncodeToString(sum[:]),
		Payload: map[string]any{
			"functions": []any{map[string]any{"name": "F", "line_number": float64(3)}},
			"tags":      []any{"a", "b"},
		},
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	if err := os.WriteFile(fixPath, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	loaded := LoadFileFromSource(t, fixPath, srcPath)
	if loaded.Language != "go" {
		t.Fatalf("Language = %q, want go", loaded.Language)
	}
	normalized := NormalizeGoTypes(loaded.Payload).(map[string]any)
	fns, ok := normalized["functions"].([]map[string]any)
	if !ok || len(fns) != 1 || fns[0]["line_number"] != 3 {
		t.Fatalf("normalized functions = %#v, want 1 map with int line_number=3", normalized["functions"])
	}
	tags, ok := normalized["tags"].([]string)
	if !ok || !reflect.DeepEqual(tags, []string{"a", "b"}) {
		t.Fatalf("normalized tags = %#v, want []string{a, b}", normalized["tags"])
	}
}

func TestLoadTreeAndFromDirRehydratesRepoRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	files := map[string]string{
		"a.py": "def a(): pass\n",
		"b.py": "def b(): pass\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	fixPath := filepath.Join(t.TempDir(), "tree.fixture.json")
	tree := TreeFixture{
		SchemaVersion: "1",
		Language:      "git",
		SourceSHA256:  hashTreeMap(files),
		ImportsMap:    map[string][]string{"a": {"{{REPO_ROOT}}/a.py"}},
		Scope: TreeScope{
			Facts: []TreeFact{
				{
					FactKind:  "file",
					SourceURI: "{{REPO_ROOT}}/a.py",
					Payload: map[string]any{
						"relative_path":    "a.py",
						"parsed_file_data": map[string]any{"path": "{{REPO_ROOT}}/a.py"},
					},
				},
				{
					FactKind:  "file",
					SourceURI: "{{REPO_ROOT}}/b.py",
					Payload: map[string]any{
						"relative_path":    "b.py",
						"parsed_file_data": map[string]any{"path": "{{REPO_ROOT}}/b.py"},
					},
				},
			},
		},
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("marshal tree: %v", err)
	}
	if err := os.WriteFile(fixPath, raw, 0o600); err != nil {
		t.Fatalf("write tree: %v", err)
	}

	gotMap := LoadTree(t, fixPath, files, "/rehydrated")
	if got := gotMap.ImportsMap["a"][0]; got != "/rehydrated/a.py" {
		t.Fatalf("rehydrated imports_map = %q, want /rehydrated/a.py", got)
	}
	gotDir := LoadTreeFromDir(t, fixPath, dir, []string{".py"}, "/rehydrated")
	parsed := gotDir.Scope.Facts[0].Payload["parsed_file_data"].(map[string]any)
	if got := parsed["path"]; got != "/rehydrated/a.py" {
		t.Fatalf("rehydrated path = %q, want /rehydrated/a.py", got)
	}
}
