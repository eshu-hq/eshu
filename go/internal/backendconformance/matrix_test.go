// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backendconformance

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBackendConformanceMatrixMatchesCapabilityMatrixBackends(t *testing.T) {
	t.Parallel()

	matrix := loadRepositoryBackendMatrix(t)
	if err := matrix.Validate(); err != nil {
		t.Fatalf("backend conformance matrix invalid: %v", err)
	}

	wantBackends := loadCapabilityMatrixBackends(t)
	if diff := matrix.DiffBackendIDs(wantBackends); diff != "" {
		t.Fatalf("backend conformance matrix backends differ from capability matrix: %s", diff)
	}
}

func TestBackendConformanceMatrixDefinesRequiredCapabilityClasses(t *testing.T) {
	t.Parallel()

	matrix := loadRepositoryBackendMatrix(t)
	if err := matrix.Validate(); err != nil {
		t.Fatalf("backend conformance matrix invalid: %v", err)
	}

	for _, backend := range matrix.Backends {
		for _, capability := range RequiredCapabilityClasses() {
			entry, ok := backend.Capabilities[capability]
			if !ok {
				t.Fatalf("backend %q missing capability class %q", backend.ID, capability)
			}
			if entry.Status == "" {
				t.Fatalf("backend %q capability %q has empty status", backend.ID, capability)
			}
			if entry.Notes == "" {
				t.Fatalf("backend %q capability %q needs notes", backend.ID, capability)
			}
		}
	}
}

func TestBackendConformanceMatrixKeepsNeo4jAsDefault(t *testing.T) {
	t.Parallel()

	matrix := loadRepositoryBackendMatrix(t)
	defaultBackend, err := matrix.DefaultBackend()
	if err != nil {
		t.Fatalf("DefaultBackend() error = %v", err)
	}
	if defaultBackend.ID != BackendNeo4j {
		t.Fatalf("default backend = %q, want %q", defaultBackend.ID, BackendNeo4j)
	}
}

func TestBackendConformanceMatrixRejectsEmptyVerificationEntries(t *testing.T) {
	t.Parallel()

	raw := []byte(`version: v1
updated_at: 2026-05-04
owners: [platform-engineering]
backends:
  - id: neo4j
    default: true
    official: true
    classification: production-capable
    capabilities:
      canonical_writes:
        status: supported
        verification:
          - go_test: ""
        notes: has empty verification value
      direct_graph_reads: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      path_traversal: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      full_text_support: {status: not_required, verification: [], notes: ok}
      dead_code_readiness: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      performance_envelope: {status: supported, verification: [{remote_validation: proof}], notes: ok}
`)

	matrix, err := ParseMatrix(raw)
	if err != nil {
		t.Fatalf("ParseMatrix() error = %v", err)
	}
	if err := matrix.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want invalid verification entry error")
	}
}

func TestBackendConformanceMatrixRejectsUnknownVerificationKeys(t *testing.T) {
	t.Parallel()

	raw := []byte(`version: v1
updated_at: 2026-05-04
owners: [platform-engineering]
backends:
  - id: neo4j
    default: true
    official: true
    classification: production-capable
    capabilities:
      canonical_writes:
        status: supported
        verification:
          - typo_gate: ./internal/backendconformance
        notes: has unknown verification key
      direct_graph_reads: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      path_traversal: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      full_text_support: {status: not_required, verification: [], notes: ok}
      dead_code_readiness: {status: supported, verification: [{go_test: ./internal/query}], notes: ok}
      performance_envelope: {status: supported, verification: [{remote_validation: proof}], notes: ok}
`)

	matrix, err := ParseMatrix(raw)
	if err != nil {
		t.Fatalf("ParseMatrix() error = %v", err)
	}
	if err := matrix.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want unknown verification key error")
	}
}

func TestBackendConformanceMatrixValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := ParseMatrix([]byte(":\n  - [")); err == nil {
		t.Fatal("ParseMatrix(invalid yaml) error = nil, want error")
	}
	if _, err := ParseCapabilityMatrixBackendIDs([]byte(":\n  - [")); err == nil {
		t.Fatal("ParseCapabilityMatrixBackendIDs(invalid yaml) error = nil, want error")
	}

	validCaps := map[CapabilityClass]CapabilityEntry{
		CapabilityCanonicalWrites:     {Status: CapabilityStatusSupported, Verification: []Verification{{"go_test": "./internal/backendconformance"}}, Notes: "ok"},
		CapabilityDirectGraphReads:    {Status: CapabilityStatusSupported, Verification: []Verification{{"go_test": "./internal/query"}}, Notes: "ok"},
		CapabilityPathTraversal:       {Status: CapabilityStatusSupported, Verification: []Verification{{"go_test": "./internal/query"}}, Notes: "ok"},
		CapabilityFullTextSupport:     {Status: CapabilityStatusNotRequired, Notes: "ok"},
		CapabilityDeadCodeReadiness:   {Status: CapabilityStatusSupported, Verification: []Verification{{"go_test": "./internal/query"}}, Notes: "ok"},
		CapabilityPerformanceEnvelope: {Status: CapabilityStatusSupported, Verification: []Verification{{"remote_validation": "proof"}}, Notes: "ok"},
	}
	cloneCaps := func() map[CapabilityClass]CapabilityEntry {
		out := make(map[CapabilityClass]CapabilityEntry, len(validCaps))
		for k, v := range validCaps {
			out[k] = v
		}
		return out
	}

	validMatrix := func() Matrix {
		return Matrix{
			Version:   "v1",
			UpdatedAt: "2026-05-04",
			Owners:    []string{"platform-engineering"},
			Backends: []Backend{{
				ID:             BackendNeo4j,
				Default:        true,
				Official:       true,
				Classification: ClassificationProductionCapable,
				Capabilities:   cloneCaps(),
			}},
		}
	}

	cases := []struct {
		name   string
		mutate func(*Matrix)
	}{
		{name: "missing version", mutate: func(m *Matrix) { m.Version = "" }},
		{name: "missing updated_at", mutate: func(m *Matrix) { m.UpdatedAt = "" }},
		{name: "missing owners", mutate: func(m *Matrix) { m.Owners = nil }},
		{name: "missing backends", mutate: func(m *Matrix) { m.Backends = nil }},
		{name: "missing default backend", mutate: func(m *Matrix) { m.Backends[0].Default = false }},
		{name: "duplicate backend id", mutate: func(m *Matrix) {
			second := m.Backends[0]
			second.Default = false
			m.Backends = append(m.Backends, second)
		}},
		{name: "empty backend id", mutate: func(m *Matrix) { m.Backends[0].ID = "" }},
		{name: "invalid classification", mutate: func(m *Matrix) { m.Backends[0].Classification = "unknown" }},
		{name: "missing capability", mutate: func(m *Matrix) { delete(m.Backends[0].Capabilities, CapabilityCanonicalWrites) }},
		{name: "invalid capability status", mutate: func(m *Matrix) {
			c := m.Backends[0].Capabilities[CapabilityCanonicalWrites]
			c.Status = "bogus"
			m.Backends[0].Capabilities[CapabilityCanonicalWrites] = c
		}},
		{name: "missing capability notes", mutate: func(m *Matrix) {
			c := m.Backends[0].Capabilities[CapabilityCanonicalWrites]
			c.Notes = ""
			m.Backends[0].Capabilities[CapabilityCanonicalWrites] = c
		}},
		{name: "supported without verification", mutate: func(m *Matrix) {
			c := m.Backends[0].Capabilities[CapabilityCanonicalWrites]
			c.Verification = nil
			m.Backends[0].Capabilities[CapabilityCanonicalWrites] = c
		}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := validMatrix()
			tc.mutate(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("Validate() for %s = nil, want error", tc.name)
			}
		})
	}

	noDefault := validMatrix()
	noDefault.Backends[0].Default = false
	if _, err := noDefault.DefaultBackend(); err == nil {
		t.Fatal("DefaultBackend() with no default = nil, want error")
	}
	if diff := validMatrix().DiffBackendIDs([]BackendID{BackendNeo4j, "other"}); diff == "" {
		t.Fatal("DiffBackendIDs() with mismatch = empty, want diff")
	}
}

func loadRepositoryBackendMatrix(t *testing.T) Matrix {
	t.Helper()

	raw, err := os.ReadFile(repositoryPath(t, "specs", "backend-conformance.v1.yaml"))
	if err != nil {
		t.Fatalf("read backend conformance matrix: %v", err)
	}
	matrix, err := ParseMatrix(raw)
	if err != nil {
		t.Fatalf("parse backend conformance matrix: %v", err)
	}
	return matrix
}

func loadCapabilityMatrixBackends(t *testing.T) []BackendID {
	t.Helper()

	raw, err := os.ReadFile(repositoryPath(t, "specs", "capability-matrix.v1.yaml"))
	if err != nil {
		t.Fatalf("read capability matrix: %v", err)
	}
	backends, err := ParseCapabilityMatrixBackendIDs(raw)
	if err != nil {
		t.Fatalf("parse capability matrix backends: %v", err)
	}
	return backends
}

func repositoryPath(t *testing.T, parts ...string) string {
	t.Helper()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", ".."))
	return filepath.Join(append([]string{root}, parts...)...)
}
