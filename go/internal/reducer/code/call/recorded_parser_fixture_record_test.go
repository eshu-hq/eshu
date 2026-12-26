// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var recordedFixtureUpdateMu sync.Mutex

// updateRecordedTreeFixture regenerates one committed satellite-recorded fixture
// under testdata/recorded/.
//
// Regeneration ownership and cadence:
//   - Owner: whoever modifies an inline test source tree in internal/reducer/code/call
//     (caught immediately by source_sha256 drift) or bumps the pinned
//     ghcr.io/eshu-hq/eshu-collector-git satellite version in Dockerfile.
//   - Command:
//     ESHU_UPDATE_RECORDED_FIXTURES=1 \
//     ESHU_COLLECTOR_GIT_SATELLITE_BINARY=/path/to/eshu-collector-git-satellite \
//     go test -count=1 ./internal/reducer/code/call/...
func updateRecordedTreeFixture(
	repoRoot, sourceSHA, fixturePath string,
	needImportsMap, needIndexSource bool,
) (recordedTreeFixture, error) {
	recordedFixtureUpdateMu.Lock()
	defer recordedFixtureUpdateMu.Unlock()

	binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
	if binary == "" {
		return recordedTreeFixture{}, fmt.Errorf("ESHU_UPDATE_RECORDED_FIXTURES=1 requires ESHU_COLLECTOR_GIT_SATELLITE_BINARY")
	}
	fixture, err := readVerifiedTreeFixture(fixturePath, sourceSHA)
	if err != nil {
		files, recErr := recordTreeWithSatellite(binary, repoRoot)
		if recErr != nil {
			return recordedTreeFixture{}, recErr
		}
		fixture = recordedTreeFixture{
			SchemaVersion: "1",
			Recorder:      "eshu-collector-git-satellite",
			SourceSHA256:  sourceSHA,
			Files:         files,
		}
	}
	if (needImportsMap && fixture.ImportsMap == nil) || (needIndexSource && len(fixture.FilesIndexSource) == 0) {
		importsMap, indexFiles, collectErr := collectWithSatellite(binary, repoRoot)
		if collectErr != nil {
			return recordedTreeFixture{}, collectErr
		}
		if needImportsMap {
			if importsMap == nil {
				importsMap = map[string][]string{}
			}
			fixture.ImportsMap = importsMap
		}
		if needIndexSource {
			fixture.FilesIndexSource = indexFiles
		}
	}
	if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
		return recordedTreeFixture{}, fmt.Errorf("mkdir %q: %w", filepath.Dir(fixturePath), err)
	}
	encoded, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		return recordedTreeFixture{}, fmt.Errorf("encode recorded fixture %q: %w", fixturePath, err)
	}
	if err := os.WriteFile(fixturePath, append(encoded, '\n'), 0o644); err != nil {
		return recordedTreeFixture{}, fmt.Errorf("write recorded fixture %q: %w", fixturePath, err)
	}
	return fixture, nil
}

func recordTreeWithSatellite(binary, repoRoot string) (map[string]map[string]any, error) {
	// #nosec G204 -- explicit test fixture regeneration via operator-provided satellite binary path
	cmd := exec.Command(
		binary, "record",
		"-tree", repoRoot,
		"-repo-id", "repository:r_fixture00",
		"-scope-id", "parserfixture:local",
		"-repo-root", repoRoot,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("satellite record -tree failed: %w (stderr=%s)", err, strings.TrimSpace(stderr.String()))
	}
	var recorded struct {
		Scope struct {
			Facts []struct {
				FactKind string         `json:"fact_kind"`
				Payload  map[string]any `json:"payload"`
			} `json:"facts"`
		} `json:"scope"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &recorded); err != nil {
		return nil, fmt.Errorf("decode satellite record -tree output: %w", err)
	}
	prefixes := collectPathPrefixes(repoRoot)
	files := make(map[string]map[string]any, len(recorded.Scope.Facts))
	for _, f := range recorded.Scope.Facts {
		if f.FactKind != "file" {
			continue
		}
		rel, _ := f.Payload["relative_path"].(string)
		pfd, ok := f.Payload["parsed_file_data"].(map[string]any)
		if rel == "" || !ok {
			continue
		}
		if rp, _ := pfd["repo_path"].(string); rp != "" {
			prefixes = append(prefixes, rp)
		}
		files[filepath.ToSlash(rel)] = pfd
	}
	prefixes = dedupeLongestFirst(prefixes)
	for rel, pfd := range files {
		files[rel] = sanitizeRecordedMap(pfd, prefixes)
	}
	return files, nil
}

func collectWithSatellite(binary, repoRoot string) (map[string][]string, map[string]map[string]any, error) {
	reqPayload := map[string]any{
		"protocol_version": "collector-sdk/v1alpha4",
		"claim": map[string]any{
			"component_id": "dev.eshu.collector.git", "instance_id": "collector-git",
			"collector_kind": "git", "source_system": "git",
			"scope":         map[string]any{"id": "parserfixture:local", "kind": "repository"},
			"source_run_id": "fixture-gen-1", "generation_id": "fixture-gen-1",
			"work_item_id": "fixture-gen-1", "fencing_token": "1", "attempt": 1,
			"deadline": "2030-01-01T00:00:00Z", "config_handle": "gitsatellite:stdin",
		},
		"contract": map[string]any{
			"protocol_version": "collector-sdk/v1alpha4",
			"facts": []map[string]any{
				{"kind": "repository", "schema_versions": []string{"1.0.0"}, "source_confidence": []string{"observed"}},
				{"kind": "file", "schema_versions": []string{"1.0.0"}, "source_confidence": []string{"observed"}, "tombstone_allowed": true},
			},
		},
		"config": map[string]any{"repo_path": repoRoot, "filesystem_root": repoRoot},
	}
	stdinBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, nil, fmt.Errorf("encode collect request: %w", err)
	}
	// #nosec G204 -- explicit test fixture regeneration via operator-provided satellite binary path
	cmd := exec.Command(binary, "collect", "-sdk-stdio")
	cmd.Stdin = bytes.NewReader(stdinBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("satellite collect failed: %w (stderr=%s)", err, strings.TrimSpace(stderr.String()))
	}

	prefixes := collectPathPrefixes(repoRoot)
	var rawImports map[string][]string
	files := make(map[string]map[string]any)
	scanner := bufio.NewScanner(&stdout)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		var frame struct {
			Type string `json:"type"`
			Fact struct {
				Kind    string         `json:"kind"`
				Payload map[string]any `json:"payload"`
			} `json:"fact"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.Type != "fact" {
			continue
		}
		switch frame.Fact.Kind {
		case "repository":
			if lp, _ := frame.Fact.Payload["local_path"].(string); lp != "" {
				prefixes = append(prefixes, lp, "/private"+lp)
			}
			if im, ok := frame.Fact.Payload["imports_map"].(map[string]any); ok {
				rawImports = make(map[string][]string, len(im))
				for sym, v := range im {
					for _, item := range toAnySlice(v) {
						if s, ok := item.(string); ok {
							rawImports[sym] = append(rawImports[sym], s)
						}
					}
				}
			}
		case "file":
			rel, _ := frame.Fact.Payload["relative_path"].(string)
			pfd, ok := frame.Fact.Payload["parsed_file_data"].(map[string]any)
			if rel != "" && ok {
				if rp, _ := pfd["repo_path"].(string); rp != "" {
					prefixes = append(prefixes, rp)
				}
				files[filepath.ToSlash(rel)] = pfd
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("scan satellite collect output: %w", err)
	}
	prefixes = dedupeLongestFirst(prefixes)
	for rel, pfd := range files {
		files[rel] = sanitizeRecordedMap(pfd, prefixes)
	}
	var importsMap map[string][]string
	if rawImports != nil {
		importsMap = make(map[string][]string, len(rawImports))
		for sym, entries := range rawImports {
			out := make([]string, 0, len(entries))
			for _, entry := range entries {
				out = append(out, filepath.ToSlash(replacePrefixes(entry, prefixes)))
			}
			sort.Strings(out)
			importsMap[sym] = out
		}
	}
	return importsMap, files, nil
}

func toAnySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func collectPathPrefixes(repoRoot string) []string {
	prefixes := []string{repoRoot}
	if resolved, err := filepath.EvalSymlinks(repoRoot); err == nil && resolved != "" {
		prefixes = append(prefixes, resolved)
	}
	return prefixes
}

func dedupeLongestFirst(prefixes []string) []string {
	seen := make(map[string]struct{}, len(prefixes))
	var out []string
	for _, p := range prefixes {
		if cleaned := strings.TrimRight(p, "/"); cleaned != "" {
			if _, ok := seen[cleaned]; !ok {
				seen[cleaned] = struct{}{}
				out = append(out, cleaned)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func replacePrefixes(value string, prefixes []string) string {
	for _, p := range prefixes {
		if strings.Contains(value, p) {
			value = strings.ReplaceAll(value, p, "{{REPO_ROOT}}")
		}
	}
	return value
}

func sanitizeRecordedMap(in map[string]any, prefixes []string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = sanitizeRecordedValue(v, prefixes)
	}
	return out
}

func sanitizeRecordedValue(v any, prefixes []string) any {
	switch typed := v.(type) {
	case string:
		return replacePrefixes(typed, prefixes)
	case map[string]any:
		return sanitizeRecordedMap(typed, prefixes)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeRecordedValue(item, prefixes)
		}
		return out
	default:
		return v
	}
}
