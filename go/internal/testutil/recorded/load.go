// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const repoRootPlaceholder = "{{REPO_ROOT}}"

// FileFixture mirrors the JSON document emitted by
// `eshu-collector-git-satellite record -file`.
type FileFixture struct {
	SchemaVersion string         `json:"schema_version"`
	Language      string         `json:"language"`
	SourceFile    string         `json:"source_file"`
	SourceSHA256  string         `json:"source_sha256"`
	Payload       map[string]any `json:"payload"`
}

// TreeFixture mirrors the JSON document emitted by
// `eshu-collector-git-satellite record -tree`, optionally carrying the
// repository-level imports_map recorded from `collect -sdk-stdio`.
type TreeFixture struct {
	SchemaVersion string              `json:"schema_version"`
	Language      string              `json:"language"`
	SourceSHA256  string              `json:"source_sha256"`
	ImportsMap    map[string][]string `json:"imports_map,omitempty"`
	Scope         TreeScope           `json:"scope"`
}

// TreeScope is the recorded scope envelope inside a TreeFixture.
type TreeScope struct {
	ScopeID       string     `json:"scope_id"`
	SourceSystem  string     `json:"source_system"`
	ScopeKind     string     `json:"scope_kind"`
	CollectorKind string     `json:"collector_kind"`
	GenerationID  string     `json:"generation_id"`
	ObservedAt    string     `json:"observed_at"`
	RepoID        string     `json:"repo_id"`
	Facts         []TreeFact `json:"facts"`
}

// TreeFact is one recorded fact inside TreeScope.Facts.
type TreeFact struct {
	CollectorKind string         `json:"collector_kind"`
	FactKind      string         `json:"fact_kind"`
	StableFactKey string         `json:"stable_fact_key"`
	SourceURI     string         `json:"source_uri"`
	Payload       map[string]any `json:"payload"`
}

// LoadFile reads fixturePath, verifies that sha256(source) matches
// fixture.SourceSHA256, and returns the decoded FileFixture.
func LoadFile(t testing.TB, fixturePath string, source []byte) FileFixture {
	t.Helper()

	raw, err := os.ReadFile(fixturePath) // #nosec G304 -- test helper reading checked-in fixture path
	if err != nil {
		t.Fatalf("read recorded fixture %q: %v", fixturePath, err)
	}
	var fixture FileFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded fixture %q: %v", fixturePath, err)
	}
	if strings.TrimSpace(fixture.SourceSHA256) == "" {
		t.Fatalf("recorded fixture %q missing source_sha256", fixturePath)
	}
	sum := sha256.Sum256(source)
	gotSHA := hex.EncodeToString(sum[:])
	if gotSHA != fixture.SourceSHA256 {
		t.Fatalf("recorded fixture %q drifted from source: source sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -file)",
			fixturePath, gotSHA, fixture.SourceSHA256)
	}
	if fixture.Payload == nil {
		t.Fatalf("recorded fixture %q has nil payload", fixturePath)
	}
	return fixture
}

// LoadFileFromSource reads sourcePath from disk and verifies fixturePath
// against its exact bytes via LoadFile.
func LoadFileFromSource(t testing.TB, fixturePath, sourcePath string) FileFixture {
	t.Helper()

	source, err := os.ReadFile(sourcePath) // #nosec G304 -- test helper reading checked-in source path
	if err != nil {
		t.Fatalf("read source fixture %q: %v", sourcePath, err)
	}
	return LoadFile(t, fixturePath, source)
}

// LoadTree reads a recorded tree fixture, verifies its source_sha256 against
// the canonical path\x00body\x00 digest of sourceFiles, rehydrates
// {{REPO_ROOT}} to repoRoot, and returns the decoded TreeFixture.
func LoadTree(t testing.TB, fixturePath string, sourceFiles map[string]string, repoRoot string) TreeFixture {
	t.Helper()

	fixture := readTreeFixture(t, fixturePath)
	gotSHA := hashTreeMap(sourceFiles)
	if gotSHA != fixture.SourceSHA256 {
		t.Fatalf("recorded tree fixture %q drifted from source: source sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -tree)",
			fixturePath, gotSHA, fixture.SourceSHA256)
	}
	rehydrateTree(&fixture, repoRoot)
	return fixture
}

// LoadTreeFromDir reads a recorded tree fixture against a checked-in directory
// on disk. It fails if any file in dirPath matching requiredExts is missing
// from the recorded facts or if any recorded file's bytes drift from
// fixture.SourceSHA256.
func LoadTreeFromDir(
	t testing.TB,
	fixturePath string,
	dirPath string,
	requiredExts []string,
	repoRoot string,
) TreeFixture {
	t.Helper()

	fixture := readTreeFixture(t, fixturePath)
	recorded := make(map[string]struct{}, len(fixture.Scope.Facts))
	for _, fact := range fixture.Scope.Facts {
		if fact.FactKind != "file" {
			continue
		}
		rel, _ := fact.Payload["relative_path"].(string)
		if rel != "" {
			recorded[filepath.ToSlash(rel)] = struct{}{}
		}
	}
	if len(recorded) == 0 {
		t.Fatalf("recorded tree fixture %q contains zero file facts", fixturePath)
	}

	walkErr := filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if !matchesExt(path, requiredExts) {
			return nil
		}
		rel, err := filepath.Rel(dirPath, path)
		if err != nil {
			return fmt.Errorf("relative path for %q: %w", path, err)
		}
		rel = filepath.ToSlash(rel)
		if _, ok := recorded[rel]; !ok {
			t.Errorf("source file %q in %q is missing from recorded fixture %q (re-record with eshu-collector-git-satellite record -tree)",
				rel, dirPath, fixturePath)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %q: %v", dirPath, walkErr)
	}

	rels := make([]string, 0, len(recorded))
	for rel := range recorded {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	h := sha256.New()
	for _, rel := range rels {
		body, err := os.ReadFile(filepath.Join(dirPath, filepath.FromSlash(rel))) // #nosec G304 -- verified relative path inside checked-in dirPath
		if err != nil {
			t.Fatalf("read recorded source %q in %q: %v", rel, dirPath, err)
		}
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(body)
		_, _ = h.Write([]byte{0})
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if gotSHA != fixture.SourceSHA256 {
		t.Fatalf("recorded tree fixture %q drifted from directory %q: dir sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -tree)",
			fixturePath, dirPath, gotSHA, fixture.SourceSHA256)
	}

	rehydrateTree(&fixture, repoRoot)
	return fixture
}

// NormalizeGoTypes recursively normalizes JSON-decoded maps, slices, and
// integral numbers into the in-memory Go shapes produced by the parser
// ([]map[string]any, []string, int) for tests that inspect typed slices.
func NormalizeGoTypes(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[k] = NormalizeGoTypes(val)
		}
		return out
	case []any:
		return normalizeSlice(typed)
	case float64:
		if !math.IsNaN(typed) && !math.IsInf(typed, 0) && math.Trunc(typed) == typed &&
			typed >= float64(math.MinInt) && typed <= float64(math.MaxInt) {
			return int(typed)
		}
		return typed
	default:
		return v
	}
}

func normalizeSlice(items []any) any {
	if len(items) == 0 {
		return items
	}
	allMaps := true
	allStrings := true
	for _, item := range items {
		if _, ok := item.(map[string]any); !ok {
			allMaps = false
		}
		if _, ok := item.(string); !ok {
			allStrings = false
		}
	}
	if allMaps {
		out := make([]map[string]any, len(items))
		for i, item := range items {
			out[i] = NormalizeGoTypes(item).(map[string]any)
		}
		return out
	}
	if allStrings {
		out := make([]string, len(items))
		for i, item := range items {
			out[i] = item.(string)
		}
		return out
	}
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = NormalizeGoTypes(item)
	}
	return out
}

func readTreeFixture(t testing.TB, fixturePath string) TreeFixture {
	t.Helper()

	raw, err := os.ReadFile(fixturePath) // #nosec G304 -- test helper reading checked-in fixture path
	if err != nil {
		t.Fatalf("read recorded tree fixture %q: %v", fixturePath, err)
	}
	var fixture TreeFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded tree fixture %q: %v", fixturePath, err)
	}
	if strings.TrimSpace(fixture.SourceSHA256) == "" {
		t.Fatalf("recorded tree fixture %q missing source_sha256", fixturePath)
	}
	return fixture
}

func hashTreeMap(files map[string]string) string {
	keys := make([]string, 0, len(files))
	for rel := range files {
		keys = append(keys, filepath.ToSlash(rel))
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, rel := range keys {
		body := files[rel]
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(body))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func rehydrateTree(fixture *TreeFixture, repoRoot string) {
	if repoRoot == "" {
		return
	}
	root := strings.TrimRight(repoRoot, "/")
	for k, paths := range fixture.ImportsMap {
		replaced := make([]string, len(paths))
		for i, p := range paths {
			replaced[i] = strings.ReplaceAll(p, repoRootPlaceholder, root)
		}
		fixture.ImportsMap[k] = replaced
	}
	for i := range fixture.Scope.Facts {
		fixture.Scope.Facts[i].SourceURI = strings.ReplaceAll(fixture.Scope.Facts[i].SourceURI, repoRootPlaceholder, root)
		if replaced, ok := replacePlaceholders(fixture.Scope.Facts[i].Payload, root).(map[string]any); ok {
			fixture.Scope.Facts[i].Payload = replaced
		}
	}
}

func replacePlaceholders(v any, root string) any {
	switch typed := v.(type) {
	case string:
		return strings.ReplaceAll(typed, repoRootPlaceholder, root)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[k] = replacePlaceholders(val, root)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, val := range typed {
			out[i] = replacePlaceholders(val, root)
		}
		return out
	default:
		return v
	}
}

func matchesExt(path string, exts []string) bool {
	if len(exts) == 0 {
		return true
	}
	ext := filepath.Ext(path)
	for _, want := range exts {
		if strings.EqualFold(ext, want) {
			return true
		}
	}
	return false
}
