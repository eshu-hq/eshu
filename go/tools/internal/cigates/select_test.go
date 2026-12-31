// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// buildRegistry builds a minimal in-memory registry for selector tests.
func buildRegistry(gates []cigates.Gate) *cigates.Registry {
	return &cigates.Registry{
		Version: "v1",
		Gates:   gates,
	}
}

func gate(id string, tier cigates.Tier, cat cigates.Category, triggers []string, local *cigates.Local, ciOnly string) cigates.Gate {
	return cigates.Gate{
		ID:           id,
		Name:         id,
		Category:     cat,
		Tier:         tier,
		Blocking:     true,
		Triggers:     triggers,
		Local:        local,
		CI:           cigates.CI{Workflow: "test.yml", Job: "test"},
		Requirements: []cigates.Requirement{cigates.ReqGo},
		CIOnlyReason: ciOnly,
	}
}

func localCmd(cmd string) *cigates.Local {
	return &cigates.Local{Command: cmd}
}

// TestSelect_DocsLane proves docs-gate selection under a category filter: a
// reference-doc change selects the reference docs gate under category=docs
// while a same-lane gate with a disjoint trigger stays out and a Go-only
// gate is filtered out, and a guide change selects the guide gate.
// (Retired the #4216 frontend-lane test with the frontend category in
// #13499: the console and product-site trees it selected for left this
// repository in #13493, so the lane now proves the same semantics on
// live doc trees.)
func TestSelect_DocsLane(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("docs-guides", cigates.TierPrePush, cigates.CategoryDocs,
			[]string{"docs/public/guides/**"}, localCmd("bash scripts/verify-docs-guides.sh"), ""),
		gate("docs-reference", cigates.TierPrePush, cigates.CategoryDocs,
			[]string{"docs/public/reference/**"}, localCmd("bash scripts/verify-docs-reference.sh"), ""),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash x"), ""),
	})

	refSel := cigates.FilterByCategory(
		reg.Select([]string{"docs/public/reference/local-testing.md"}, cigates.TierPrePush),
		[]cigates.Category{cigates.CategoryDocs},
	)
	sel := collectSelected(refSel)
	if _, ok := sel["docs-reference"]; !ok {
		t.Error("reference change should select docs-reference under category=docs")
	}
	if _, ok := sel["docs-guides"]; ok {
		t.Error("reference change should NOT select docs-guides (guides trigger)")
	}
	if _, ok := sel["go-lint"]; ok {
		t.Error("go-lint (hygiene) should be filtered out of the docs lane")
	}

	guideSel := cigates.FilterByCategory(
		reg.Select([]string{"docs/public/guides/collector-authoring.md"}, cigates.TierPrePush),
		[]cigates.Category{cigates.CategoryDocs},
	)
	if _, ok := collectSelected(guideSel)["docs-guides"]; !ok {
		t.Error("guide change should select docs-guides")
	}
}

// TestSelect_SecurityLane proves the #4217 security-gate selection: a go.sum
// change selects the dependency scanner (govulncheck), and a Dockerfile
// change selects the Trivy filesystem scan, all under category=security.
func TestSelect_SecurityLane(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("govulncheck", cigates.TierPrePush, cigates.CategorySecurity,
			[]string{"go/go.mod", "go/go.sum", "go/**/*.go"}, localCmd("bash scripts/dev/precommit-go.sh govulncheck"), ""),
		gate("trivy-fs", cigates.TierPrePush, cigates.CategorySecurity,
			[]string{"Dockerfile", "deploy/**"}, localCmd("bash scripts/dev/trivy-fs-local.sh"), ""),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash x"), ""),
	})

	depSel := collectSelected(cigates.FilterByCategory(
		reg.Select([]string{"go/go.sum"}, cigates.TierPrePush),
		[]cigates.Category{cigates.CategorySecurity},
	))
	if _, ok := depSel["govulncheck"]; !ok {
		t.Error("go.sum change should select govulncheck")
	}
	if _, ok := depSel["trivy-fs"]; ok {
		t.Error("go.sum change should NOT select trivy-fs (Dockerfile/deploy trigger)")
	}
	if _, ok := depSel["go-lint"]; ok {
		t.Error("go-lint (hygiene) should be filtered out of the security lane")
	}

	deploySel := collectSelected(cigates.FilterByCategory(
		reg.Select([]string{"Dockerfile"}, cigates.TierPrePush),
		[]cigates.Category{cigates.CategorySecurity},
	))
	if _, ok := deploySel["trivy-fs"]; !ok {
		t.Error("Dockerfile change should select trivy-fs")
	}
}

// TestSelect_RaceLane proves the #4215 race-gate selection: a graph-write
// package change selects the targeted race-graph-writes gate (category race),
// while a non-graph Go change does not — so pre-pr's lane 2 (scoped race) owns
// the latter.
func TestSelect_RaceLane(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("race-graph-writes", cigates.TierPrePR, cigates.CategoryRace,
			[]string{
				"go/internal/storage/cypher/**", "go/internal/reducer/**",
				"go/internal/projector/**", "go/internal/correlation/**",
				"go/internal/content/shape/**", "go/internal/relationships/**",
			},
			localCmd("cd go && go test -race ./internal/reducer/..."), ""),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint-all"), ""),
	})

	// A reducer (graph-write) change selects the race gate under category=race.
	graphSel := cigates.FilterByCategory(
		reg.Select([]string{"go/internal/reducer/handler.go"}, cigates.TierPrePR),
		[]cigates.Category{cigates.CategoryRace},
	)
	if _, ok := collectSelected(graphSel)["race-graph-writes"]; !ok {
		t.Error("reducer change should select race-graph-writes under category=race")
	}

	// A non-graph Go change does NOT select the targeted race gate (pre-pr lane
	// 2's scoped race covers it instead).
	otherSel := cigates.FilterByCategory(
		reg.Select([]string{"go/internal/queueclient/client.go"}, cigates.TierPrePR),
		[]cigates.Category{cigates.CategoryRace},
	)
	if _, ok := collectSelected(otherSel)["race-graph-writes"]; ok {
		t.Error("non-graph change should NOT select race-graph-writes")
	}
}

// TestUncoveredPaths_ExcludesRunnableRaceGates proves the #4215 scoped-race
// exclusion is registry-derived: a path covered by any locally-runnable race
// gate (graph-write OR replay) is excluded, while a path covered only by a
// CI-only race gate, or by no race gate, is returned for local scoped racing.
func TestUncoveredPaths_ExcludesRunnableRaceGates(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("race-graph-writes", cigates.TierPrePR, cigates.CategoryRace,
			[]string{"go/internal/reducer/**"}, localCmd("cd go && go test -race ./internal/reducer/..."), ""),
		gate("go-test-race", cigates.TierPrePR, cigates.CategoryRace,
			[]string{"go/tools/internal/replay/inputtape/**"}, localCmd("cd go && go test -race ./internal/replay/inputtape/..."), ""),
		// CI-only race gate (Local==nil): must NOT suppress local scoped racing.
		ciOnlyRaceGate("reducer-contention", []string{"schema/data-plane/postgres/**"}),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash x"), ""),
	})
	changed := []string{
		"go/internal/reducer/r.go",                // covered (race-graph-writes, runnable)
		"go/tools/internal/replay/inputtape/i.go", // covered (go-test-race, runnable)
		"go/internal/queueclient/q.go",            // covered by no race gate
		"schema/data-plane/postgres/0001.sql",     // covered only by CI-only gate
	}
	got := reg.UncoveredPaths(changed, []cigates.Category{cigates.CategoryRace}, cigates.TierPrePR)
	want := map[string]bool{
		"go/internal/queueclient/q.go":        true,
		"schema/data-plane/postgres/0001.sql": true,
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d uncovered, got %d: %v", len(want), len(got), got)
	}
	for _, p := range got {
		if !want[p] {
			t.Errorf("path %q should have been covered (excluded), but was returned uncovered", p)
		}
	}
}

func ciOnlyRaceGate(id string, triggers []string) cigates.Gate {
	return cigates.Gate{
		ID: id, Name: id, Category: cigates.CategoryRace, Tier: cigates.TierPrePR,
		Blocking: true, Triggers: triggers, Local: nil,
		CI:           cigates.CI{Workflow: "reducer-contention-gate.yml", Job: "x"},
		Requirements: []cigates.Requirement{cigates.ReqGo, cigates.ReqPostgres},
		CIOnlyReason: "needs Postgres",
	}
}

// TestFilterByCategory_KeepsRequestedDropsOthers proves the #4214 category
// filter: a Go change selects both a hygiene and an exactness gate, but
// filtering to "exactness" leaves only the exactness gate selected while the
// hygiene gate becomes skipped with a category reason (not dropped from the
// list). This is what lets `make pre-pr` run only the exactness/telemetry lane.
func TestFilterByCategory_KeepsRequestedDropsOthers(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("openapi-surface", cigates.TierPrePR, cigates.CategoryExactness,
			[]string{"go/internal/query/**"}, localCmd("bash scripts/verify-openapi.sh"), ""),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint-all"), ""),
	})
	changed := []string{"go/internal/query/handler.go"}

	// Without a filter both are selected.
	base := reg.Select(changed, cigates.TierPrePR)
	if s := collectSelected(base); len(s) != 2 {
		t.Fatalf("expected 2 selected without filter, got %d", len(s))
	}

	// Filtered to exactness, only openapi-surface remains selected.
	filtered := cigates.FilterByCategory(base, []cigates.Category{cigates.CategoryExactness})
	selected := collectSelected(filtered)
	skipped := collectSkipped(filtered)
	if _, ok := selected["openapi-surface"]; !ok {
		t.Error("openapi-surface (exactness) should stay selected")
	}
	if _, ok := selected["go-lint"]; ok {
		t.Error("go-lint (hygiene) should be filtered out")
	}
	if _, ok := skipped["go-lint"]; !ok {
		t.Error("go-lint should be reported as skipped, not dropped")
	}

	// Empty category list is a no-op.
	if got := len(collectSelected(cigates.FilterByCategory(base, nil))); got != 2 {
		t.Errorf("empty filter should be a no-op; expected 2 selected, got %d", got)
	}
}

func TestSelect_DocOnlyChangeSelectsOnlyDocsGate(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("docs-build-changed", cigates.TierPrePush, cigates.CategoryDocs,
			[]string{"docs/**"}, localCmd("bash scripts/verify/docs-build-changed.sh"), ""),
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint"), ""),
	})
	changed := []string{"docs/public/reference/local-testing.md"}
	sels := reg.Select(changed, cigates.TierPrePR)

	selected := collectSelected(sels)
	skipped := collectSkipped(sels)

	if _, ok := selected["docs-build-changed"]; !ok {
		t.Error("docs-build-changed should be selected")
	}
	if _, ok := selected["go-lint"]; ok {
		t.Error("go-lint should NOT be selected for docs-only change")
	}
	if _, ok := skipped["go-lint"]; !ok {
		t.Error("go-lint should be in skipped")
	}
}

func TestSelect_GoChangeSelectsGoGate(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint"), ""),
		gate("docs-build-changed", cigates.TierPrePush, cigates.CategoryDocs,
			[]string{"docs/**"}, localCmd("bash scripts/verify/docs-build-changed.sh"), ""),
	})
	changed := []string{"go/internal/query/handler.go"}
	sels := reg.Select(changed, cigates.TierPrePR)
	selected := collectSelected(sels)
	if _, ok := selected["go-lint"]; !ok {
		t.Error("go-lint should be selected for Go file change")
	}
	if _, ok := selected["docs-build-changed"]; ok {
		t.Error("docs-build-changed should not be selected for Go file change")
	}
}

func TestSelect_TierPreCommitExcludesPrePROnlyGate(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("pre-commit-gate", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint"), ""),
		gate("pre-pr-gate", cigates.TierPrePR, cigates.CategoryExactness,
			[]string{"go/**"}, localCmd("bash scripts/verify-openapi.sh"), ""),
	})
	changed := []string{"go/internal/foo.go"}
	sels := reg.Select(changed, cigates.TierPreCommit)
	selected := collectSelected(sels)
	skipped := collectSkipped(sels)
	if _, ok := selected["pre-commit-gate"]; !ok {
		t.Error("pre-commit-gate should be selected at tier pre-commit")
	}
	if _, ok := selected["pre-pr-gate"]; ok {
		t.Error("pre-pr-gate should NOT be selected at tier pre-commit")
	}
	// pre-pr-gate should appear in skipped with a tier reason
	if _, ok := skipped["pre-pr-gate"]; !ok {
		t.Error("pre-pr-gate should be in skipped")
	}
}

func TestSelect_CIHeavyNeverSelectedLocally(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("ci-heavy-gate", cigates.TierCIHeavy, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/heavy.sh"), ""),
	})
	changed := []string{"go/internal/foo.go"}
	sels := reg.Select(changed, cigates.TierPrePR)
	for _, s := range sels {
		if s.Gate.ID == "ci-heavy-gate" && s.Selected {
			t.Error("ci-heavy gate must not be selected at pre-pr tier")
		}
	}
}

func TestSelect_CIOnlyGateNotSelected(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("ci-only-gate", cigates.TierPrePR, cigates.CategoryHygiene,
			[]string{"go/**"}, nil, "needs Docker"),
	})
	changed := []string{"go/internal/foo.go"}
	sels := reg.Select(changed, cigates.TierPrePR)
	ciOnly := collectCIOnly(sels)
	if _, ok := ciOnly["ci-only-gate"]; !ok {
		t.Error("ci-only-gate should appear in ci_only list")
	}
	selected := collectSelected(sels)
	if _, ok := selected["ci-only-gate"]; ok {
		t.Error("ci-only-gate must not be in selected list")
	}
}

func TestSelect_RegistryOrder(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("gate-b", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/b.sh"), ""),
		gate("gate-a", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/a.sh"), ""),
	})
	changed := []string{"go/internal/foo.go"}
	sels := reg.Select(changed, cigates.TierPrePR)
	if len(sels) != 2 {
		t.Fatalf("expected 2 selections, got %d", len(sels))
	}
	if sels[0].Gate.ID != "gate-b" || sels[1].Gate.ID != "gate-a" {
		t.Errorf("order not preserved: got %q, %q", sels[0].Gate.ID, sels[1].Gate.ID)
	}
}

func TestSelect_NoChangedPaths(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint"), ""),
	})
	sels := reg.Select(nil, cigates.TierPrePR)
	selected := collectSelected(sels)
	if _, ok := selected["go-lint"]; ok {
		t.Error("go-lint should not be selected when no paths changed")
	}
}

func TestSelect_ReasonContainsTrigger(t *testing.T) {
	t.Parallel()
	reg := buildRegistry([]cigates.Gate{
		gate("go-lint", cigates.TierPreCommit, cigates.CategoryHygiene,
			[]string{"go/**"}, localCmd("bash scripts/dev/precommit-go.sh lint"), ""),
	})
	changed := []string{"go/internal/foo.go"}
	sels := reg.Select(changed, cigates.TierPrePR)
	for _, s := range sels {
		if s.Gate.ID == "go-lint" && s.Selected {
			if s.Reason == "" {
				t.Error("selected gate should have non-empty reason")
			}
			return
		}
	}
	t.Error("go-lint not found in selections")
}

// helpers

func collectSelected(sels []cigates.Selection) map[string]cigates.Selection {
	m := make(map[string]cigates.Selection)
	for _, s := range sels {
		if s.Selected && s.Gate.Local != nil {
			m[s.Gate.ID] = s
		}
	}
	return m
}

func collectSkipped(sels []cigates.Selection) map[string]cigates.Selection {
	m := make(map[string]cigates.Selection)
	for _, s := range sels {
		if !s.Selected && s.Gate.Local != nil && s.Gate.CIOnlyReason == "" {
			m[s.Gate.ID] = s
		}
	}
	return m
}

func collectCIOnly(sels []cigates.Selection) map[string]cigates.Selection {
	m := make(map[string]cigates.Selection)
	for _, s := range sels {
		if s.Gate.CIOnlyReason != "" {
			m[s.Gate.ID] = s
		}
	}
	return m
}
