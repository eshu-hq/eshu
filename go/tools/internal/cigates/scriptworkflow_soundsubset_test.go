// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"path/filepath"
	"testing"
)

// package cigates (not cigates_test) so this test can call the unexported
// scriptWorkflowSoundSubset directly, the same internal-test-package pattern
// required_workflow_test.go and trivyskipdirs_csv_test.go already use in this
// directory.

// TestScriptWorkflowSoundSubsetCount pins scriptWorkflowSoundSubsetCount
// against a live re-derivation from the committed registry and workflow
// files, using the same scriptWorkflowSoundSubset call
// checkVerifyScriptWorkflowMatch itself makes -- not a reimplementation of
// its loop, so the production check and this guard can never quietly
// disagree about what "the sound subset" means.
//
// This is the guard the "29 gates" figure in checkVerifyScriptWorkflowMatch's
// doc comment lacked: specs/ci-gates.v1.yaml grew past that count silently,
// and nothing caught the comment going stale. This test fails loudly the
// next time the registry moves the count instead of leaving a hard-coded
// number to rot silently in prose.
func TestScriptWorkflowSoundSubsetCount(t *testing.T) {
	t.Parallel()

	// go/tools/internal/cigates -> internal -> go -> repo root, the same relative
	// path trivyskipdirs_csv_test.go uses in this same directory to reach the
	// committed specs/workflows tree without shelling out to git.
	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))

	reg, err := Load(filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load(specs/ci-gates.v1.yaml): %v", err)
	}

	subset, err := scriptWorkflowSoundSubset(repoRoot, reg)
	if err != nil {
		t.Fatalf("scriptWorkflowSoundSubset: %v", err)
	}

	if got := len(subset); got != scriptWorkflowSoundSubsetCount {
		t.Errorf("scriptWorkflowSoundSubsetCount is %d, but the committed registry and "+
			"workflows currently derive %d gates in the sound subset (exactly one workflow "+
			"runs their verify script); update the scriptWorkflowSoundSubsetCount constant "+
			"and its doc comment in scriptworkflow.go to match",
			scriptWorkflowSoundSubsetCount, got)
	}
}

// TestScriptWorkflowSoundSubsetGateFixHints pins the 48->49 count move:
// the gate-fix-hints registry row and its ci-go-core action wiring put its
// verify script in exactly one workflow, so it belongs to the derived sound
// subset. It re-derives the subset with the same scriptWorkflowSoundSubset
// call the production check makes (not a reimplementation), then asserts
// membership directly: deleting the registry row, removing the action step,
// or pointing the gate at a script no workflow runs all drop the entry and
// fail this test, while merely changing the count constant cannot satisfy it.
func TestScriptWorkflowSoundSubsetGateFixHints(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))

	reg, err := Load(filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load(specs/ci-gates.v1.yaml): %v", err)
	}

	var gate *Gate
	for i := range reg.Gates {
		if reg.Gates[i].ID == "gate-fix-hints" {
			gate = &reg.Gates[i]
			break
		}
	}
	if gate == nil {
		t.Fatal("registry has no gate-fix-hints gate")
	}
	if gate.Local == nil {
		t.Fatal("gate-fix-hints gate has no local command")
	}
	if got := verifyScriptRE.FindString(gate.Local.Command); got != "scripts/verify-gate-fix-hints.sh" {
		t.Errorf("gate-fix-hints verify script = %q, want %q", got, "scripts/verify-gate-fix-hints.sh")
	}

	subset, err := scriptWorkflowSoundSubset(repoRoot, reg)
	if err != nil {
		t.Fatalf("scriptWorkflowSoundSubset: %v", err)
	}
	entry, ok := subset["gate-fix-hints"]
	if !ok {
		t.Fatal("gate-fix-hints is not in the derived sound subset; the registry row or its single-workflow wiring was removed")
	}
	if entry.script != "scripts/verify-gate-fix-hints.sh" {
		t.Errorf("gate-fix-hints subset script = %q, want %q", entry.script, "scripts/verify-gate-fix-hints.sh")
	}
	if entry.host != "test.yml" {
		t.Errorf("gate-fix-hints subset host = %q, want %q (via the ci-go-core composite action)", entry.host, "test.yml")
	}
}

// TestScriptWorkflowSoundSubsetDashboardMetrics pins the 45->46 count move:
// the dashboard-metrics registry row and its static-contract-gates.yml wiring
// put scripts/verify-dashboard-metrics.sh in exactly one workflow, so it
// belongs to the derived sound subset.
func TestScriptWorkflowSoundSubsetDashboardMetrics(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))

	reg, err := Load(filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load(specs/ci-gates.v1.yaml): %v", err)
	}

	var gate *Gate
	for i := range reg.Gates {
		if reg.Gates[i].ID == "dashboard-metrics" {
			gate = &reg.Gates[i]
			break
		}
	}
	if gate == nil {
		t.Fatal("registry has no dashboard-metrics gate")
	}
	if gate.Local == nil {
		t.Fatal("dashboard-metrics gate has no local command")
	}
	if got := verifyScriptRE.FindString(gate.Local.Command); got != "scripts/verify-dashboard-metrics.sh" {
		t.Errorf("dashboard-metrics verify script = %q, want %q", got, "scripts/verify-dashboard-metrics.sh")
	}

	subset, err := scriptWorkflowSoundSubset(repoRoot, reg)
	if err != nil {
		t.Fatalf("scriptWorkflowSoundSubset: %v", err)
	}
	entry, ok := subset["dashboard-metrics"]
	if !ok {
		t.Fatal("dashboard-metrics is not in the derived sound subset")
	}
	if entry.script != "scripts/verify-dashboard-metrics.sh" {
		t.Errorf("dashboard-metrics subset script = %q, want %q", entry.script, "scripts/verify-dashboard-metrics.sh")
	}
	if entry.host != "static-contract-gates.yml" {
		t.Errorf("dashboard-metrics subset host = %q, want %q", entry.host, "static-contract-gates.yml")
	}
}
