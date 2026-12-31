// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// FamilyRegistryFileName is the declarative materialized-edge family registry
// filename under specs/ read by both Go tests/tooling and
// scripts/lib/ifa/family-registry.sh.
const FamilyRegistryFileName = "ifa-family-registry.v1.yaml"

// FamilyRegistry is the parsed representation of specs/ifa-family-registry.v1.yaml.
type FamilyRegistry struct {
	Version  string         `yaml:"version"`
	Families []FamilyEntry  `yaml:"families"`
	byName   map[string]int `yaml:"-"`
}

// FamilyEntry describes one materialized-edge family row in
// specs/ifa-family-registry.v1.yaml.
type FamilyEntry struct {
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

// LoadFamilyRegistry parses and validates specs/ifa-family-registry.v1.yaml,
// failing closed on missing files, unsupported versions, empty or duplicate
// families, or missing required fields.
func LoadFamilyRegistry(path string) (FamilyRegistry, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- caller supplies the repository registry spec path.
	if err != nil {
		return FamilyRegistry{}, fmt.Errorf("read family registry %s: %w", path, err)
	}
	var reg FamilyRegistry
	if err := yaml.Unmarshal(raw, &reg); err != nil {
		return FamilyRegistry{}, fmt.Errorf("parse family registry %s: %w", path, err)
	}
	if reg.Version != "1" {
		return FamilyRegistry{}, fmt.Errorf("family registry %s: unsupported version %q, want \"1\"", path, reg.Version)
	}
	if len(reg.Families) == 0 {
		return FamilyRegistry{}, fmt.Errorf("family registry %s: families list is empty", path)
	}
	reg.byName = make(map[string]int, len(reg.Families))
	for i, entry := range reg.Families {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: families[%d] has empty name", path, i)
		}
		if _, dup := reg.byName[name]; dup {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: duplicate family %q", path, name)
		}
		if strings.TrimSpace(entry.BlockerKind) == "" {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q missing blocker_kind", path, name)
		}
		if entry.SharedCell == nil || (*entry.SharedCell != 0 && *entry.SharedCell != 1) {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q shared_cell must be 0 or 1", path, name)
		}
		if strings.TrimSpace(entry.Anchor) == "" {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q missing anchor", path, name)
		}
		switch entry.CellKind {
		case "generic", "custom", "none":
		default:
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q invalid cell_kind %q", path, name, entry.CellKind)
		}
		if strings.TrimSpace(entry.CassetteVar) == "" || strings.TrimSpace(entry.ExpectedVar) == "" {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q missing cassette_var or expected_var", path, name)
		}
		if entry.FaultSharedDrive != "0" && entry.FaultSharedDrive != "1" {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q fault_shared_drive must be \"0\" or \"1\", got %q", path, name, entry.FaultSharedDrive)
		}
		if entry.CellKind != "none" && len(entry.FaultCells) == 0 {
			return FamilyRegistry{}, fmt.Errorf("family registry %s: family %q cell_kind=%q declares zero fault_cells", path, name, entry.CellKind)
		}
		reg.byName[name] = i
	}
	return reg, nil
}

// Family returns the entry for name when present.
func (r FamilyRegistry) Family(name string) (FamilyEntry, bool) {
	idx, ok := r.byName[name]
	if !ok {
		return FamilyEntry{}, false
	}
	return r.Families[idx], true
}

// Names returns all registered family names in declaration order.
func (r FamilyRegistry) Names() []string {
	out := make([]string, len(r.Families))
	for i, f := range r.Families {
		out[i] = f.Name
	}
	return out
}

// ValidatePaths verifies that every handler_go_file and citation path declared
// in the registry resolves to an existing regular file under repoRoot.
func (r FamilyRegistry) ValidatePaths(repoRoot string) error {
	for _, entry := range r.Families {
		if entry.HandlerGoFile != "" {
			info, err := os.Stat(filepath.Join(repoRoot, entry.HandlerGoFile))
			if err != nil || info.IsDir() {
				return fmt.Errorf("family %q handler_go_file %q does not exist under %s", entry.Name, entry.HandlerGoFile, repoRoot)
			}
		}
		if len(entry.Citations) == 0 {
			return fmt.Errorf("family %q declares zero citations", entry.Name)
		}
		for _, cite := range entry.Citations {
			info, err := os.Stat(filepath.Join(repoRoot, cite))
			if err != nil || info.IsDir() {
				return fmt.Errorf("family %q citation %q does not exist under %s", entry.Name, cite, repoRoot)
			}
		}
	}
	return nil
}
