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
	"strings"
	"testing"

	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
)

const testSatelliteVersion = "0.1.0"

func TestLoadFileAndFromSource(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "sample.go")
	srcBody := []byte("package p\n")
	if err := os.WriteFile(srcPath, srcBody, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	fixPath := filepath.Join(dir, "sample.fixture.json")
	writeSignedFileJSON(t, fixPath, srcBody, "go", "sample.go", map[string]any{
		"functions": []any{map[string]any{"name": "F", "line_number": float64(3)}},
		"tags":      []any{"a", "b"},
	})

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
	writeSignedTreeJSON(t, fixPath, files, map[string][]string{"a": {"{{REPO_ROOT}}/a.py"}}, TreeScope{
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

func TestLoadFileFailsClosedOnDriftAndProducerBinding(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := []byte("package p\n")
	sum := sha256.Sum256(src)
	validSHA := hex.EncodeToString(sum[:])
	payload := map[string]any{"lang": "go"}
	validPayloadSHA, err := canonicalValueSHA256(payload)
	if err != nil {
		t.Fatalf("canonicalValueSHA256: %v", err)
	}

	cases := []struct {
		name      string
		fixture   FileFixture
		source    []byte
		wantError string
	}{
		{
			name: "source drift",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       validPayloadSHA,
				Payload:             payload,
			},
			source:    []byte("package drifted\n"),
			wantError: "drifted",
		},
		{
			name: "missing source_sha256",
			fixture: FileFixture{
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       validPayloadSHA,
				Payload:             payload,
			},
			source:    src,
			wantError: "missing source_sha256",
		},
		{
			name: "nil payload",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       validPayloadSHA,
			},
			source:    src,
			wantError: "nil payload",
		},
		{
			name: "missing satellite_version",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       validPayloadSHA,
				Payload:             payload,
			},
			source:    src,
			wantError: "missing satellite_version",
		},
		{
			name: "missing content_policy_digest",
			fixture: FileFixture{
				SourceSHA256:     validSHA,
				SatelliteVersion: testSatelliteVersion,
				PayloadSHA256:    validPayloadSHA,
				Payload:          payload,
			},
			source:    src,
			wantError: "content_policy_digest",
		},
		{
			name: "mismatched content_policy_digest",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: "deadbeef",
				PayloadSHA256:       validPayloadSHA,
				Payload:             payload,
			},
			source:    src,
			wantError: "content_policy_digest",
		},
		{
			name: "missing payload_sha256",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				Payload:             payload,
			},
			source:    src,
			wantError: "missing payload_sha256",
		},
		{
			name: "tampered payload_sha256",
			fixture: FileFixture{
				SourceSHA256:        validSHA,
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       strings.Repeat("0", 64),
				Payload:             payload,
			},
			source:    src,
			wantError: "payload tampered",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".json")
			writeFileJSON(t, p, tc.fixture)
			if _, err := loadFile(p, tc.source); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("loadFile(%s) error = %v, want substring %q", tc.name, err, tc.wantError)
			}
		})
	}
}

func TestLoadTreeFailsClosedOnProducerBindingDriftAndTraversal(t *testing.T) {
	t.Parallel()

	files := map[string]string{"a.py": "def a(): pass\n"}
	scope := TreeScope{Facts: []TreeFact{{
		FactKind: "file",
		Payload:  map[string]any{"relative_path": "a.py"},
	}}}
	validTreeSHA, err := canonicalTreePayloadSHA256(nil, scope)
	if err != nil {
		t.Fatalf("canonicalTreePayloadSHA256: %v", err)
	}

	bindingCases := []struct {
		name      string
		tree      TreeFixture
		wantError string
	}{
		{
			name: "missing satellite_version",
			tree: TreeFixture{
				SourceSHA256:        hashTreeMap(files),
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       validTreeSHA,
				Scope:               scope,
			},
			wantError: "missing satellite_version",
		},
		{
			name: "missing content_policy_digest",
			tree: TreeFixture{
				SourceSHA256:     hashTreeMap(files),
				SatelliteVersion: testSatelliteVersion,
				PayloadSHA256:    validTreeSHA,
				Scope:            scope,
			},
			wantError: "content_policy_digest",
		},
		{
			name: "mismatched content_policy_digest",
			tree: TreeFixture{
				SourceSHA256:        hashTreeMap(files),
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: "deadbeef",
				PayloadSHA256:       validTreeSHA,
				Scope:               scope,
			},
			wantError: "content_policy_digest",
		},
		{
			name: "missing payload_sha256",
			tree: TreeFixture{
				SourceSHA256:        hashTreeMap(files),
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				Scope:               scope,
			},
			wantError: "missing payload_sha256",
		},
		{
			name: "tampered payload_sha256",
			tree: TreeFixture{
				SourceSHA256:        hashTreeMap(files),
				SatelliteVersion:    testSatelliteVersion,
				ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
				PayloadSHA256:       strings.Repeat("0", 64),
				Scope:               scope,
			},
			wantError: "payload tampered",
		},
	}

	for _, tc := range bindingCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixPath := filepath.Join(t.TempDir(), "tree.json")
			writeTreeJSON(t, fixPath, tc.tree)
			if _, err := loadTree(fixPath, files, "/repo"); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("loadTree(%s) error = %v, want substring %q", tc.name, err, tc.wantError)
			}
		})
	}

	t.Run("tree map drift", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "tree.json")
		writeSignedTreeJSON(t, fixPath, files, nil, scope)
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
		writeSignedTreeJSON(t, fixPath, files, nil, scope)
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
		writeSignedTreeJSON(t, fixPath, map[string]string{"a.py": "def original(): pass\n"}, nil, scope)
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
			writeSignedTreeJSON(t, fixPath, map[string]string{badRel: "secret = 1\n"}, nil, TreeScope{
				Facts: []TreeFact{{FactKind: "file", Payload: map[string]any{"relative_path": badRel}}},
			})
			if _, err := loadTreeFromDir(fixPath, dir, nil, "/repo"); err == nil {
				t.Fatalf("loadTreeFromDir(%q) unexpectedly succeeded; path traversal must fail closed", badRel)
			}
		})
	}
}

// TestTreeFactSourceConfidenceRoundTripAndTamperBound proves TreeFact
// models the satellite-emitted source_confidence field (#13502): a signed
// fixture carrying it loads with the value intact, and flipping the value
// on disk without re-stamping fails closed as payload tampering.
func TestTreeFactSourceConfidenceRoundTripAndTamperBound(t *testing.T) {
	t.Parallel()

	files := map[string]string{"a.py": "def a(): pass\n"}
	scope := TreeScope{Facts: []TreeFact{{
		CollectorKind:    "git",
		FactKind:         "file",
		StableFactKey:    "file:repository:r_fixture00:a.py",
		SourceURI:        "{{REPO_ROOT}}/a.py",
		SourceConfidence: "observed",
		Payload:          map[string]any{"relative_path": "a.py"},
	}}}
	fixPath := filepath.Join(t.TempDir(), "tree.json")
	writeSignedTreeJSON(t, fixPath, files, nil, scope)

	loaded := LoadTree(t, fixPath, files, "{{REPO_ROOT}}")
	if got := loaded.Scope.Facts[0].SourceConfidence; got != "observed" {
		t.Fatalf("SourceConfidence = %q, want %q", got, "observed")
	}

	raw, err := os.ReadFile(fixPath) // #nosec G304 -- reading temp file written above
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	tampered := strings.Replace(string(raw), `"source_confidence":"observed"`, `"source_confidence":"derived"`, 1)
	if tampered == string(raw) {
		t.Fatalf("fixture bytes %s do not contain source_confidence; TreeFact must serialize it", raw)
	}
	if err := os.WriteFile(fixPath, []byte(tampered), 0o600); err != nil {
		t.Fatalf("write tampered fixture: %v", err)
	}
	if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "payload tampered") {
		t.Fatalf("loadTree(tampered source_confidence) error = %v, want payload tampered", err)
	}
}

// TestTreeFactSourceConfidenceOmittedDigestStable proves the omitempty
// contract (#13502): a fixture omitting source_confidence digests exactly
// like the legacy TreeFact shape without the field, while a fixture
// carrying it digests differently (the field is tamper-bound).
func TestTreeFactSourceConfidenceOmittedDigestStable(t *testing.T) {
	t.Parallel()

	scope := TreeScope{Facts: []TreeFact{{
		CollectorKind: "git",
		FactKind:      "file",
		StableFactKey: "file:repository:r_fixture00:a.py",
		SourceURI:     "{{REPO_ROOT}}/a.py",
		Payload:       map[string]any{"relative_path": "a.py"},
	}}}
	got, err := canonicalTreePayloadSHA256(nil, scope)
	if err != nil {
		t.Fatalf("canonicalTreePayloadSHA256: %v", err)
	}

	type legacyTreeFact struct {
		CollectorKind string         `json:"collector_kind"`
		FactKind      string         `json:"fact_kind"`
		StableFactKey string         `json:"stable_fact_key"`
		SourceURI     string         `json:"source_uri"`
		Payload       map[string]any `json:"payload"`
	}
	type legacyTreeScope struct {
		ScopeID       string           `json:"scope_id"`
		SourceSystem  string           `json:"source_system"`
		ScopeKind     string           `json:"scope_kind"`
		CollectorKind string           `json:"collector_kind"`
		GenerationID  string           `json:"generation_id"`
		ObservedAt    string           `json:"observed_at"`
		RepoID        string           `json:"repo_id"`
		Facts         []legacyTreeFact `json:"facts"`
	}
	type legacyEnvelope struct {
		ImportsMap map[string][]string `json:"imports_map,omitempty"`
		Scope      legacyTreeScope     `json:"scope"`
	}
	want, err := canonicalValueSHA256(legacyEnvelope{Scope: legacyTreeScope{Facts: []legacyTreeFact{{
		CollectorKind: "git",
		FactKind:      "file",
		StableFactKey: "file:repository:r_fixture00:a.py",
		SourceURI:     "{{REPO_ROOT}}/a.py",
		Payload:       map[string]any{"relative_path": "a.py"},
	}}}})
	if err != nil {
		t.Fatalf("canonicalValueSHA256(legacy): %v", err)
	}
	if got != want {
		t.Fatalf("digest without source_confidence = %s, want legacy digest %s (omitempty must stay byte-stable)", got, want)
	}

	scope.Facts[0].SourceConfidence = "observed"
	withSC, err := canonicalTreePayloadSHA256(nil, scope)
	if err != nil {
		t.Fatalf("canonicalTreePayloadSHA256(with source_confidence): %v", err)
	}
	if withSC == want {
		t.Fatal("digest with source_confidence equals legacy digest; field must be digest-bound")
	}
}

func writeSignedFileJSON(t *testing.T, p string, source []byte, lang, sourceFile string, payload map[string]any) {
	t.Helper()
	sum := sha256.Sum256(source)
	payloadSHA, err := canonicalValueSHA256(payload)
	if err != nil {
		t.Fatalf("canonicalValueSHA256: %v", err)
	}
	writeFileJSON(t, p, FileFixture{
		SchemaVersion:       "1",
		Language:            lang,
		SourceFile:          sourceFile,
		SourceSHA256:        hex.EncodeToString(sum[:]),
		SatelliteVersion:    testSatelliteVersion,
		ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
		PayloadSHA256:       payloadSHA,
		Payload:             payload,
	})
}

func writeSignedTreeJSON(t *testing.T, p string, files map[string]string, importsMap map[string][]string, scope TreeScope) {
	t.Helper()
	payloadSHA, err := canonicalTreePayloadSHA256(importsMap, scope)
	if err != nil {
		t.Fatalf("canonicalTreePayloadSHA256: %v", err)
	}
	writeTreeJSON(t, p, TreeFixture{
		SchemaVersion:       "1",
		Language:            "git",
		SourceSHA256:        hashTreeMap(files),
		SatelliteVersion:    testSatelliteVersion,
		ContentPolicyDigest: contentpolicy.DefaultContentStorePathPatternDigest,
		PayloadSHA256:       payloadSHA,
		ImportsMap:          importsMap,
		Scope:               scope,
	})
}

func writeFileJSON(t *testing.T, p string, f FileFixture) {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal FileFixture: %v", err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("write %q: %v", p, err)
	}
}

func writeTreeJSON(t *testing.T, p string, tree TreeFixture) {
	t.Helper()
	raw, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("marshal TreeFixture: %v", err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("write %q: %v", p, err)
	}
}
