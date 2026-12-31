// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestHeredocBudgetGateIsSelectedOnScriptsOnlyPRs pins #12612: a pull
// request that changes only one scripts/*.sh file must plan the
// static-contract gate job and select the heredoc-budget gate, so an
// over-budget heredoc cannot merge green and fail go-race on every
// later pull request.
func TestHeredocBudgetGateIsSelectedOnScriptsOnlyPRs(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	defs := loadAllCallableFragments(t, root)
	reg, err := Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load registry: %v", err)
	}
	const (
		workflow = "static-contract-gates.yml"
		job      = "gate"
		gate     = "heredoc-budget"
	)
	// Selection alone is not enough: an advisory row, or one bound to
	// another workflow, would let an over-budget heredoc merge green.
	idx := slices.IndexFunc(reg.Gates, func(g Gate) bool { return g.ID == gate })
	if idx < 0 {
		t.Fatalf("registry has no %s gate", gate)
	}
	if row := reg.Gates[idx]; !row.Blocking || row.CI.Workflow != workflow {
		t.Errorf("%s: blocking=%v workflow=%q, want blocking=true workflow=%q", gate, row.Blocking, row.CI.Workflow, workflow)
	}
	selected := func(t *testing.T, path string) (bool, bool) {
		t.Helper()
		planned, err := PlanPRWorkflows(defs, []string{path}, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("PlanPRWorkflows(%s): %v", path, err)
		}
		ids, err := SelectPRGateIDs(reg, defs, []string{path}, false, "full", planned)
		if err != nil {
			t.Fatalf("SelectPRGateIDs(%s): %v", path, err)
		}
		return slices.Contains(planned[workflow], job), slices.Contains(ids, gate)
	}
	for _, path := range []string{
		// The #12608 shape: one shell script and no Go package.
		"scripts/tests/test-verify-go-deadcode.sh",
		"scripts/lib/common/gate-fix-hint.sh",
		"scripts/baselines/heredoc-budget-baseline.txt",
		"go/tools/internal/devcmd/heredoc-budget/main.go",
	} {
		jobSelected, gateSelected := selected(t, path)
		if !jobSelected || !gateSelected {
			t.Errorf("%s: job selected=%v gate selected=%v, want both", path, jobSelected, gateSelected)
		}
	}
	for _, path := range []string{
		"docs/public/reference/local-testing.md",
		"go/internal/query/handler.go",
	} {
		_, gateSelected := selected(t, path)
		if gateSelected {
			t.Errorf("%s: gate selected=%v, want false", path, gateSelected)
		}
	}
}

// heredocBudgetCommand is the one accepted heredoc-budget invocation. It is a
// literal rather than read from the registry, so a matching edit to both the
// row and the workflow step (adding -update, or raising -budget) cannot turn
// the gate into a no-op while this test stays green.
const heredocBudgetCommand = "cd go/tools && go run ./internal/devcmd/heredoc-budget -baseline ../../scripts/baselines/heredoc-budget-baseline.txt"

// TestHeredocBudgetStepRunsInStaticContractWorkflow pins the CI half of
// #12612: selecting the gate is not enough, the planned static-contract
// gate job must run the pinned command as an unconditional step.
func TestHeredocBudgetStepRunsInStaticContractWorkflow(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	reg, err := Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load registry: %v", err)
	}
	idx := slices.IndexFunc(reg.Gates, func(g Gate) bool { return g.ID == "heredoc-budget" })
	if idx < 0 || reg.Gates[idx].Local == nil {
		t.Fatal("registry has no heredoc-budget gate with a local command")
	}
	if got := reg.Gates[idx].Local.Command; got != heredocBudgetCommand {
		t.Errorf("heredoc-budget local.command = %q, want %q", got, heredocBudgetCommand)
	}
	gate, ok := loadWorkflowJobs(t, "static-contract-gates.yml")["gate"]
	if !ok {
		t.Fatal("static-contract-gates.yml has no gate job")
	}
	// The registry row names the check by the job's display name; a wrong
	// name leaves the gate bound to a check that never reports.
	if got := reg.Gates[idx].CI.Job; got != gate.Name {
		t.Errorf("heredoc-budget ci.job = %q, want the gate job's name %q", got, gate.Name)
	}
	var found []readinessStep
	for _, step := range gate.Steps {
		if strings.Contains(step.Run, "./internal/devcmd/heredoc-budget") {
			found = append(found, step)
		}
	}
	if len(found) != 1 {
		t.Fatalf("gate job has %d heredoc-budget steps, want 1", len(found))
	}
	step := found[0]
	if strings.TrimSpace(step.Run) != heredocBudgetCommand || step.If != "" || step.ContinueOnError != "" ||
		step.Shell != "" || step.WorkingDirectory != "" || len(step.Env) != 0 {
		t.Errorf("heredoc-budget step run=%q if=%q continue-on-error=%q shell=%q working-directory=%q env=%v, "+
			"want run=%q with no if, continue-on-error, shell, working-directory or env",
			step.Run, step.If, step.ContinueOnError, step.Shell, step.WorkingDirectory, step.Env, heredocBudgetCommand)
	}
}
