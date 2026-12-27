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

	"github.com/eshu-hq/eshu/go/internal/contentpolicy"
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

	t.Run("payload tampered", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "tampered.json")
		writeFileJSON(t, p, FileFixture{
			SourceSHA256:  validSHA,
			PayloadSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
			Payload:       map[string]any{"lang": "go"},
		})
		if _, err := loadFile(p, src); err == nil || !strings.Contains(err.Error(), "payload tampered") {
			t.Fatalf("loadFile(tampered payload) error = %v, want payload tampered error", err)
		}
	})

	t.Run("content policy digest mismatch", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(dir, "badpolicy.json")
		writeFileJSON(t, p, FileFixture{
			SourceSHA256:        validSHA,
			ContentPolicyDigest: "deadbeef",
			Payload:             map[string]any{"lang": "go"},
		})
		if _, err := loadFile(p, src); err == nil || !strings.Contains(err.Error(), "content_policy_digest") {
			t.Fatalf("loadFile(bad policy digest) error = %v, want content_policy_digest error", err)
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

// TestRecordedSampleFixturesMatchLiveSatellite always verifies the committed
// paired fixture (testdata/sample.go + testdata/sample.recorded.json) through
// LoadFileFromSource (checking source_sha256, content_policy_digest, and
// payload_sha256) plus mutated-source rejection. When
// ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set (wired in CI e2e-tests.yml), it
// additionally verifies `<binary> version --json` matches
// contentpolicy.DefaultContentStorePathPatternDigest and asserts `<binary>
// record -file` reproduces a payload reflect.DeepEqual to the committed fixture.
func TestRecordedSampleFixturesMatchLiveSatellite(t *testing.T) {
	t.Parallel()

	const (
		samplePath    = "testdata/sample.go"
		committedPath = "testdata/sample.recorded.json"
	)

	// Hermetic round-trip + producer/payload integrity checks always run (no t.Skip).
	committed := LoadFileFromSource(t, committedPath, samplePath)
	if committed.Language != "go" {
		t.Fatalf("committed Language = %q, want go", committed.Language)
	}
	if committed.SatelliteVersion == "" || committed.ContentPolicyDigest == "" || committed.PayloadSHA256 == "" {
		t.Fatalf("committed fixture missing producer metadata: version=%q policy=%q payload_sha=%q",
			committed.SatelliteVersion, committed.ContentPolicyDigest, committed.PayloadSHA256)
	}
	srcBytes, err := os.ReadFile("testdata/sample.go")
	if err != nil {
		t.Fatalf("read %q: %v", samplePath, err)
	}
	if _, err := loadFile(committedPath, append(srcBytes, []byte("\n// mutated\n")...)); err == nil {
		t.Fatal("committed fixture accepted mutated source")
	}

	binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
	if binary == "" {
		return
	}
	cleanBin := filepath.Clean(binary)

	verOut, err := exec.Command(cleanBin, "version", "--json").CombinedOutput() // #nosec G204 -- test invokes caller-configured satellite binary path
	if err != nil {
		t.Fatalf("satellite version --json failed: %v\n%s", err, verOut)
	}
	var verInfo struct {
		Version             string `json:"version"`
		ContentPolicyDigest string `json:"content_policy_digest"`
	}
	if err := json.Unmarshal(verOut, &verInfo); err != nil {
		t.Fatalf("unmarshal satellite version --json: %v", err)
	}
	if verInfo.ContentPolicyDigest != contentpolicy.DefaultContentStorePathPatternDigest {
		t.Fatalf("live satellite content_policy_digest = %q, want %q",
			verInfo.ContentPolicyDigest, contentpolicy.DefaultContentStorePathPatternDigest)
	}
	if verInfo.Version != committed.SatelliteVersion {
		t.Fatalf("live satellite version = %q, want committed %q", verInfo.Version, committed.SatelliteVersion)
	}

	absTestdata, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatalf("filepath.Abs(testdata): %v", err)
	}
	absSample := filepath.Join(absTestdata, "sample.go")
	liveFixture := filepath.Join(t.TempDir(), "live.fixture.json")
	cmd := exec.Command(cleanBin, "record", "-file", absSample, "-repo-root", absTestdata, "-out", liveFixture) // #nosec G204 -- test invokes caller-configured satellite binary path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("satellite record -file failed: %v\n%s", err, out)
	}
	live := LoadFileFromSource(t, liveFixture, absSample)
	if live.Language != committed.Language {
		t.Fatalf("live satellite Language = %q, want %q", live.Language, committed.Language)
	}
	livePayload := normalizeForLiveCompare(live.Payload, absTestdata)
	wantPayload := normalizeForLiveCompare(committed.Payload, absTestdata)
	if !reflect.DeepEqual(livePayload, wantPayload) {
		t.Fatalf("live satellite payload diverged from committed %q:\ngot:  %#v\nwant: %#v",
			committedPath, livePayload, wantPayload)
	}
}

func normalizeForLiveCompare(v any, root string) any {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	var walk func(any) any
	walk = func(node any) any {
		switch typed := node.(type) {
		case string:
			s := strings.ReplaceAll(typed, realRoot, repoRootPlaceholder)
			return strings.ReplaceAll(s, root, repoRootPlaceholder)
		case map[string]any:
			out := make(map[string]any, len(typed))
			for k, val := range typed {
				out[k] = walk(val)
			}
			// fingerprint_stats.micros_total is wall-clock parse timing and varies per run.
			if stats, ok := out["fingerprint_stats"].(map[string]any); ok {
				stats["micros_total"] = float64(0)
			}
			return out
		case []any:
			out := make([]any, len(typed))
			for i, val := range typed {
				out[i] = walk(val)
			}
			return out
		default:
			return node
		}
	}
	return walk(v)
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
