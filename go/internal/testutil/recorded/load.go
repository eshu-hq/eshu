// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
)

const repoRootPlaceholder = "{{REPO_ROOT}}"

// FileFixture mirrors the JSON document emitted by
// `eshu-collector-git-satellite record -file` plus required producer-binding
// metadata (`satellite_version`, `content_policy_digest`, `payload_sha256`)
// enforced fail-closed on every load.
type FileFixture struct {
	SchemaVersion       string         `json:"schema_version"`
	Language            string         `json:"language"`
	SourceFile          string         `json:"source_file"`
	SourceSHA256        string         `json:"source_sha256"`
	SatelliteVersion    string         `json:"satellite_version"`
	ContentPolicyDigest string         `json:"content_policy_digest"`
	PayloadSHA256       string         `json:"payload_sha256"`
	Payload             map[string]any `json:"payload"`
}

// TreeFixture mirrors the JSON document emitted by
// `eshu-collector-git-satellite record -tree`, optionally carrying the
// repository-level imports_map recorded from `collect -sdk-stdio`, plus
// required producer-binding metadata enforced fail-closed on every load.
type TreeFixture struct {
	SchemaVersion       string              `json:"schema_version"`
	Language            string              `json:"language"`
	SourceSHA256        string              `json:"source_sha256"`
	SatelliteVersion    string              `json:"satellite_version"`
	ContentPolicyDigest string              `json:"content_policy_digest"`
	PayloadSHA256       string              `json:"payload_sha256"`
	ImportsMap          map[string][]string `json:"imports_map,omitempty"`
	Scope               TreeScope           `json:"scope"`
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
	CollectorKind string `json:"collector_kind"`
	FactKind      string `json:"fact_kind"`
	StableFactKey string `json:"stable_fact_key"`
	SourceURI     string `json:"source_uri"`
	// SourceConfidence is the satellite-emitted fact envelope confidence
	// (for example "observed" from eshu-collector-git v0.3.3). Every
	// recorded tree fact must carry a non-empty value, enforced fail-closed
	// on load and bound into payload_sha256 via TreeScope.
	SourceConfidence string         `json:"source_confidence"`
	Payload          map[string]any `json:"payload"`
}

type treePayloadDigestEnvelope struct {
	ImportsMap map[string][]string `json:"imports_map,omitempty"`
	Scope      TreeScope           `json:"scope"`
}

// LoadFile reads fixturePath, verifies source_sha256, satellite_version,
// content_policy_digest, and payload_sha256 fail-closed, and returns the
// decoded FileFixture.
func LoadFile(t testing.TB, fixturePath string, source []byte) FileFixture {
	t.Helper()

	fixture, err := loadFile(fixturePath, source)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func loadFile(fixturePath string, source []byte) (FileFixture, error) {
	raw, err := os.ReadFile(fixturePath) // #nosec G304 -- test helper reading checked-in fixture path
	if err != nil {
		return FileFixture{}, fmt.Errorf("read recorded fixture %q: %w", fixturePath, err)
	}
	var fixture FileFixture
	if err := decodeStrictJSON(raw, &fixture); err != nil {
		return FileFixture{}, fmt.Errorf("unmarshal recorded fixture %q: %w", fixturePath, err)
	}
	if strings.TrimSpace(fixture.SourceSHA256) == "" {
		return FileFixture{}, fmt.Errorf("recorded fixture %q missing source_sha256", fixturePath)
	}
	sum := sha256.Sum256(source)
	gotSHA := hex.EncodeToString(sum[:])
	if gotSHA != fixture.SourceSHA256 {
		return FileFixture{}, fmt.Errorf(
			"recorded fixture %q drifted from source: source sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -file)",
			fixturePath, gotSHA, fixture.SourceSHA256,
		)
	}
	if fixture.Payload == nil {
		return FileFixture{}, fmt.Errorf("recorded fixture %q has nil payload", fixturePath)
	}
	if err := verifyProducerBinding(fixturePath, fixture.SatelliteVersion, fixture.ContentPolicyDigest, fixture.PayloadSHA256, fixture.Payload); err != nil {
		return FileFixture{}, err
	}
	return fixture, nil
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

// LoadTree reads a recorded tree fixture, verifies source_sha256,
// satellite_version, content_policy_digest, and payload_sha256 fail-closed,
// rehydrates {{REPO_ROOT}} to repoRoot, and returns the decoded TreeFixture.
func LoadTree(t testing.TB, fixturePath string, sourceFiles map[string]string, repoRoot string) TreeFixture {
	t.Helper()

	fixture, err := loadTree(fixturePath, sourceFiles, repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func loadTree(fixturePath string, sourceFiles map[string]string, repoRoot string) (TreeFixture, error) {
	fixture, err := readTreeFixture(fixturePath)
	if err != nil {
		return TreeFixture{}, err
	}
	gotSHA := hashTreeMap(sourceFiles)
	if gotSHA != fixture.SourceSHA256 {
		return TreeFixture{}, fmt.Errorf(
			"recorded tree fixture %q drifted from source: source sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -tree)",
			fixturePath, gotSHA, fixture.SourceSHA256,
		)
	}
	rehydrateTree(&fixture, repoRoot)
	return fixture, nil
}

// LoadTreeFromDir reads a recorded tree fixture against a checked-in directory
// on disk. It fails if any file in dirPath matching requiredExts is missing
// from the recorded facts, if any recorded relative_path attempts path
// traversal or escapes dirPath, or if producer binding or source_sha256 fails.
func LoadTreeFromDir(
	t testing.TB,
	fixturePath string,
	dirPath string,
	requiredExts []string,
	repoRoot string,
) TreeFixture {
	t.Helper()

	fixture, err := loadTreeFromDir(fixturePath, dirPath, requiredExts, repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func loadTreeFromDir(
	fixturePath string,
	dirPath string,
	requiredExts []string,
	repoRoot string,
) (TreeFixture, error) {
	fixture, err := readTreeFixture(fixturePath)
	if err != nil {
		return TreeFixture{}, err
	}
	recorded := make(map[string]struct{}, len(fixture.Scope.Facts))
	for _, fact := range fixture.Scope.Facts {
		if fact.FactKind != "file" {
			continue
		}
		rel, _ := fact.Payload["relative_path"].(string)
		if rel == "" {
			continue
		}
		cleanRel, err := sanitizeRelativePath(rel)
		if err != nil {
			return TreeFixture{}, fmt.Errorf("recorded tree fixture %q: %w", fixturePath, err)
		}
		recorded[cleanRel] = struct{}{}
	}
	if len(recorded) == 0 {
		return TreeFixture{}, fmt.Errorf("recorded tree fixture %q contains zero file facts", fixturePath)
	}

	var missing []string
	walkErr := filepath.Walk(dirPath, func(fullPath string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !matchesExt(fullPath, requiredExts) {
			return nil
		}
		rel, err := filepath.Rel(dirPath, fullPath)
		if err != nil {
			return fmt.Errorf("relative path for %q: %w", fullPath, err)
		}
		rel = filepath.ToSlash(rel)
		if _, ok := recorded[rel]; !ok {
			missing = append(missing, rel)
		}
		return nil
	})
	if walkErr != nil {
		return TreeFixture{}, fmt.Errorf("walk %q: %w", dirPath, walkErr)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return TreeFixture{}, fmt.Errorf(
			"source file(s) %v in %q missing from recorded fixture %q (re-record with eshu-collector-git-satellite record -tree)",
			missing, dirPath, fixturePath,
		)
	}

	rels := make([]string, 0, len(recorded))
	for rel := range recorded {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	dirFS := os.DirFS(dirPath)
	h := sha256.New()
	for _, rel := range rels {
		body, err := fs.ReadFile(dirFS, rel)
		if err != nil {
			return TreeFixture{}, fmt.Errorf("read recorded source %q in %q: %w", rel, dirPath, err)
		}
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(body)
		_, _ = h.Write([]byte{0})
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if gotSHA != fixture.SourceSHA256 {
		return TreeFixture{}, fmt.Errorf(
			"recorded tree fixture %q drifted from directory %q: dir sha256=%s fixture sha256=%s (re-record with eshu-collector-git-satellite record -tree)",
			fixturePath, dirPath, gotSHA, fixture.SourceSHA256,
		)
	}

	rehydrateTree(&fixture, repoRoot)
	return fixture, nil
}

func verifyProducerBinding(
	fixturePath string,
	satelliteVersion string,
	contentPolicyDigest string,
	wantPayloadSHA string,
	payload any,
) error {
	if strings.TrimSpace(satelliteVersion) == "" {
		return fmt.Errorf("recorded fixture %q missing satellite_version", fixturePath)
	}
	if strings.TrimSpace(contentPolicyDigest) != contentpolicy.DefaultContentStorePathPatternDigest {
		return fmt.Errorf(
			"recorded fixture %q content_policy_digest = %q, want %q (re-record against current eshu-collector-git satellite)",
			fixturePath, contentPolicyDigest, contentpolicy.DefaultContentStorePathPatternDigest,
		)
	}
	wantPayloadSHA = strings.TrimSpace(wantPayloadSHA)
	if wantPayloadSHA == "" {
		return fmt.Errorf("recorded fixture %q missing payload_sha256", fixturePath)
	}
	gotPayloadSHA, err := canonicalValueSHA256(payload)
	if err != nil {
		return fmt.Errorf("hash recorded fixture %q payload: %w", fixturePath, err)
	}
	if gotPayloadSHA != wantPayloadSHA {
		return fmt.Errorf(
			"recorded fixture %q payload tampered: got sha256=%s want sha256=%s",
			fixturePath, gotPayloadSHA, wantPayloadSHA,
		)
	}
	return nil
}

func canonicalValueSHA256(v any) (string, error) {
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal canonical payload: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalTreePayloadSHA256(importsMap map[string][]string, scope TreeScope) (string, error) {
	return canonicalValueSHA256(treePayloadDigestEnvelope{
		ImportsMap: importsMap,
		Scope:      scope,
	})
}

func sanitizeRelativePath(rel string) (string, error) {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", fmt.Errorf("absolute relative_path %q is forbidden", rel)
	}
	slashed := strings.ReplaceAll(rel, `\`, "/")
	clean := path.Clean(slashed)
	if clean == "." || !fs.ValidPath(clean) {
		return "", fmt.Errorf("invalid relative_path %q", rel)
	}
	return clean, nil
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

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON data after top-level value")
		}
		return fmt.Errorf("unexpected trailing JSON data: %w", err)
	}
	return nil
}

func readTreeFixture(fixturePath string) (TreeFixture, error) {
	raw, err := os.ReadFile(fixturePath) // #nosec G304 -- test helper reading checked-in fixture path
	if err != nil {
		return TreeFixture{}, fmt.Errorf("read recorded tree fixture %q: %w", fixturePath, err)
	}
	var fixture TreeFixture
	if err := decodeStrictJSON(raw, &fixture); err != nil {
		return TreeFixture{}, fmt.Errorf("unmarshal recorded tree fixture %q: %w", fixturePath, err)
	}
	if strings.TrimSpace(fixture.SourceSHA256) == "" {
		return TreeFixture{}, fmt.Errorf("recorded tree fixture %q missing source_sha256", fixturePath)
	}
	for i, fact := range fixture.Scope.Facts {
		if strings.TrimSpace(fact.SourceConfidence) == "" {
			return TreeFixture{}, fmt.Errorf(
				"recorded tree fixture %q fact[%d] missing source_confidence (re-record with eshu-collector-git-satellite record -tree)",
				fixturePath, i,
			)
		}
	}
	if err := verifyProducerBinding(
		fixturePath,
		fixture.SatelliteVersion,
		fixture.ContentPolicyDigest,
		fixture.PayloadSHA256,
		treePayloadDigestEnvelope{ImportsMap: fixture.ImportsMap, Scope: fixture.Scope},
	); err != nil {
		return TreeFixture{}, err
	}
	return fixture, nil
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

func matchesExt(p string, exts []string) bool {
	if len(exts) == 0 {
		return true
	}
	ext := filepath.Ext(p)
	for _, want := range exts {
		if strings.EqualFold(ext, want) {
			return true
		}
	}
	return false
}
