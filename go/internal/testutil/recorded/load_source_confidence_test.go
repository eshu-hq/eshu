// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recorded

import (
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
