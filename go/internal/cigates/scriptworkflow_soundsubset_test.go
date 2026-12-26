// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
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

	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))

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

	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))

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

// npmAuditPlainCommands are the exact run: blocks the frontend audit job must
// enforce: the root lockfile and the apps/console lockfile, each failing on
// high/critical advisories.
var npmAuditPlainCommands = []string{
	"npm audit --audit-level=high",
	"npm --prefix apps/console audit --audit-level=high",
}

// npmAuditWorkflowStep is the minimal decoded shape this test reads from a
// frontend audit-job step. It mirrors the package's existing workflow-step
// decode shape (readinessStep, prewarmStep): If and ContinueOnError decode as
// strings, so a literal `continue-on-error: true` arrives as "true", a quoted
// "continue-on-error" key lands in the same field, and an absent key stays
// "". Presence of either key is therefore observable regardless of the value
// spelling the workflow used.
type npmAuditWorkflowStep struct {
	Name             string `yaml:"name"`
	Run              string `yaml:"run"`
	Uses             string `yaml:"uses"`
	If               string `yaml:"if"`
	ContinueOnError  string `yaml:"continue-on-error"`
	WorkingDirectory string `yaml:"working-directory"`
}

// npmAuditWorkflowJob is the minimal decoded shape this test reads from the
// frontend audit job itself. Step-level pins cannot see a job-level `if:`
// that skips the whole job, a job-level `defaults.run.working-directory`
// that moves every plain `run:` into the wrong directory, or a job-level
// `continue-on-error` that waives every step failure at once -- each passes
// the step assertions untouched. If and ContinueOnError decode as strings
// (same coercion note as npmAuditWorkflowStep), so presence of either key is
// observable; Defaults decodes only the run mapping so the test can reject
// a working-directory key by presence.
type npmAuditWorkflowJob struct {
	If              string `yaml:"if"`
	ContinueOnError string `yaml:"continue-on-error"`
	Defaults        *struct {
		Run map[string]string `yaml:"run"`
	} `yaml:"defaults"`
	Steps []npmAuditWorkflowStep `yaml:"steps"`
}

// npmAuditJobIf is the exact plan-gated condition the committed frontend.yml
// audit job carries: the job runs on non-PR events and on PRs only when the
// planner selected the audit job. Whole-string equality (the 12118 selector
// pin form) fails both an `if: false` job skip and a mutated expression.
const npmAuditJobIf = "${{ github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'audit') }}"

// TestScriptWorkflowSoundSubsetNpmAuditPlainCommand pins the #10854 removal
// of the npm-audit verify-script wrapper: the npm-audit gate now runs plain
// `npm audit --audit-level=high` for both locks instead of the deleted
// scripts/verify-npm-audit-exceptions.sh, so it carries no verify script and
// sits outside the sound subset while the frontend workflow still enforces
// the plain audit steps. It re-derives the subset with the same
// scriptWorkflowSoundSubset call the production check makes (not a
// reimplementation), then pins the decoded audit job of frontend.yml
// directly: the job carries exactly the committed plan-gated `if`, no
// job-level continue-on-error, and no job-level
// defaults.run.working-directory, and each plain audit command must appear
// as the EXACT run: of a step with no continue-on-error key, no if key, and
// no working-directory (the console audit addresses apps/console via the
// --prefix flag, as committed). Presence of either step key is itself the
// violation -- even an explicit false -- because the committed steps carry
// neither, and any waiver/guard key on a fail-closed audit step is one edit
// away from neutering it.
//
// Substring matching cannot see that neutering, which is why this test does
// not use the production workflowRunCommandsWithActions scanner here: that
// scanner returns only run strings, so a neutered
// `continue-on-error: true` + `echo <command>` step still contains the
// command text and passes a substring assertion. Only exact run equality plus
// the key-absence checks fail the neutering mutants (reviewd P2).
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
	if want := strings.Join(npmAuditPlainCommands, " && "); npmAudit.Local.Command != want {
		t.Errorf("npm-audit local command = %q, want exactly %q (clause order and separator are the contract: no waiver or prefix may ride along)", npmAudit.Local.Command, want)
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
	assertNpmAuditStepsFailClosed(t, raw)
}

// assertNpmAuditStepsFailClosed pins the decoded audit job in frontend.yml:
// the job if must equal the committed plan-gated selector exactly, the job
// must carry no continue-on-error key and no defaults.run.working-directory
// key, and each plain audit command must be the exact run: of exactly one
// step carrying no continue-on-error key, no if key, no uses:, and no
// working-directory. Exact equality (not substring) is what fails an
// echo-neutered step whose run: merely prints the command text, and the
// job-level pins are what fail a job-level skip, waiver, or directory move
// the step assertions cannot see.
func assertNpmAuditStepsFailClosed(t *testing.T, raw []byte) {
	t.Helper()

	var wf struct {
		Jobs map[string]npmAuditWorkflowJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse frontend.yml: %v", err)
	}
	job, ok := wf.Jobs["audit"]
	if !ok {
		t.Fatal(`frontend.yml has no "audit" job`)
	}
	if job.If != npmAuditJobIf {
		t.Errorf("frontend audit job if = %q, want exactly %q (the plan-gated selector: any skip or mutated expression neuters the job)", job.If, npmAuditJobIf)
	}
	if job.ContinueOnError != "" {
		t.Errorf("frontend audit job sets continue-on-error %q; the audit must fail the job, not waive failure", job.ContinueOnError)
	}
	if job.Defaults != nil {
		if _, ok := job.Defaults.Run["working-directory"]; ok {
			t.Errorf("frontend audit job sets defaults.run.working-directory %q; the root audit must run at the repo root", job.Defaults.Run["working-directory"])
		}
	}
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "verify-npm-audit-exceptions") {
			t.Errorf("frontend audit job still runs the deleted wrapper: %q", step.Run)
		}
	}
	for _, want := range npmAuditPlainCommands {
		var matches []npmAuditWorkflowStep
		for _, step := range job.Steps {
			if step.Run == want {
				matches = append(matches, step)
			}
		}
		if len(matches) != 1 {
			t.Errorf("frontend audit job has %d steps with run == %q, want exactly 1 (exact match, not substring: echoing the command is not running it)", len(matches), want)
			continue
		}
		step := matches[0]
		if step.ContinueOnError != "" {
			t.Errorf("audit step %q sets continue-on-error %q; the audit must fail the job, not waive failure", want, step.ContinueOnError)
		}
		if step.If != "" {
			t.Errorf("audit step %q sets if %q; the audit must run unconditionally", want, step.If)
		}
		if step.Uses != "" {
			t.Errorf("audit step %q unexpectedly uses %q; want a plain run: step", want, step.Uses)
		}
		if step.WorkingDirectory != "" {
			t.Errorf("audit step %q sets working-directory %q; the console audit addresses apps/console via --prefix", want, step.WorkingDirectory)
		}
	}
}
