// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"strings"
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

	// go/internal/cigates -> internal -> go -> repo root, the same relative
	// path trivyskipdirs_csv_test.go uses in this same directory to reach the
	// committed specs/workflows tree without shelling out to git.
	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))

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

// TestScriptWorkflowSoundSubsetNpmAuditPlainCommand pins the #10854 removal
// of the npm-audit verify-script wrapper: the npm-audit gate now runs plain
// `npm audit --audit-level=high` for both locks instead of the deleted
// scripts/verify-npm-audit-exceptions.sh, so it carries no verify script and
// sits outside the sound subset while the frontend workflow still enforces
// the plain audit steps. It re-derives the subset with the same
// scriptWorkflowSoundSubset call the production check makes (not a
// reimplementation) and reuses the production workflowRunCommandsWithActions
// scanner, so neither assertion can quietly disagree with the check.
func TestScriptWorkflowSoundSubsetNpmAuditPlainCommand(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))

	reg, err := Load(filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load(specs/ci-gates.v1.yaml): %v", err)
	}

	var npmAudit *Gate
	for i := range reg.Gates {
		if reg.Gates[i].ID == "npm-audit" {
			npmAudit = &reg.Gates[i]
			break
		}
	}
	if npmAudit == nil {
		t.Fatal("registry has no npm-audit gate")
	}
	if npmAudit.Local == nil {
		t.Fatal("npm-audit gate has no local command")
	}
	if got := verifyScriptRE.FindString(npmAudit.Local.Command); got != "" {
		t.Errorf("npm-audit local command still references verify script %q; want plain npm audit commands", got)
	}
	for _, want := range []string{"npm audit --audit-level=high", "npm --prefix apps/console audit --audit-level=high"} {
		if !strings.Contains(npmAudit.Local.Command, want) {
			t.Errorf("npm-audit local command %q does not contain %q", npmAudit.Local.Command, want)
		}
	}

	subset, err := scriptWorkflowSoundSubset(repoRoot, reg)
	if err != nil {
		t.Fatalf("scriptWorkflowSoundSubset: %v", err)
	}
	if entry, ok := subset["npm-audit"]; ok {
		t.Errorf("npm-audit is in the sound subset via %q (%s); the wrapper removal should have taken it out", entry.host, entry.script)
	}
	if got := len(subset); got != scriptWorkflowSoundSubsetCount {
		t.Errorf("sound subset is %d gates, want scriptWorkflowSoundSubsetCount=%d (derive, do not hard-code)", got, scriptWorkflowSoundSubsetCount)
	}

	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "frontend.yml")) // #nosec G304 -- test-only read of a committed workflow file
	if err != nil {
		t.Fatalf("read frontend.yml: %v", err)
	}
	if strings.Contains(string(raw), "verify-npm-audit-exceptions") {
		t.Error("frontend.yml still references the deleted verify-npm-audit-exceptions wrapper")
	}
	commands, err := workflowRunCommandsWithActions(repoRoot, raw)
	if err != nil {
		t.Fatalf("workflowRunCommandsWithActions(frontend.yml): %v", err)
	}
	seen := map[string]bool{}
	for _, cmd := range commands {
		if strings.Contains(cmd, "verify-npm-audit-exceptions") {
			t.Errorf("frontend workflow executable step still runs the deleted wrapper: %q", cmd)
		}
		for _, want := range []string{"npm audit --audit-level=high", "npm --prefix apps/console audit --audit-level=high"} {
			if strings.Contains(cmd, want) {
				seen[want] = true
			}
		}
	}
	for _, want := range []string{"npm audit --audit-level=high", "npm --prefix apps/console audit --audit-level=high"} {
		if !seen[want] {
			t.Errorf("frontend workflow has no executable step running %q", want)
		}
	}
}
