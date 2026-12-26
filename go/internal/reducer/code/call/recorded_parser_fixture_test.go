// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const recordedFixturesDir = "testdata/recorded"

const recordedFixtureRegenHint = "regenerate with ESHU_UPDATE_RECORDED_FIXTURES=1 " +
	"ESHU_COLLECTOR_GIT_SATELLITE_BINARY=/path/to/eshu-collector-git-satellite " +
	"go test -count=1 ./internal/reducer/code/call/..."

type recordedParseOptions struct {
	IndexSource bool
}

type recordedTreeFixture struct {
	SchemaVersion    string                    `json:"schema_version"`
	Recorder         string                    `json:"recorder"`
	SourceSHA256     string                    `json:"source_sha256"`
	Files            map[string]map[string]any `json:"files"`
	FilesIndexSource map[string]map[string]any `json:"files_index_source,omitempty"`
	ImportsMap       map[string][]string       `json:"imports_map,omitempty"`
}

type recordedParserEngine struct {
	t *testing.T
}

func newRecordedParserEngine(t *testing.T) *recordedParserEngine {
	t.Helper()
	return &recordedParserEngine{t: t}
}

func (e *recordedParserEngine) PreScanRepositoryPaths(repoRoot string, paths []string) (map[string][]string, error) {
	e.t.Helper()
	fixture, err := loadOrRecordTreeFixture(repoRoot, true, false)
	if err != nil {
		return nil, err
	}
	if fixture.ImportsMap == nil {
		return nil, fmt.Errorf("recorded fixture missing imports_map (%s)", recordedFixtureRegenHint)
	}
	allowed := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if rel, relErr := filepath.Rel(repoRoot, p); relErr == nil {
			allowed[filepath.ToSlash(rel)] = struct{}{}
		}
	}
	expanded := make(map[string][]string, len(fixture.ImportsMap))
	for sym, entries := range fixture.ImportsMap {
		var out []string
		for _, entry := range entries {
			rel := strings.TrimPrefix(entry, "{{REPO_ROOT}}/")
			if len(allowed) > 0 {
				if _, ok := allowed[rel]; !ok {
					continue
				}
			}
			out = append(out, filepath.Join(repoRoot, filepath.FromSlash(rel)))
		}
		if len(out) > 0 {
			expanded[sym] = out
		}
	}
	return expanded, nil
}

func (e *recordedParserEngine) ParsePath(
	repoRoot string,
	filePath string,
	_ bool,
	opts recordedParseOptions,
) (map[string]any, error) {
	e.t.Helper()
	rel, err := filepath.Rel(repoRoot, filePath)
	if err != nil {
		return nil, fmt.Errorf("relative path for %q under %q: %w", filePath, repoRoot, err)
	}
	relSlash := filepath.ToSlash(rel)
	fixture, err := loadOrRecordTreeFixture(repoRoot, false, opts.IndexSource)
	if err != nil {
		return nil, err
	}
	raw := fixture.Files[relSlash]
	if opts.IndexSource {
		raw = fixture.FilesIndexSource[relSlash]
	}
	if raw == nil {
		return nil, fmt.Errorf("recorded fixture missing file %q (index_source=%v) (%s)", relSlash, opts.IndexSource, recordedFixtureRegenHint)
	}
	return cloneAndNormalizeRecordedPayload(raw, repoRoot), nil
}

func hashRecordedRepoTree(repoRoot string) (string, error) {
	var relPaths []string
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %q: %w", repoRoot, err)
	}
	sort.Strings(relPaths)
	h := sha256.New()
	for _, rel := range relPaths {
		data, readErr := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if readErr != nil {
			return "", fmt.Errorf("read %q: %w", rel, readErr)
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(data))))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func loadOrRecordTreeFixture(repoRoot string, needImportsMap, needIndexSource bool) (recordedTreeFixture, error) {
	sourceSHA, err := hashRecordedRepoTree(repoRoot)
	if err != nil {
		return recordedTreeFixture{}, err
	}
	fixturePath := filepath.Join(recordedFixturesDir, sourceSHA[:16]+".json")
	if os.Getenv("ESHU_UPDATE_RECORDED_FIXTURES") == "1" {
		return updateRecordedTreeFixture(repoRoot, sourceSHA, fixturePath, needImportsMap, needIndexSource)
	}
	return readVerifiedTreeFixture(fixturePath, sourceSHA)
}

func readVerifiedTreeFixture(fixturePath, wantSHA string) (recordedTreeFixture, error) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		return recordedTreeFixture{}, fmt.Errorf("read recorded fixture %q: %w (%s)", fixturePath, err, recordedFixtureRegenHint)
	}
	var fixture recordedTreeFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return recordedTreeFixture{}, fmt.Errorf("decode recorded fixture %q: %w", fixturePath, err)
	}
	if fixture.SourceSHA256 != wantSHA {
		return recordedTreeFixture{}, fmt.Errorf(
			"recorded fixture %q source_sha256 mismatch: fixture=%q source=%q (%s)",
			fixturePath, fixture.SourceSHA256, wantSHA, recordedFixtureRegenHint,
		)
	}
	return fixture, nil
}

var recordedMapSliceBuckets = map[string]bool{
	"annotations": true, "classes": true, "components": true, "enums": true,
	"function_calls": true, "functions": true, "imports": true, "interfaces": true,
	"modules": true, "route_entries": true, "traits": true, "type_aliases": true,
	"variables": true,
}

func cloneAndNormalizeRecordedPayload(in map[string]any, repoRoot string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if slice, ok := v.([]any); ok {
			if maps, okMaps := cloneAsMapSlice(slice, repoRoot, recordedMapSliceBuckets[k]); okMaps {
				out[k] = maps
				continue
			}
		}
		out[k] = cloneRecordedValue(v, repoRoot)
	}
	return out
}

func cloneAsMapSlice(items []any, repoRoot string, allowEmpty bool) ([]map[string]any, bool) {
	if len(items) == 0 {
		if allowEmpty {
			return []map[string]any{}, true
		}
		return nil, false
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		out = append(out, cloneRecordedMap(m, repoRoot))
	}
	return out, true
}

func cloneRecordedMap(in map[string]any, repoRoot string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneRecordedValue(v, repoRoot)
	}
	return out
}

func cloneRecordedValue(v any, repoRoot string) any {
	switch typed := v.(type) {
	case string:
		return strings.ReplaceAll(typed, "{{REPO_ROOT}}", repoRoot)
	case map[string]any:
		return cloneRecordedMap(typed, repoRoot)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneRecordedValue(item, repoRoot)
		}
		return out
	default:
		return v
	}
}

func TestReadVerifiedTreeFixtureFailsClosedOnSourceDrift(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fixturePath := filepath.Join(tmp, "fixture.json")
	raw := `{"schema_version":"1","recorder":"eshu-collector-git-satellite","source_sha256":"aaaa","files":{}}`
	if err := os.WriteFile(fixturePath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := readVerifiedTreeFixture(fixturePath, "bbbb"); err == nil || !strings.Contains(err.Error(), "source_sha256 mismatch") {
		t.Fatalf("readVerifiedTreeFixture(mismatch) err = %v, want source_sha256 mismatch", err)
	}
	if _, err := readVerifiedTreeFixture(filepath.Join(tmp, "missing.json"), "bbbb"); err == nil {
		t.Fatal("readVerifiedTreeFixture(missing) err = nil, want error")
	}
}
