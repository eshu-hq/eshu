// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialization

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// Java's framework_routes.go/spring_routes.go emit route_entries with a bare
// method-name handler (route.handler = name), not a "Class.method" qualified
// name like Scala or PHP. The three positive-path tests below load recorded
// eshu-collector-git-satellite outputs for the real on-disk java_comprehensive
// route fixtures (verified fail-closed by source_sha256 against the committed
// Java files) and round-trip the payload through encoding/json before feeding
// it to the reducer. That round-trip matches the Postgres JSONB shape
// production hits. Driving these tests from real satellite recordings closes
// the parser-to-reducer continuity gap flagged on #5333 without pulling cgo
// parser dependencies into reducer tests.

type recordedSingleFileFixture struct {
	Language      string         `json:"language"`
	Payload       map[string]any `json:"payload"`
	SchemaVersion string         `json:"schema_version"`
	SourceFile    string         `json:"source_file"`
	SourceSHA256  string         `json:"source_sha256"`
}

// javaRouteFixtureRepoRoot returns the java_comprehensive ecosystem fixture
// root shared with the Java route fixture suite.
func javaRouteFixtureRepoRoot(t *testing.T) string {
	t.Helper()
	// go test executes with cwd = <repoRoot>/go/internal/reducer/code/call/materialization.
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "..", "..", "tests", "fixtures", "ecosystems", "java_comprehensive"))
	if err != nil {
		t.Fatalf("resolve java_comprehensive fixture root: %v", err)
	}
	return root
}

// parseJavaRouteFixtureFile loads the satellite-recorded payload for one
// java_comprehensive route fixture file, verifying its source_sha256 against
// the real on-disk Java file (failing closed on drift), and returns its
// parsed_file_data payload plus the relative path the reducer's file envelope
// must carry.
func parseJavaRouteFixtureFile(t *testing.T, relPath string) (map[string]any, string) {
	t.Helper()
	repoRoot := javaRouteFixtureRepoRoot(t)
	sourcePath := filepath.Join(repoRoot, relPath)
	fixtureName := filepath.Base(relPath) + ".json"
	payload, err := loadRecordedJavaRouteFixture(repoRoot, relPath, "testdata/recorded", fixtureName, os.Getenv("ESHU_UPDATE_RECORDED_FIXTURES") == "1")
	if err != nil {
		t.Fatalf("loadRecordedJavaRouteFixture(%q) error = %v", relPath, err)
	}
	return payload, reducerTestRelativePath(t, repoRoot, sourcePath)
}

func loadRecordedJavaRouteFixture(repoRoot, relSourcePath, fixtureDir, fixtureName string, allowUpdate bool) (map[string]any, error) {
	sourceBytes, err := fs.ReadFile(os.DirFS(repoRoot), filepath.ToSlash(relSourcePath))
	if err != nil {
		return nil, fmt.Errorf("read source %q under %q: %w", relSourcePath, repoRoot, err)
	}
	sum := sha256.Sum256(sourceBytes)
	wantSHA := hex.EncodeToString(sum[:])

	if allowUpdate {
		binary := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY"))
		if binary == "" {
			return nil, fmt.Errorf("ESHU_UPDATE_RECORDED_FIXTURES=1 requires ESHU_COLLECTOR_GIT_SATELLITE_BINARY")
		}
		if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %q: %w", fixtureDir, err)
		}
		sourcePath := filepath.Join(repoRoot, filepath.FromSlash(relSourcePath))
		fixturePath := filepath.Join(fixtureDir, fixtureName)
		// #nosec G204 -- explicit test fixture regeneration via operator-provided satellite binary path
		cmd := exec.Command(binary, "record", "-file", sourcePath, "-repo-root", repoRoot, "-out", fixturePath)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			return nil, fmt.Errorf("satellite record -file failed: %w (%s)", runErr, strings.TrimSpace(string(out)))
		}
	}

	raw, err := fs.ReadFile(os.DirFS(fixtureDir), fixtureName)
	if err != nil {
		return nil, fmt.Errorf(
			"read recorded fixture %q under %q: %w (regenerate with ESHU_UPDATE_RECORDED_FIXTURES=1 ESHU_COLLECTOR_GIT_SATELLITE_BINARY=<path> go test ./internal/reducer/code/call/materialization/...)",
			fixtureName,
			fixtureDir,
			err,
		)
	}
	var fixture recordedSingleFileFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return nil, fmt.Errorf("decode recorded fixture %q: %w", fixtureName, err)
	}
	if fixture.SourceSHA256 != wantSHA {
		return nil, fmt.Errorf(
			"recorded fixture %q source_sha256 mismatch: fixture=%q source=%q (regenerate with ESHU_UPDATE_RECORDED_FIXTURES=1 ESHU_COLLECTOR_GIT_SATELLITE_BINARY=<path> go test ./internal/reducer/code/call/materialization/...)",
			fixtureName,
			fixture.SourceSHA256,
			wantSHA,
		)
	}
	return normalizeRecordedJavaPayload(fixture.Payload, repoRoot), nil
}

func normalizeRecordedJavaPayload(payload map[string]any, repoRoot string) map[string]any {
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		switch typed := v.(type) {
		case string:
			out[k] = strings.ReplaceAll(typed, "{{REPO_ROOT}}", repoRoot)
		case []any:
			if maps, ok := asRecordedMapSlice(typed); ok {
				out[k] = maps
			} else {
				out[k] = typed
			}
		default:
			out[k] = v
		}
	}
	return out
}

func asRecordedMapSlice(items []any) ([]map[string]any, bool) {
	if len(items) == 0 {
		return []map[string]any{}, true
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		out = append(out, m)
	}
	return out, true
}

// assignJavaRouteFunctionUID mirrors assignReducerTestFunctionUID: it
// stamps a synthetic content-entity uid onto the real parsed function named
// name, standing in for the content-entity resolution stage that runs
// downstream of parsing in production before the reducer ever sees the fact.
func assignJavaRouteFunctionUID(t *testing.T, payload map[string]any, name string, uid string) {
	t.Helper()
	functions, ok := payload["functions"].([]map[string]any)
	if !ok {
		t.Fatalf("payload functions = %T, want []map[string]any", payload["functions"])
	}
	for i := range functions {
		if functions[i]["name"] == name {
			functions[i]["uid"] = uid
			return
		}
	}
	t.Fatalf("payload missing function %q in %#v", name, functions)
}

// jsonRoundTripParsedFileData round-trips a parsed_file_data payload through
// encoding/json, turning every nested Go slice/map type into the []any /
// map[string]any shape production actually stores and the reducer actually
// reads back (see the package comment above).
func jsonRoundTripParsedFileData(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(parsed_file_data) error = %v, want nil", err)
	}
	var roundTripped map[string]any
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("json.Unmarshal(parsed_file_data) error = %v, want nil", err)
	}
	return roundTripped
}

func TestBuildHandlesRouteIntentRowsEmitsJavaSpringRouteMatches(t *testing.T) {
	t.Parallel()

	payload, relativePath := parseJavaRouteFixtureFile(t, filepath.Join("routes", "CatalogController.java"))
	assignJavaRouteFunctionUID(t, payload, "show", "content-entity:catalog-show")
	assignJavaRouteFunctionUID(t, payload, "create", "content-entity:catalog-create")

	envelopes := []facts.Envelope{
		handlesRouteRepoEnvelope("repo-1"),
		{
			FactKind: load.FactKindFile,
			ScopeID:  "scope-1",
			Payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    relativePath,
				"parsed_file_data": jsonRoundTripParsedFileData(t, payload),
			},
		},
	}

	intents := buildHandlesRouteIntentsForTest(t, envelopes)
	if len(intents) != 2 {
		t.Fatalf("expected exactly 2 HANDLES_ROUTE intents, got %d: %#v", len(intents), intents)
	}
	sort.Slice(intents, func(i, j int) bool {
		return payloadcore.PayloadStr(intents[i].Payload, "path") < payloadcore.PayloadStr(intents[j].Payload, "path")
	})

	create := intents[0]
	if got, want := payloadcore.PayloadStr(create.Payload, "function_entity_id"), "content-entity:catalog-create"; got != want {
		t.Fatalf("function_entity_id = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(create.Payload, "path"), "/api/catalog/items"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(create.Payload, "http_method"), "POST"; got != want {
		t.Fatalf("http_method = %q, want %q", got, want)
	}

	show := intents[1]
	if got, want := payloadcore.PayloadStr(show.Payload, "function_entity_id"), "content-entity:catalog-show"; got != want {
		t.Fatalf("function_entity_id = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(show.Payload, "framework"), "spring"; got != want {
		t.Fatalf("framework = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(show.Payload, "path"), "/api/catalog/items/{id}"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(show.Payload, "http_method"), "GET"; got != want {
		t.Fatalf("http_method = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(show.Payload, "resolution_method"), codeprovenance.MethodSameFile; got != want {
		t.Fatalf("resolution_method = %q, want %q", got, want)
	}
}

func TestBuildHandlesRouteIntentRowsEmitsJavaJAXRSRouteMatches(t *testing.T) {
	t.Parallel()

	payload, relativePath := parseJavaRouteFixtureFile(t, filepath.Join("routes", "WidgetResource.java"))
	assignJavaRouteFunctionUID(t, payload, "get", "content-entity:widget-get")

	envelopes := []facts.Envelope{
		handlesRouteRepoEnvelope("repo-1"),
		{
			FactKind: load.FactKindFile,
			ScopeID:  "scope-1",
			Payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    relativePath,
				"parsed_file_data": jsonRoundTripParsedFileData(t, payload),
			},
		},
	}

	intents := buildHandlesRouteIntentsForTest(t, envelopes)
	if len(intents) != 1 {
		t.Fatalf("expected exactly 1 HANDLES_ROUTE intent, got %d: %#v", len(intents), intents)
	}
	intent := intents[0]
	if got, want := payloadcore.PayloadStr(intent.Payload, "function_entity_id"), "content-entity:widget-get"; got != want {
		t.Fatalf("function_entity_id = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "framework"), "jax_rs"; got != want {
		t.Fatalf("framework = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "path"), "/widgets/{id}"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "http_method"), "GET"; got != want {
		t.Fatalf("http_method = %q, want %q", got, want)
	}
}

func TestBuildHandlesRouteIntentRowsEmitsJavaMicronautRouteMatches(t *testing.T) {
	t.Parallel()

	payload, relativePath := parseJavaRouteFixtureFile(t, filepath.Join("routes", "PingController.java"))
	assignJavaRouteFunctionUID(t, payload, "ping", "content-entity:micronaut-ping")

	envelopes := []facts.Envelope{
		handlesRouteRepoEnvelope("repo-1"),
		{
			FactKind: load.FactKindFile,
			ScopeID:  "scope-1",
			Payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    relativePath,
				"parsed_file_data": jsonRoundTripParsedFileData(t, payload),
			},
		},
	}

	intents := buildHandlesRouteIntentsForTest(t, envelopes)
	if len(intents) != 1 {
		t.Fatalf("expected exactly 1 HANDLES_ROUTE intent, got %d: %#v", len(intents), intents)
	}
	intent := intents[0]
	if got, want := payloadcore.PayloadStr(intent.Payload, "function_entity_id"), "content-entity:micronaut-ping"; got != want {
		t.Fatalf("function_entity_id = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "framework"), "micronaut"; got != want {
		t.Fatalf("framework = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "path"), "/ping"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got, want := payloadcore.PayloadStr(intent.Payload, "http_method"), "GET"; got != want {
		t.Fatalf("http_method = %q, want %q", got, want)
	}
}

// TestBuildHandlesRouteIntentRowsSkipsAmbiguousJavaHandler proves java.md:80's
// documented limitation: a bare method-name handler that is not unique within
// the route file and not unique repo-wide must not produce an edge, because a
// guessed binding would corrupt graph truth (#2721).
func TestBuildHandlesRouteIntentRowsSkipsAmbiguousJavaHandler(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		handlesRouteRepoEnvelope("repo-1"),
		handlesRouteFileEnvelope(
			"repo-1",
			"src/main/java/example/routes/Routes.java",
			nil,
			"spring",
			[]any{
				map[string]any{"method": "GET", "path": "/ambiguous", "handler": "handle"},
			},
		),
		{
			FactKind: "file",
			ScopeID:  "scope-1",
			Payload: map[string]any{
				"repo_id":       "repo-1",
				"relative_path": "src/main/java/example/a/AController.java",
				"parsed_file_data": map[string]any{
					"path": "src/main/java/example/a/AController.java",
					"functions": []map[string]any{
						{"name": "handle", "class_context": "AController", "uid": "content-entity:a-handle", "line_number": 1, "end_line": 2},
					},
				},
			},
		},
		{
			FactKind: "file",
			ScopeID:  "scope-1",
			Payload: map[string]any{
				"repo_id":       "repo-1",
				"relative_path": "src/main/java/example/b/BController.java",
				"parsed_file_data": map[string]any{
					"path": "src/main/java/example/b/BController.java",
					"functions": []map[string]any{
						{"name": "handle", "class_context": "BController", "uid": "content-entity:b-handle", "line_number": 1, "end_line": 2},
					},
				},
			},
		},
	}

	intents := buildHandlesRouteIntentsForTest(t, envelopes)
	if len(intents) != 0 {
		t.Fatalf("expected no HANDLES_ROUTE intent for ambiguous Java handler, got %d: %#v", len(intents), intents)
	}
}

// TestBuildHandlesRouteIntentRowsSkipsUnknownJavaHandler proves an entry whose
// handler name resolves to zero Function entities is skipped rather than
// invented.
func TestBuildHandlesRouteIntentRowsSkipsUnknownJavaHandler(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		handlesRouteRepoEnvelope("repo-1"),
		handlesRouteFileEnvelope(
			"repo-1",
			"src/main/java/example/ReportController.java",
			[]map[string]any{
				{
					"name":          "get",
					"class_context": "ReportController",
					"uid":           "content-entity:report-get",
					"line_number":   14,
					"end_line":      17,
					"lang":          "java",
				},
			},
			"spring",
			[]any{
				map[string]any{"method": "GET", "path": "/api/reports/{id}", "handler": "doesNotExist"},
			},
		),
	}

	intents := buildHandlesRouteIntentsForTest(t, envelopes)
	if len(intents) != 0 {
		t.Fatalf("expected no HANDLES_ROUTE intent for unknown Java handler, got %d", len(intents))
	}
}

// TestLoadRecordedJavaRouteFixtureFailsClosedOnSourceDrift proves that
// modifying the underlying Java source without re-recording the satellite
// fixture fails closed with a source_sha256 mismatch error.
func TestLoadRecordedJavaRouteFixtureFailsClosedOnSourceDrift(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	driftedSource := filepath.Join(tmpRoot, "CatalogController.java")
	if err := os.WriteFile(driftedSource, []byte("class Drifted {}\n"), 0o600); err != nil {
		t.Fatalf("write drifted source: %v", err)
	}
	_, err := loadRecordedJavaRouteFixture(tmpRoot, "CatalogController.java", "testdata/recorded", "CatalogController.java.json", false)
	if err == nil || !strings.Contains(err.Error(), "source_sha256 mismatch") {
		t.Fatalf("loadRecordedJavaRouteFixture(drifted) err = %v, want source_sha256 mismatch", err)
	}
}

// reducerTestRelativePath is this package's twin of the code/call test helper
// of the same name: test helpers cannot cross package boundaries.
func reducerTestRelativePath(t *testing.T, root string, path string) string {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatalf("Rel(%q, %q) error = %v, want nil", root, path, err)
	}
	return rel
}
