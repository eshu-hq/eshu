// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"errors"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplanmanifest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDecodeRegistryFileTrailingDocumentErrors(t *testing.T) {
	t.Parallel()

	baseRegistry := `version: v1
gates:
  - id: g1
    name: Gate 1
    category: hygiene
    tier: pre-pr
    blocking: true
    triggers: ["go/**"]
    ci:
      workflow: test.yml
      job: test
`

	t.Run("wraps yaml error on malformed trailing document", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ci-gates.v1.yaml")
		if err := os.WriteFile(path, []byte(baseRegistry+"---\n[unterminated\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := decodeRegistryFile(path)
		if err == nil {
			t.Fatal("decodeRegistryFile() error = nil, want trailing YAML error")
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("decodeRegistryFile() error = %v, want wrapped YAML error", err)
		}
	})

	t.Run("extra valid document has clean message without nil", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ci-gates.v1.yaml")
		if err := os.WriteFile(path, []byte(baseRegistry+"---\nextra: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := decodeRegistryFile(path)
		if err == nil {
			t.Fatal("decodeRegistryFile() error = nil, want extra document error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("decodeRegistryFile() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

func TestLoadGateFragmentsTrailingDocumentErrors(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T, fragmentContent string) string {
		t.Helper()
		root := t.TempDir()
		fragDir := filepath.Join(root, "ci-gates.d")
		if err := os.MkdirAll(fragDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fragDir, "core.yaml"), []byte(fragmentContent), 0o600); err != nil {
			t.Fatal(err)
		}
		regPath := filepath.Join(root, "ci-gates.v1.yaml")
		if err := os.WriteFile(regPath, []byte("version: v1\ngate_fragments:\n  - ci-gates.d/core.yaml\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return regPath
	}

	baseFragment := `version: v1
gates:
  - id: g1
    name: Gate 1
    category: hygiene
    tier: pre-pr
    blocking: true
    triggers: ["go/**"]
    ci:
      workflow: test.yml
      job: test
`

	t.Run("wraps yaml error on malformed trailing document in fragment", func(t *testing.T) {
		t.Parallel()
		regPath := setup(t, baseFragment+"---\n[unterminated\n")
		_, err := decodeRegistryFile(regPath)
		if err == nil {
			t.Fatal("decodeRegistryFile() error = nil, want fragment trailing YAML error")
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("decodeRegistryFile() error = %v, want wrapped YAML error", err)
		}
	})

	t.Run("extra valid document in fragment has clean message without nil", func(t *testing.T) {
		t.Parallel()
		regPath := setup(t, baseFragment+"---\nextra: true\n")
		_, err := decodeRegistryFile(regPath)
		if err == nil {
			t.Fatal("decodeRegistryFile() error = nil, want fragment extra document error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("decodeRegistryFile() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

func TestDornyFiltersFileErrorHandling(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T, filterContent string) string {
		t.Helper()
		root := t.TempDir()
		wfDir := filepath.Join(root, ".github", "workflows")
		filterDir := filepath.Join(root, ".github", "filters")
		for _, dir := range []string{wfDir, filterDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(filterDir, "paths.yml"), []byte(filterContent), 0o600); err != nil {
			t.Fatal(err)
		}
		wfPath := filepath.Join(wfDir, "test.yml")
		wf := "name: Test\njobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: .github/filters/paths.yml\n"
		if err := os.WriteFile(wfPath, []byte(wf), 0o600); err != nil {
			t.Fatal(err)
		}
		return wfPath
	}

	t.Run("wraps yaml error on malformed filters file", func(t *testing.T) {
		t.Parallel()
		wfPath := setup(t, "code: not-a-list\n")
		_, _, err := dorny.DornyFiltersFile(wfPath)
		if err == nil {
			t.Fatal("dorny.DornyFiltersFile() error = nil, want malformed YAML error")
		}
		var typeErr *yaml.TypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("dorny.DornyFiltersFile() error = %v, want wrapped *yaml.TypeError", err)
		}
	})

	t.Run("empty filters file has clean message without nil", func(t *testing.T) {
		t.Parallel()
		wfPath := setup(t, "{}\n")
		_, _, err := dorny.DornyFiltersFile(wfPath)
		if err == nil {
			t.Fatal("dorny.DornyFiltersFile() error = nil, want empty filters error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("dorny.DornyFiltersFile() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

func TestParsePRPlanFragmentTrailingDocumentErrors(t *testing.T) {
	t.Parallel()

	base := `schema_version: 1
workflows:
  - file: leaf.yml
    name: Leaf
    synchronize: true
    jobs: [check]
`

	t.Run("wraps yaml error on malformed trailing document", func(t *testing.T) {
		t.Parallel()
		_, err := prplanmanifest.ParsePRPlanFragment([]byte(base + "---\n[unterminated\n"))
		if err == nil {
			t.Fatal("prplanmanifest.ParsePRPlanFragment() error = nil, want trailing YAML error")
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("prplanmanifest.ParsePRPlanFragment() error = %v, want wrapped YAML error", err)
		}
	})

	t.Run("extra valid document has clean message without nil", func(t *testing.T) {
		t.Parallel()
		_, err := prplanmanifest.ParsePRPlanFragment([]byte(base + "---\nextra: true\n"))
		if err == nil {
			t.Fatal("prplanmanifest.ParsePRPlanFragment() error = nil, want extra document error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("prplanmanifest.ParsePRPlanFragment() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

func TestResolveDornyFiltersRefErrorHandling(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T, filterContent string) string {
		t.Helper()
		root := t.TempDir()
		filterDir := filepath.Join(root, ".github", "filters")
		if err := os.MkdirAll(filterDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filterDir, "paths.yml"), []byte(filterContent), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("wraps yaml error on malformed filters ref", func(t *testing.T) {
		t.Parallel()
		root := setup(t, "code: not-a-list\n")
		_, err := dorny.ResolveDornyFiltersRef(root, ".github/filters/paths.yml")
		if err == nil {
			t.Fatal("dorny.ResolveDornyFiltersRef() error = nil, want malformed YAML error")
		}
		var typeErr *yaml.TypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("dorny.ResolveDornyFiltersRef() error = %v, want wrapped *yaml.TypeError", err)
		}
	})

	t.Run("empty filters ref has clean message without nil", func(t *testing.T) {
		t.Parallel()
		root := setup(t, "{}\n")
		_, err := dorny.ResolveDornyFiltersRef(root, ".github/filters/paths.yml")
		if err == nil {
			t.Fatal("dorny.ResolveDornyFiltersRef() error = nil, want empty filters error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("dorny.ResolveDornyFiltersRef() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}
