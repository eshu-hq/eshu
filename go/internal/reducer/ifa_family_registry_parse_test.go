// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
	"gopkg.in/yaml.v3"
)

type ifaFamilyRegistryDoc struct {
	Version  string                 `yaml:"version"`
	Families []ifaFamilyRegistryRow `yaml:"families"`
}

type ifaFamilyRegistryRow struct {
	Name              string   `yaml:"name"`
	BlockerKind       string   `yaml:"blocker_kind"`
	WaitStage         *string  `yaml:"wait_stage"`
	WaitKey           *string  `yaml:"wait_key"`
	SharedCell        *int     `yaml:"shared_cell"`
	Anchor            string   `yaml:"anchor"`
	CellKind          string   `yaml:"cell_kind"`
	DriveFn           string   `yaml:"drive_fn"`
	AssertFn          string   `yaml:"assert_fn"`
	CassetteVar       string   `yaml:"cassette_var"`
	ExpectedVar       string   `yaml:"expected_var"`
	SharedExpectedVar string   `yaml:"shared_expected_var"`
	RetryBaselineVar  *string  `yaml:"retry_baseline_var"`
	FaultSharedDrive  string   `yaml:"fault_shared_drive"`
	HandlerGoFile     string   `yaml:"handler_go_file"`
	FaultCells        []string `yaml:"fault_cells"`
	Citations         []string `yaml:"citations"`
}

// ifaFamilyRegistryPath returns the absolute path to
// specs/ifa-family-registry.v1.yaml, the single declarative source of truth
// read by both scripts/lib/ifa/family-registry.sh and Go contract tests.
func ifaFamilyRegistryPath(t *testing.T) string {
	t.Helper()
	return reporoot.Join(t, "specs", "ifa-family-registry.v1.yaml")
}

func loadIfaFamilyRegistryDoc(path string) (ifaFamilyRegistryDoc, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ifaFamilyRegistryDoc{}, fmt.Errorf("read %s: %w", path, err)
	}
	var doc ifaFamilyRegistryDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return ifaFamilyRegistryDoc{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if doc.Version != "1" {
		return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: unsupported version %q, want \"1\"", path, doc.Version)
	}
	if len(doc.Families) == 0 {
		return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: families list is empty", path)
	}
	seen := make(map[string]struct{}, len(doc.Families))
	for i, row := range doc.Families {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: families[%d] has empty name", path, i)
		}
		if _, dup := seen[name]; dup {
			return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: duplicate family %q", path, name)
		}
		seen[name] = struct{}{}
		if strings.TrimSpace(row.BlockerKind) == "" {
			return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: family %q missing blocker_kind", path, name)
		}
		if strings.TrimSpace(row.Anchor) == "" {
			return ifaFamilyRegistryDoc{}, fmt.Errorf("%s: family %q missing anchor", path, name)
		}
	}
	return doc, nil
}

func mustLoadIfaFamilyRegistryDoc(t *testing.T, path string) ifaFamilyRegistryDoc {
	t.Helper()
	doc, err := loadIfaFamilyRegistryDoc(path)
	if err != nil {
		t.Fatalf("%v -- every gate that iterates specs/ifa-family-registry.v1.yaml would silently lose coverage, so this parser fails closed", err)
	}
	return doc
}

func parseIfaFamilyRegistryBlockerKinds(t *testing.T, registryPath string) map[string]string {
	t.Helper()
	doc := mustLoadIfaFamilyRegistryDoc(t, registryPath)
	out := make(map[string]string, len(doc.Families))
	for _, row := range doc.Families {
		out[row.Name] = row.BlockerKind
	}
	return out
}

func parseIfaFamilyRegistryWaitKeys(t *testing.T, registryPath string) map[string]string {
	t.Helper()
	doc := mustLoadIfaFamilyRegistryDoc(t, registryPath)
	out := make(map[string]string, len(doc.Families))
	for _, row := range doc.Families {
		if row.WaitKey != nil {
			out[row.Name] = *row.WaitKey
		}
	}
	return out
}

func parseIfaFamilyRegistryWaitStages(t *testing.T, registryPath string) map[string]string {
	t.Helper()
	doc := mustLoadIfaFamilyRegistryDoc(t, registryPath)
	out := make(map[string]string, len(doc.Families))
	for _, row := range doc.Families {
		if row.WaitStage != nil {
			out[row.Name] = *row.WaitStage
		}
	}
	return out
}

func parseIfaFamilyRegistryAnchors(t *testing.T, registryPath string) map[string]string {
	t.Helper()
	doc := mustLoadIfaFamilyRegistryDoc(t, registryPath)
	out := make(map[string]string, len(doc.Families))
	for _, row := range doc.Families {
		out[row.Name] = row.Anchor
	}
	return out
}

func TestLoadIfaFamilyRegistryDoc_FailClosed(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	if _, err := loadIfaFamilyRegistryDoc(filepath.Join(tmp, "missing.yaml")); err == nil {
		t.Fatal("missing file succeeded, want error")
	}
	cases := map[string]string{
		"empty families": "version: \"1\"\nfamilies: []\n",
		"bad version":    "version: \"2\"\nfamilies:\n  - name: foo\n    blocker_kind: none\n    anchor: MERGE\n",
		"duplicate name": "version: \"1\"\nfamilies:\n  - name: foo\n    blocker_kind: none\n    anchor: MERGE A\n  - name: foo\n    blocker_kind: none\n    anchor: MERGE B\n",
		"missing anchor": "version: \"1\"\nfamilies:\n  - name: foo\n    blocker_kind: none\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(tmp, strings.ReplaceAll(name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadIfaFamilyRegistryDoc(p); err == nil {
				t.Fatalf("loadIfaFamilyRegistryDoc(%s) = nil, want error", name)
			}
		})
	}
}

func TestIfaFamilyRegistryPathsExist(t *testing.T) {
	t.Parallel()

	doc := mustLoadIfaFamilyRegistryDoc(t, ifaFamilyRegistryPath(t))
	for _, row := range doc.Families {
		if row.HandlerGoFile != "" {
			if _, err := os.Stat(reporoot.Join(t, row.HandlerGoFile)); err != nil {
				t.Errorf("family %q handler_go_file %q missing: %v", row.Name, row.HandlerGoFile, err)
			}
		}
		if len(row.Citations) == 0 {
			t.Errorf("family %q declares zero citations", row.Name)
		}
		for _, cite := range row.Citations {
			if _, err := os.Stat(reporoot.Join(t, cite)); err != nil {
				t.Errorf("family %q citation %q missing: %v", row.Name, cite, err)
			}
		}
	}
}
