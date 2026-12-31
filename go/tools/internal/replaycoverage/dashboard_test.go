// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package replaycoverage

import (
	"bytes"
	"strings"
	"testing"
)

// sampleReport builds a small reconciliation-derived report covering all four
// statuses for renderer tests.
func sampleReport(t *testing.T, blocking bool) CoverageReport {
	t.Helper()
	cov := Coverage{
		Surfaces: []SurfaceCoverage{
			{
				Surface:  SupportedSurface{Registry: RegistrySurfaceInventory, Key: "collector:aws"},
				Status:   StatusCovered,
				Scenario: &CoverageEntry{Scenario: ScenarioCassette, ScenarioType: ScenarioTypeBaseline, Ref: "testdata/cassettes/cloudresource/x.json", ProofGate: "golden-corpus-gate"},
				Detail:   "artifact present",
			},
			{
				Surface:      SupportedSurface{Registry: RegistrySurfaceInventory, Key: "collector:webhook"},
				ScenarioType: ScenarioTypeFault,
				Status:       StatusUncovered,
				Detail:       "no replay scenario mapped for required scenario_type fault",
			},
			{
				Surface:  SupportedSurface{Registry: RegistryParserLedger, Key: "parser:hcl"},
				Status:   StatusCovered,
				Scenario: &CoverageEntry{Scenario: ScenarioParserFixture, ScenarioType: ScenarioTypeBaseline, Ref: "go/x/hcl.fixture.json", ProofGate: "parserfixture-tests"},
				Detail:   "artifact present",
			},
			{
				Surface:  SupportedSurface{Registry: RegistryFactKind, Key: "read_surface:GET /api/v0/images"},
				Status:   StatusUnresolved,
				Scenario: &CoverageEntry{Scenario: ScenarioAPIMCPGolden, ScenarioType: ScenarioTypeBaseline, Ref: "missing-shape", ProofGate: "golden-corpus-gate"},
				Detail:   "snapshot has no query shape",
			},
			{
				Surface:      SupportedSurface{Registry: RegistrySurfaceInventory, Key: "collector:git"},
				ScenarioType: ScenarioTypeBaseline,
				Status:       StatusExempt,
				Exemption:    &Exemption{Surface: "collector:git", Reason: "filesystem-native\ncollector | audited"},
				Detail:       "filesystem-native\ncollector | audited",
			},
		},
	}
	return BuildReport(cov, blocking)
}

func TestRenderDashboardIsDeterministic(t *testing.T) {
	rep := sampleReport(t, false)
	a := RenderDashboard(rep)
	b := RenderDashboard(rep)
	if !bytes.Equal(a, b) {
		t.Fatal("RenderDashboard is not deterministic for the same report")
	}
}

func TestRenderDashboardShowsAxesGapsAndCovered(t *testing.T) {
	out := string(RenderDashboard(sampleReport(t, false)))

	for _, want := range []string{
		DashboardGeneratedMarker,
		"# Replay coverage",
		"## Coverage by axis",
		"## Coverage by scenario type",
		"Collectors",
		"Parsers",
		"Read surfaces (API/MCP)",
		"## Gaps — surfaces still needing a replay scenario",
		"`collector:webhook`",               // an uncovered surface is named
		"`read_surface:GET /api/v0/images`", // an unresolved surface is named
		"_unresolved: manifest entry present but artifact missing_",
		"## Covered surfaces",
		"`collector:aws`",
		"baseline",
		"fault",
		"golden-corpus-gate",
		"`testdata/cassettes/cloudresource/x.json`",
		"| Surface | Scenario type | Scenario | Proof gate | Artifact / exemption reason |",
		"| `collector:git` | baseline | exempt | — | filesystem-native collector \\| audited |",
		"mode: advisory",
		"Every non-exempt required surface maps to a committed scenario and the named proof gate that must pass",
		"Exempt rows carry the audited reason that a proof class does not apply",
		"The inventory check itself is credential-free and Docker-free",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if strings.Contains(out, "credential-free, Docker-free replay scenario") {
		t.Error("dashboard must not claim backend-required replay scenarios are Docker-free")
	}
	if strings.Contains(out, "Each row maps to a committed scenario") {
		t.Error("dashboard must not claim exempt rows have scenarios and proof gates")
	}
}

func TestRenderDashboardBlockingModeAndCounts(t *testing.T) {
	out := string(RenderDashboard(sampleReport(t, true)))
	if !strings.Contains(out, "mode: blocking") {
		t.Error("blocking report must render mode: blocking")
	}
	// 5 surfaces, 3 covered+exempt, 2 gaps (1 uncovered + 1 unresolved).
	if !strings.Contains(out, "3/5 surfaces satisfied") {
		t.Errorf("overall tally wrong; got:\n%s", out)
	}
	if !strings.Contains(out, "2 surface(s) uncovered or unresolved") {
		t.Errorf("gap count wrong; got:\n%s", out)
	}
}

func TestRenderDashboardAllCoveredCelebrates(t *testing.T) {
	cov := Coverage{Surfaces: []SurfaceCoverage{
		{
			Surface:  SupportedSurface{Registry: RegistryParserLedger, Key: "parser:hcl"},
			Status:   StatusCovered,
			Scenario: &CoverageEntry{Scenario: ScenarioParserFixture, ScenarioType: ScenarioTypeBaseline, Ref: "x", ProofGate: "parserfixture-tests"},
		},
		{
			Surface:      SupportedSurface{Registry: RegistrySurfaceInventory, Key: "collector:git"},
			ScenarioType: ScenarioTypeBaseline,
			Status:       StatusExempt,
			Exemption:    &Exemption{Surface: "collector:git", Reason: "filesystem-native collector"},
			Detail:       "filesystem-native collector",
		},
	}}
	out := string(RenderDashboard(BuildReport(cov, true)))
	if !strings.Contains(out, "Every non-exempt required surface has a replay scenario; exemptions carry audited reasons") {
		t.Errorf("all-covered dashboard should show the no-gaps message; got:\n%s", out)
	}
	if strings.Contains(out, "Every supported surface has a replay scenario") {
		t.Error("no-gaps message must not claim exempt surfaces have replay scenarios")
	}
}

func TestRenderDashboardLanguageScoreboardSection(t *testing.T) {
	rep := sampleReport(t, true)
	rep.LanguageScoreboard = BuildLanguageScoreboard(
		LanguageLedger{Languages: []LanguageLedgerEntry{{Language: "go"}, {Language: "rust"}, {Language: "c"}}},
		[]Exemption{{Surface: "language:go", Reason: "exercised end-to-end by the golden-corpus 20-repo corpus"}},
		[]SurfaceCoverage{{
			Surface:      SupportedSurface{Registry: RegistryParserLedger, Key: "parser:rust"},
			ScenarioType: ScenarioTypeBaseline,
			Status:       StatusCovered,
			Scenario: &CoverageEntry{
				Surface:      "parser:rust",
				Scenario:     ScenarioParserFixture,
				ScenarioType: ScenarioTypeBaseline,
				Ref:          "go/tools/internal/replay/parserfixture/testdata/fixtures/rust.fixture.json",
				ProofGate:    "parserfixture-tests",
			},
		}},
	)
	out := string(RenderDashboard(rep))
	for _, want := range []string{
		"## Language parser coverage",
		"2/3 languages satisfied",
		"1 corpus-exercised, 1 parser-fixture, 1 uncovered",
		"Uncovered (1)",
		"`c`",
		"parser fixture-backfill worklist",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("scoreboard dashboard missing %q", want)
		}
	}
	// An exempt language is not listed as uncovered.
	if strings.Contains(out, "- `go`") {
		t.Error("exempt language go must not appear in the uncovered list")
	}
	if strings.Contains(out, "- `rust`") {
		t.Error("fixture-covered language rust must not appear in the uncovered list")
	}
}

func TestRenderDashboardOmitsEmptyLanguageScoreboard(t *testing.T) {
	// Renderer-only reports (no ledger loaded) must not emit the section.
	out := string(RenderDashboard(sampleReport(t, false)))
	if strings.Contains(out, "## Language parser coverage") {
		t.Error("empty language scoreboard must be omitted, not rendered")
	}
}

// TestDashboardGeneratedMarkerNamesToolsCommand pins the refresh command in
// the generated-dashboard marker: replay-coverage-gate lives in the nested
// go/tools module (#13507), so the marker must not send contributors to
// the vacated go/cmd path.
func TestDashboardGeneratedMarkerNamesToolsCommand(t *testing.T) {
	t.Parallel()
	if !strings.Contains(DashboardGeneratedMarker, "cd go/tools && go test ./cmd/replay-coverage-gate/ -update-dashboard") {
		t.Fatalf("DashboardGeneratedMarker = %q, want the go/tools refresh command", DashboardGeneratedMarker)
	}
	if strings.Contains(DashboardGeneratedMarker, "cd go &&") {
		t.Fatalf("DashboardGeneratedMarker still names the vacated go/cmd path: %q", DashboardGeneratedMarker)
	}
}
