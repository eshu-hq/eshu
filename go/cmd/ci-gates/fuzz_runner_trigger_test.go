// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/cigates"
)

// fuzzRunnerGateID is the blocking registry gate whose self-test
// (scripts/ci/test-run-go-fuzz.sh) holds the census that compares fuzz
// discovery with an independent read of the repository.
const fuzzRunnerGateID = "go-fuzz-runner"

// TestGoFuzzRunnerGateSelectsEveryGoTestFile asserts that a change to any Go
// test file under go/ selects the go-fuzz-runner gate and that the PR plan
// runs its job, while a non-test Go file selects neither.
//
// A new Fuzz target lands in a *_test.go file. If the gate is not selected,
// the census that proves the runner discovers that target never runs on the
// pull request that adds it, so a signature discovery misses merges unfuzzed.
// The paths checked are every tracked file holding a fuzz target plus new
// files at the module root and in a new package.
func TestGoFuzzRunnerGateSelectsEveryGoTestFile(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	reg, err := cigates.Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal("load registry:", err)
	}
	defs, err := trustedPRWorkflowDefinitions(root)
	if err != nil {
		t.Fatal("load PR workflow definitions:", err)
	}

	cmd := exec.Command("git", "grep", "-l", "-E", "^func Fuzz", "--", "go/*_test.go")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal("git grep for fuzz target files:", err)
	}
	paths := strings.Fields(string(out))
	if len(paths) == 0 {
		t.Fatal("found no tracked file holding a fuzz target")
	}
	paths = append(paths, "go/fuzz_test.go", "go/internal/newpkg/new_fuzz_test.go")

	for _, path := range paths {
		changed := []string{path}
		if !requiredGateIDs(t, reg, changed)[fuzzRunnerGateID] {
			t.Errorf("%s does not select required gate %s", path, fuzzRunnerGateID)
		}
		jobs, err := cigates.PlanPRWorkflows(defs, changed, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("plan %s: %v", path, err)
		}
		if !slices.Contains(jobs["go-fuzz.yml"], "runner-self-test") {
			t.Errorf("%s: PR plan runs %v in go-fuzz.yml; want runner-self-test", path, jobs["go-fuzz.yml"])
		}
		ids, err := cigates.SelectPRGateIDs(reg, defs, changed, false, "full", jobs)
		if err != nil {
			t.Fatalf("select gate ids for %s: %v", path, err)
		}
		if !slices.Contains(ids, fuzzRunnerGateID) {
			t.Errorf("%s: PR plan gates %v; want %s", path, ids, fuzzRunnerGateID)
		}
	}

	if requiredGateIDs(t, reg, []string{"go/internal/newpkg/new.go"})[fuzzRunnerGateID] {
		t.Errorf("a non-test Go file selects %s; the trigger should be test files only", fuzzRunnerGateID)
	}
}

// TestGoFuzzRunnerGateSelectsItsFakeGo asserts that a change to the fake go
// the runner self-test copies onto PATH selects the go-fuzz-runner gate and
// plans its job. The self-test is the only reader of that fixture, so a PR
// editing it alone would otherwise merge without running it.
func TestGoFuzzRunnerGateSelectsItsFakeGo(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	reg, err := cigates.Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal("load registry:", err)
	}
	defs, err := trustedPRWorkflowDefinitions(root)
	if err != nil {
		t.Fatal("load PR workflow definitions:", err)
	}
	for _, helper := range []string{
		"scripts/testdata/run-go-fuzz-fake-go.sh",
		"scripts/testdata/run-go-fuzz-ast-census.go",
	} {
		if _, err := os.Stat(filepath.Join(root, helper)); err != nil {
			t.Fatalf("stat %s: %v", helper, err)
		}
		changed := []string{helper}
		if !requiredGateIDs(t, reg, changed)[fuzzRunnerGateID] {
			t.Errorf("%s does not select required gate %s", helper, fuzzRunnerGateID)
		}
		jobs, err := cigates.PlanPRWorkflows(defs, changed, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("plan %s: %v", helper, err)
		}
		if !slices.Contains(jobs["go-fuzz.yml"], "runner-self-test") {
			t.Errorf("%s: PR plan runs %v in go-fuzz.yml; want runner-self-test", helper, jobs["go-fuzz.yml"])
		}
	}
}

// TestGoFuzzRunnerGateSelectsGoMod asserts that bumping go/go.mod selects the
// blocking go-fuzz-runner gate locally and in the PR plan, matching the
// golang/go#82362 overlay expiry check inside test-run-go-fuzz.sh.
func TestGoFuzzRunnerGateSelectsGoMod(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	reg, err := cigates.Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal("load registry:", err)
	}
	defs, err := trustedPRWorkflowDefinitions(root)
	if err != nil {
		t.Fatal("load PR workflow definitions:", err)
	}
	changed := []string{"go/go.mod"}
	if !requiredGateIDs(t, reg, changed)[fuzzRunnerGateID] {
		t.Errorf("go/go.mod does not select required gate %s", fuzzRunnerGateID)
	}
	jobs, err := cigates.PlanPRWorkflows(defs, changed, false, "main", "full", nil)
	if err != nil {
		t.Fatalf("plan go/go.mod: %v", err)
	}
	if !slices.Contains(jobs["go-fuzz.yml"], "runner-self-test") {
		t.Errorf("go/go.mod: PR plan runs %v in go-fuzz.yml; want runner-self-test", jobs["go-fuzz.yml"])
	}
}

// requiredGateIDs returns the IDs of every blocking gate the changed paths
// select.
func requiredGateIDs(t *testing.T, reg *cigates.Registry, changed []string) map[string]bool {
	t.Helper()
	required, err := reg.RequiredGates(changed)
	if err != nil {
		t.Fatal("required gates:", err)
	}
	ids := make(map[string]bool)
	for _, gate := range required {
		for _, id := range gate.GateIDs {
			ids[id] = true
		}
	}
	return ids
}
