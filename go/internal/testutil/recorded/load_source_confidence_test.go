// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// TestTreeFactSourceConfidenceRequired proves TreeFact drops omitempty and
// readTreeFixture fails closed whenever any fact has an omitted, empty, or
// whitespace-only source_confidence, even if payload_sha256 is valid.
func TestTreeFactSourceConfidenceRequired(t *testing.T) {
	t.Parallel()

	rawFact, err := json.Marshal(TreeFact{
		CollectorKind: "git",
		FactKind:      "file",
		StableFactKey: "file:repository:r_fixture00:a.py",
		SourceURI:     "{{REPO_ROOT}}/a.py",
		Payload:       map[string]any{"relative_path": "a.py"},
	})
	if err != nil {
		t.Fatalf("json.Marshal(TreeFact): %v", err)
	}
	if !strings.Contains(string(rawFact), `"source_confidence":""`) {
		t.Fatalf("TreeFact JSON %s omitted empty source_confidence; omitempty must be dropped", rawFact)
	}

	files := map[string]string{
		"a.py": "def a(): pass\n",
		"b.py": "def b(): pass\n",
	}

	cases := []struct {
		name  string
		scope TreeScope
	}{
		{
			name: "empty source_confidence on single fact",
			scope: TreeScope{Facts: []TreeFact{{
				CollectorKind:    "git",
				FactKind:         "file",
				StableFactKey:    "file:repository:r_fixture00:a.py",
				SourceURI:        "{{REPO_ROOT}}/a.py",
				SourceConfidence: "",
				Payload:          map[string]any{"relative_path": "a.py"},
			}}},
		},
		{
			name: "whitespace source_confidence",
			scope: TreeScope{Facts: []TreeFact{{
				CollectorKind:    "git",
				FactKind:         "file",
				StableFactKey:    "file:repository:r_fixture00:a.py",
				SourceURI:        "{{REPO_ROOT}}/a.py",
				SourceConfidence: "   \t ",
				Payload:          map[string]any{"relative_path": "a.py"},
			}}},
		},
		{
			name: "second fact missing source_confidence",
			scope: TreeScope{Facts: []TreeFact{
				{
					CollectorKind:    "git",
					FactKind:         "file",
					StableFactKey:    "file:repository:r_fixture00:a.py",
					SourceURI:        "{{REPO_ROOT}}/a.py",
					SourceConfidence: "observed",
					Payload:          map[string]any{"relative_path": "a.py"},
				},
				{
					CollectorKind:    "git",
					FactKind:         "file",
					StableFactKey:    "file:repository:r_fixture00:b.py",
					SourceURI:        "{{REPO_ROOT}}/b.py",
					SourceConfidence: "",
					Payload:          map[string]any{"relative_path": "b.py"},
				},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for rel, body := range files {
				if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o600); err != nil {
					t.Fatalf("write %s: %v", rel, err)
				}
			}
			fixPath := filepath.Join(t.TempDir(), "tree.json")
			writeSignedTreeJSON(t, fixPath, files, nil, tc.scope)

			if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "source_confidence") {
				t.Fatalf("loadTree(%s) error = %v, want source_confidence error", tc.name, err)
			}
			if _, err := loadTreeFromDir(fixPath, dir, []string{".py"}, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "source_confidence") {
				t.Fatalf("loadTreeFromDir(%s) error = %v, want source_confidence error", tc.name, err)
			}
		})
	}

	t.Run("omitted source_confidence JSON key", func(t *testing.T) {
		t.Parallel()
		singleFiles := map[string]string{"a.py": "def a(): pass\n"}
		scope := TreeScope{Facts: []TreeFact{{
			CollectorKind: "git",
			FactKind:      "file",
			StableFactKey: "file:repository:r_fixture00:a.py",
			SourceURI:     "{{REPO_ROOT}}/a.py",
			Payload:       map[string]any{"relative_path": "a.py"},
		}}}
		fixPath := filepath.Join(t.TempDir(), "omitted.json")
		writeSignedTreeJSON(t, fixPath, singleFiles, nil, scope)
		raw, err := os.ReadFile(fixPath) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		withoutKey := strings.Replace(string(raw), `,"source_confidence":""`, "", 1)
		if err := os.WriteFile(fixPath, []byte(withoutKey), 0o600); err != nil {
			t.Fatalf("write fixture without key: %v", err)
		}
		if _, err := loadTree(fixPath, singleFiles, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "source_confidence") {
			t.Fatalf("loadTree(omitted source_confidence key) error = %v, want source_confidence error", err)
		}
	})
}

// TestStrictDecodingRejectsUnknownFieldsAndTrailingData proves strict JSON
// decoding across FileFixture and TreeFixture: unknown envelope fields at top
// level, in scope, or in a fact fail closed; trailing JSON values fail closed;
// trailing whitespace and arbitrary keys inside payload maps still load.
func TestStrictDecodingRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	t.Parallel()

	src := []byte("package p\n")
	files := map[string]string{"a.py": "def a(): pass\n"}
	baseScope := TreeScope{Facts: []TreeFact{{
		CollectorKind:    "git",
		FactKind:         "file",
		StableFactKey:    "file:repository:r_fixture00:a.py",
		SourceURI:        "{{REPO_ROOT}}/a.py",
		SourceConfidence: "observed",
		Payload: map[string]any{
			"relative_path":         "a.py",
			"future_payload_signal": map[string]any{"nested_unknown_key": true},
		},
	}}}

	t.Run("unknown key inside payload still loads", func(t *testing.T) {
		t.Parallel()
		fileFix := filepath.Join(t.TempDir(), "file.json")
		writeSignedFileJSON(t, fileFix, src, "go", "sample.go", map[string]any{
			"lang":                  "go",
			"future_payload_signal": "allowed",
		})
		// Append trailing whitespace/newline to verify formatting whitespace is accepted.
		rawFile, err := os.ReadFile(fileFix) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read file fixture: %v", err)
		}
		if err := os.WriteFile(fileFix, append(rawFile, []byte("  \n\t\n")...), 0o600); err != nil {
			t.Fatalf("write file fixture with whitespace: %v", err)
		}
		loadedFile := LoadFile(t, fileFix, src)
		if loadedFile.Payload["future_payload_signal"] != "allowed" {
			t.Fatalf("FileFixture payload unknown key = %v, want allowed", loadedFile.Payload["future_payload_signal"])
		}

		treeFix := filepath.Join(t.TempDir(), "tree.json")
		writeSignedTreeJSON(t, treeFix, files, nil, baseScope)
		rawTree, err := os.ReadFile(treeFix) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read tree fixture: %v", err)
		}
		if err := os.WriteFile(treeFix, append(rawTree, []byte("\n")...), 0o600); err != nil {
			t.Fatalf("write tree fixture with newline: %v", err)
		}
		loadedTree := LoadTree(t, treeFix, files, "{{REPO_ROOT}}")
		if _, ok := loadedTree.Scope.Facts[0].Payload["future_payload_signal"]; !ok {
			t.Fatal("TreeFixture payload unknown key was dropped")
		}
	})

	t.Run("unknown top-level field in FileFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "file_unknown_top.json")
		writeSignedFileJSON(t, fixPath, src, "go", "sample.go", map[string]any{"lang": "go"})
		injectJSONKey(t, fixPath, nil, "unexpected_top_field", "boom")
		if _, err := loadFile(fixPath, src); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("loadFile(unknown top-level field) error = %v, want unknown field error", err)
		}
	})

	t.Run("unknown top-level field in TreeFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "tree_unknown_top.json")
		writeSignedTreeJSON(t, fixPath, files, nil, baseScope)
		injectJSONKey(t, fixPath, nil, "unexpected_top_field", "boom")
		if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("loadTree(unknown top-level field) error = %v, want unknown field error", err)
		}
	})

	t.Run("unknown scope field in TreeFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "tree_unknown_scope.json")
		writeSignedTreeJSON(t, fixPath, files, nil, baseScope)
		injectJSONKey(t, fixPath, []string{"scope"}, "unexpected_scope_field", "boom")
		if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("loadTree(unknown scope field) error = %v, want unknown field error", err)
		}
	})

	t.Run("unknown fact field in TreeFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "tree_unknown_fact.json")
		writeSignedTreeJSON(t, fixPath, files, nil, baseScope)
		raw, err := os.ReadFile(fixPath) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal fixture map: %v", err)
		}
		scopeMap := doc["scope"].(map[string]any)
		factsSlice := scopeMap["facts"].([]any)
		factsSlice[0].(map[string]any)["unexpected_fact_field"] = "boom"
		mutated, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal mutated fixture: %v", err)
		}
		if err := os.WriteFile(fixPath, mutated, 0o600); err != nil {
			t.Fatalf("write mutated fixture: %v", err)
		}
		if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("loadTree(unknown fact field) error = %v, want unknown field error", err)
		}
	})

	t.Run("trailing JSON data in FileFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "file.json")
		writeSignedFileJSON(t, fixPath, src, "go", "sample.go", map[string]any{"lang": "go"})
		raw, err := os.ReadFile(fixPath) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		if err := os.WriteFile(fixPath, append(raw, []byte("\n{}")...), 0o600); err != nil {
			t.Fatalf("write fixture with trailing JSON: %v", err)
		}
		if _, err := loadFile(fixPath, src); err == nil || !strings.Contains(err.Error(), "unexpected trailing JSON data") {
			t.Fatalf("loadFile(trailing JSON) error = %v, want unexpected trailing JSON data error", err)
		}
	})

	t.Run("trailing JSON data in TreeFixture fails closed", func(t *testing.T) {
		t.Parallel()
		fixPath := filepath.Join(t.TempDir(), "tree.json")
		writeSignedTreeJSON(t, fixPath, files, nil, baseScope)
		raw, err := os.ReadFile(fixPath) // #nosec G304 -- reading temp file written above
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		if err := os.WriteFile(fixPath, append(raw, []byte(` {"extra":true}`)...), 0o600); err != nil {
			t.Fatalf("write fixture with trailing JSON: %v", err)
		}
		if _, err := loadTree(fixPath, files, "{{REPO_ROOT}}"); err == nil || !strings.Contains(err.Error(), "unexpected trailing JSON data") {
			t.Fatalf("loadTree(trailing JSON) error = %v, want unexpected trailing JSON data error", err)
		}
	})
}

func injectJSONKey(t *testing.T, fixturePath string, objectPath []string, key string, value any) {
	t.Helper()
	raw, err := os.ReadFile(fixturePath) // #nosec G304 -- reading temp file written in test
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal fixture map: %v", err)
	}
	target := doc
	for _, seg := range objectPath {
		target = target[seg].(map[string]any)
	}
	target[key] = value
	mutated, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal mutated fixture: %v", err)
	}
	if err := os.WriteFile(fixturePath, mutated, 0o600); err != nil {
		t.Fatalf("write mutated fixture: %v", err)
	}
}

func TestLiveTreeFactEnvelopeMismatch(t *testing.T) {
	t.Parallel()

	const absTree = "/abs/tree"
	base := TreeFact{
		CollectorKind:    "git",
		FactKind:         "file",
		StableFactKey:    "file:repository:r_fixture00:a.py",
		SourceURI:        "{{REPO_ROOT}}/a.py",
		SourceConfidence: "observed",
		Payload:          map[string]any{"relative_path": "a.py"},
	}

	t.Run("matching envelope with normalized source_uri", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); !ok {
			t.Fatalf("liveTreeFactEnvelopeMismatch = field %q mismatch, want match", field)
		}
	})

	t.Run("mismatched collector_kind", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.CollectorKind = "github"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "collector_kind" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want collector_kind mismatch", field, ok)
		}
	})

	t.Run("mismatched fact_kind", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.FactKind = "repository"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "fact_kind" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want fact_kind mismatch", field, ok)
		}
	})

	t.Run("mismatched source_confidence", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.SourceConfidence = "derived"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "source_confidence" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want source_confidence mismatch", field, ok)
		}
	})

	t.Run("mismatched stable_fact_key", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/a.py"
		got.StableFactKey = "file:repository:r_fixture00:b.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "stable_fact_key" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want stable_fact_key mismatch", field, ok)
		}
	})

	t.Run("mismatched source_uri after normalization", func(t *testing.T) {
		t.Parallel()
		got := base
		got.SourceURI = absTree + "/b.py"
		if field, ok := liveTreeFactEnvelopeMismatch(got, base, absTree); ok || field != "source_uri" {
			t.Fatalf("liveTreeFactEnvelopeMismatch = (%q, %v), want source_uri mismatch", field, ok)
		}
	})
}
