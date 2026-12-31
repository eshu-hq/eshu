// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFamilyRegistry_RealSpec(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadFamilyRegistry(filepath.Join(root, "specs", FamilyRegistryFileName))
	if err != nil {
		t.Fatalf("LoadFamilyRegistry(real): %v", err)
	}
	if len(reg.Families) != 44 {
		t.Fatalf("len(reg.Families) = %d, want 44", len(reg.Families))
	}
	wantPrefix := []string{"sql_relationships", "code_calls", "documentation_edges", "rationale_edges"}
	gotNames := reg.Names()
	for i, want := range wantPrefix {
		if gotNames[i] != want {
			t.Errorf("Families[%d].Name = %q, want %q (pre-registry drive/assert order)", i, gotNames[i], want)
		}
	}
	if err := reg.ValidatePaths(root); err != nil {
		t.Fatalf("ValidatePaths(real): %v", err)
	}
}

func TestLoadFamilyRegistry_FailClosed(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	if _, err := LoadFamilyRegistry(filepath.Join(tmp, "missing.yaml")); err == nil {
		t.Fatal("missing file succeeded, want error")
	}

	cases := map[string]string{
		"empty":     "version: \"1\"\nfamilies: []\n",
		"bad_ver":   "version: \"2\"\nfamilies:\n  - name: a\n",
		"duplicate": "version: \"1\"\nfamilies:\n  - name: a\n    blocker_kind: none\n    shared_cell: 1\n    anchor: M1\n    cell_kind: custom\n    cassette_var: c\n    expected_var: e\n    fault_shared_drive: \"1\"\n    fault_cells: [cell_a]\n  - name: a\n    blocker_kind: none\n    shared_cell: 1\n    anchor: M2\n    cell_kind: custom\n    cassette_var: c\n    expected_var: e\n    fault_shared_drive: \"1\"\n    fault_cells: [cell_b]\n",
		"no_cells":  "version: \"1\"\nfamilies:\n  - name: a\n    blocker_kind: none\n    shared_cell: 1\n    anchor: M1\n    cell_kind: custom\n    cassette_var: c\n    expected_var: e\n    fault_shared_drive: \"1\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(tmp, name+".yaml")
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadFamilyRegistry(p); err == nil {
				t.Fatalf("LoadFamilyRegistry(%s) = nil, want error", name)
			}
		})
	}
}

func TestFamilyRegistryValidatePaths_CatchesMissingCitation(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	reg := FamilyRegistry{
		Version: "1",
		Families: []FamilyEntry{{
			Name:      "demo",
			Citations: []string{"go/does/not/exist.go"},
		}},
	}
	err := reg.ValidatePaths(tmp)
	if err == nil || !strings.Contains(err.Error(), "go/does/not/exist.go") {
		t.Fatalf("ValidatePaths(missing citation) = %v, want missing-path error", err)
	}
}
