// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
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
	writeTreeJSON(t, fixPath, TreeFixture{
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
	})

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

func TestLoadFileFailsClosedOnDriftMissingSHAAndNilPayload(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := []byte("package p\n")
	sum := sha256.Sum256(src)
	validSHA := hex.EncodeToString(sum[:])

	t.Run("source drift", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "drift.json")
		writeFileJSON(t, p, FileFixture{SourceSHA256: validSHA, Payload: map[string]any{"lang": "go"}})
		if _, err := loadFile(p, []byte("package drifted\n")); err == nil || !strings.Contains(err.Error(), "drifted") {
			t.Fatalf("loadFile(drifted) error = %v, want drift error", err)
		}
	})

	t.Run("missing sha256", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "nosha.json")
		writeFileJSON(t, p, FileFixture{Payload: map[string]any{"lang": "go"}})
		if _, err := loadFile(p, src); err == nil || !strings.Contains(err.Error(), "missing source_sha256") {
			t.Fatalf("loadFile(missing sha) error = %v, want missing source_sha256 error", err)
		}
	})

	t.Run("nil payload", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "nilpayload.json")
		writeFileJSON(t, p, FileFixture{SourceSHA256: validSHA})
		if _, err := loadFile(p, src); err == nil || !strings.Contains(err.Error(), "nil payload") {
			t.Fatalf("loadFile(nil payload) error = %v, want nil payload error", err)
		}
	})
}

func TestLoadTreeAndFromDirFailClosedOnDriftUnrecordedAndTraversal(t *testing.T) {
	t.Parallel()

	t.Run("tree map drift", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{"a.py": "def a(): pass\n"}
		fixPath := filepath.Join(t.TempDir(), "tree.json")
		writeTreeJSON(t, fixPath, TreeFixture{
			SourceSHA256: hashTreeMap(files),
			Scope: TreeScope{Facts: []TreeFact{{
				FactKind: "file",
				Payload:  map[string]any{"relative_path": "a.py"},
			}}},
		})
		if _, err := loadTree(fixPath, map[string]string{"a.py": "def mutated(): pass\n"}, "/repo"); err == nil || !strings.Contains(err.Error(), "drifted") {
			t.Fatalf("loadTree(drifted) error = %v, want drift error", err)
		}
	})

	t.Run("unrecorded on-disk file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.py"), []byte("def a(): pass\n"), 0o600); err != nil {
			t.Fatalf("write a.py: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "extra.py"), []byte("def extra(): pass\n"), 0o600); err != nil {
			t.Fatalf("write extra.py: %v", err)
		}
		fixPath := filepath.Join(t.TempDir(), "tree.json")
		writeTreeJSON(t, fixPath, TreeFixture{
			SourceSHA256: hashTreeMap(map[string]string{"a.py": "def a(): pass\n"}),
			Scope: TreeScope{Facts: []TreeFact{{
				FactKind: "file",
				Payload:  map[string]any{"relative_path": "a.py"},
			}}},
		})
		if _, err := loadTreeFromDir(fixPath, dir, []string{".py"}, "/repo"); err == nil || !strings.Contains(err.Error(), "extra.py") {
			t.Fatalf("loadTreeFromDir(unrecorded file) error = %v, want missing extra.py error", err)
		}
	})

	t.Run("on-disk content drift", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.py"), []byte("def edited(): pass\n"), 0o600); err != nil {
			t.Fatalf("write a.py: %v", err)
		}
		fixPath := filepath.Join(t.TempDir(), "tree.json")
		writeTreeJSON(t, fixPath, TreeFixture{
			SourceSHA256: hashTreeMap(map[string]string{"a.py": "def original(): pass\n"}),
			Scope: TreeScope{Facts: []TreeFact{{
				FactKind: "file",
				Payload:  map[string]any{"relative_path": "a.py"},
			}}},
		})
		if _, err := loadTreeFromDir(fixPath, dir, []string{".py"}, "/repo"); err == nil || !strings.Contains(err.Error(), "drifted") {
			t.Fatalf("loadTreeFromDir(drifted) error = %v, want drift error", err)
		}
	})

	for _, badRel := range []string{"../escape.py", "sub/../../escape.py", "/etc/passwd", "."} {
		t.Run("path traversal "+badRel, func(t *testing.T) {
			t.Parallel()
			parent := t.TempDir()
			dir := filepath.Join(parent, "repo")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(parent, "escape.py"), []byte("secret = 1\n"), 0o600); err != nil {
				t.Fatalf("write escape.py: %v", err)
			}
			fixPath := filepath.Join(t.TempDir(), "traversal.json")
			writeTreeJSON(t, fixPath, TreeFixture{
				SourceSHA256: hashTreeMap(map[string]string{badRel: "secret = 1\n"}),
				Scope: TreeScope{Facts: []TreeFact{{
					FactKind: "file",
					Payload:  map[string]any{"relative_path": badRel},
				}}},
			})
			if _, err := loadTreeFromDir(fixPath, dir, nil, "/repo"); err == nil {
				t.Fatalf("loadTreeFromDir(%q) unexpectedly succeeded; path traversal must fail closed", badRel)
			}
		})
	}
}

// TestRecordedSampleFixturesMatchLiveSatellite always verifies the hermetic
// LoadFileFromSource round-trip and drift rejection, and when
// ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set it additionally invokes the live
// satellite binary (`record -file`) and proves the recorded fixture matches the
// live parser output through LoadFileFromSource.
func TestRecordedSampleFixturesMatchLiveSatellite(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	samplePath := filepath.Join(dir, "sample.go")
	sampleSource := "package sample\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	if err := os.WriteFile(samplePath, []byte(sampleSource), 0o600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	// Hermetic round-trip + drift check always runs (no t.Skip).
	sum := sha256.Sum256([]byte(sampleSource))
	hermeticFixture := filepath.Join(dir, "hermetic.fixture.json")
	writeFileJSON(t, hermeticFixture, FileFixture{
		SchemaVersion: "1",
		Language:      "go",
		SourceFile:    "sample.go",
		SourceSHA256:  hex.EncodeToString(sum[:]),
		Payload: map[string]any{
			"lang":      "go",
			"functions": []any{map[string]any{"name": "Add", "line_number": float64(3)}},
		},
	})
	loaded := LoadFileFromSource(t, hermeticFixture, samplePath)
	if loaded.Language != "go" {
		t.Fatalf("hermetic Language = %q, want go", loaded.Language)
	}
	if _, err := loadFile(hermeticFixture, []byte(sampleSource+"\n// mutated\n")); err == nil {
		t.Fatal("hermetic fixture accepted mutated source")
	}

	binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
	if binary == "" {
		return
	}

	liveFixture := filepath.Join(dir, "live.fixture.json")
	cmd := exec.Command(filepath.Clean(binary), "record", "-file", samplePath, "-repo-root", dir, "-out", liveFixture) // #nosec G204 -- test invokes caller-configured satellite binary path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("satellite record -file failed: %v\n%s", err, out)
	}
	live := LoadFileFromSource(t, liveFixture, samplePath)
	if live.Language != "go" {
		t.Fatalf("live satellite Language = %q, want go", live.Language)
	}
	normalized := NormalizeGoTypes(live.Payload).(map[string]any)
	fns, ok := normalized["functions"].([]map[string]any)
	if !ok || len(fns) != 1 || fns[0]["name"] != "Add" {
		t.Fatalf("live satellite functions = %#v, want [Add]", normalized["functions"])
	}
}

func writeFileJSON(t *testing.T, path string, f FileFixture) {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal FileFixture: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func writeTreeJSON(t *testing.T, path string, tree TreeFixture) {
	t.Helper()
	raw, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("marshal TreeFixture: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}
