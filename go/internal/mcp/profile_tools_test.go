// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	codedivergencetools "github.com/eshu-hq/eshu/go/internal/mcp/code/divergence"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"gopkg.in/yaml.v3"
)

// toolsListNames walks every tools/list page of s over HTTP and returns the
// listed tool names in order.
func toolsListNames(t *testing.T, s *Server) []string {
	t.Helper()
	return walkListedNames(t, s, "")
}

func profileTestServer(profile querycontract.QueryProfile, opts ...ServerOption) *Server {
	mux := http.NewServeMux()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return NewServer(mux, logger, append([]ServerOption{WithQueryProfile(profile)}, opts...)...)
}

// TestToolsListHidesCodeDivergenceOnProduction is the #7726 contract: the
// code-divergence tools are unsupported on the production profile
// (capability-matrix code_divergence.findings, ProductionMax nil), so a
// production-profile server must not advertise them.
func TestToolsListHidesCodeDivergenceOnProduction(t *testing.T) {
	names := toolsListNames(t, profileTestServer(querycontract.ProfileProduction))
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		listed[name] = true
	}
	for _, tool := range codedivergencetools.Tools() {
		if listed[tool.Name] {
			t.Errorf("tools/list on production lists %q, want hidden", tool.Name)
		}
	}
	if got, want := len(names), len(ReadOnlyTools())-len(productionHiddenToolNames()); got != want {
		t.Errorf("tools/list on production lists %d tools, want %d", got, want)
	}
	if !listed[ReadOnlyTools()[0].Name] {
		t.Errorf("tools/list on production hides %q, want listed", ReadOnlyTools()[0].Name)
	}
}

// TestToolsListHidesCompareCodePathsOnProduction is the #7933
// discovery-parity contract: call_graph.compare_code_paths is
// production-unsupported in the capability matrix (production claim deferred
// until remote validation lands), so a production-profile server must not
// advertise compare_code_paths, while every local tier still does.
func TestToolsListHidesCompareCodePathsOnProduction(t *testing.T) {
	names := toolsListNames(t, profileTestServer(querycontract.ProfileProduction))
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		listed[name] = true
	}
	if listed["compare_code_paths"] {
		t.Errorf("tools/list on production lists %q, want hidden", "compare_code_paths")
	}
	if got, want := len(names), len(ReadOnlyTools())-len(productionHiddenToolNames()); got != want {
		t.Errorf("tools/list on production lists %d tools, want %d", got, want)
	}

	for _, profile := range []querycontract.QueryProfile{
		querycontract.ProfileLocalLightweight,
		querycontract.ProfileLocalAuthoritative,
		querycontract.ProfileLocalFullStack,
	} {
		local := toolsListNames(t, profileTestServer(profile))
		found := false
		for _, name := range local {
			if name == "compare_code_paths" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("tools/list on %s hides %q, want listed", profile, "compare_code_paths")
		}
	}
}

// TestFilterToolsForProfileComparePathsAbsent covers the absence case: a
// production-profile surface that never carried compare_code_paths (or the
// divergence family) passes through the filter unchanged, and a
// non-production profile keeps the full list as-is.
func TestFilterToolsForProfileComparePathsAbsent(t *testing.T) {
	surface := []ToolDefinition{{Name: "find_code"}, {Name: "find_symbol"}}
	kept := filterToolsForProfile(surface, querycontract.ProfileProduction)
	if len(kept) != len(surface) {
		t.Fatalf("production filter on surface without hidden tools kept %d, want %d", len(kept), len(surface))
	}
	for i := range surface {
		if kept[i].Name != surface[i].Name {
			t.Fatalf("production filter reordered tool %d: %q, want %q", i, kept[i].Name, surface[i].Name)
		}
	}

	full := ReadOnlyTools()
	if got := filterToolsForProfile(full, querycontract.ProfileLocalAuthoritative); len(got) != len(full) {
		t.Errorf("local_authoritative filter kept %d tools, want %d", len(got), len(full))
	}
}

// TestToolsListShowsCodeDivergenceOnLocalProfiles proves the filter is
// production-only: every local profile and the default server (no profile
// option) list the full surface including the divergence family.
func TestToolsListShowsCodeDivergenceOnLocalProfiles(t *testing.T) {
	profiles := []querycontract.QueryProfile{
		querycontract.ProfileLocalLightweight,
		querycontract.ProfileLocalAuthoritative,
		querycontract.ProfileLocalFullStack,
	}
	for _, profile := range profiles {
		names := toolsListNames(t, profileTestServer(profile))
		listed := make(map[string]bool, len(names))
		for _, name := range names {
			listed[name] = true
		}
		for _, tool := range codedivergencetools.Tools() {
			if !listed[tool.Name] {
				t.Errorf("tools/list on %s hides %q, want listed", profile, tool.Name)
			}
		}
		if got, want := len(names), len(ReadOnlyTools()); got != want {
			t.Errorf("tools/list on %s lists %d tools, want %d", profile, got, want)
		}
	}

	// No profile option: the long-standing full list, unchanged.
	mux := http.NewServeMux()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	names := toolsListNames(t, NewServer(mux, logger))
	if got, want := len(names), len(ReadOnlyTools()); got != want {
		t.Errorf("default tools/list lists %d tools, want %d", got, want)
	}
}

// TestProductionHiddenToolsTrackDivergenceFamily locks the hidden set to the
// family's own registration plus the parity-covered compare_code_paths: a
// future fourth divergence tool hides automatically instead of leaking onto
// the production list.
func TestProductionHiddenToolsTrackDivergenceFamily(t *testing.T) {
	hidden := productionHiddenToolNames()
	family := codedivergencetools.Tools()
	if len(hidden) != len(family)+1 {
		t.Fatalf("hidden tools = %d, want %d (the divergence family plus compare_code_paths)", len(hidden), len(family)+1)
	}
	for _, tool := range family {
		if !hidden[tool.Name] {
			t.Errorf("hidden set lacks family tool %q", tool.Name)
		}
	}
	if !hidden["compare_code_paths"] {
		t.Errorf("hidden set lacks %q", "compare_code_paths")
	}
}

// matrixProfilesForTest mirrors the per-profile cells of one
// capability-matrix row: only the status field is needed here.
type matrixProfilesForTest map[string]struct {
	Status string `yaml:"status"`
}

// TestProductionHiddenToolsMatchCapabilityMatrix is the tripwire that keeps
// the hide list authoritative: every hidden tool must belong to a capability
// whose production cell is unsupported, and the matrix rows for
// code_divergence.findings and call_graph.compare_code_paths must name
// exactly the hidden tools. When remote validation lands and a row flips to
// supported, this test fails until the hide list is lifted with it.
func TestProductionHiddenToolsMatchCapabilityMatrix(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	specsDir := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", "..", "specs"))
	paths := []string{filepath.Join(specsDir, "capability-matrix.v1.yaml")}
	fragments, err := filepath.Glob(filepath.Join(specsDir, "capability-matrix", "*.yaml"))
	if err != nil {
		t.Fatalf("glob matrix fragments: %v", err)
	}
	paths = append(paths, fragments...)

	type matrixRow struct {
		Capability string                `yaml:"capability"`
		Tools      []string              `yaml:"tools"`
		Profiles   matrixProfilesForTest `yaml:"profiles"`
	}
	type matrixFile struct {
		Capabilities []matrixRow `yaml:"capabilities"`
	}
	rows := make(map[string]matrixRow)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var file matrixFile
		if err := yaml.Unmarshal(raw, &file); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, row := range file.Capabilities {
			rows[row.Capability] = row
		}
	}

	row, ok := rows["code_divergence.findings"]
	if !ok {
		t.Fatal("capability-matrix has no code_divergence.findings row")
	}
	if got := row.Profiles["production"].Status; got != "unsupported" {
		t.Errorf("code_divergence.findings production status = %q, want unsupported", got)
	}
	compareRow, ok := rows["call_graph.compare_code_paths"]
	if !ok {
		t.Fatal("capability-matrix has no call_graph.compare_code_paths row")
	}
	if got := compareRow.Profiles["production"].Status; got != "unsupported" {
		t.Errorf("call_graph.compare_code_paths production status = %q, want unsupported", got)
	}
	hidden := productionHiddenToolNames()
	matrixTools := append(append([]string{}, row.Tools...), compareRow.Tools...)
	if len(matrixTools) != len(hidden) {
		t.Fatalf("matrix rows name %d tools, hidden set has %d", len(matrixTools), len(hidden))
	}
	for _, name := range matrixTools {
		if !hidden[name] {
			t.Errorf("matrix tool %q is not in the production hidden set", name)
		}
	}
}
