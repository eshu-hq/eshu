// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

func TestTrustedFragmentsRejectMissingPlannerJob(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	fragmentDir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	for _, dir := range []string{workflowDir, fragmentDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workflowDir, "test.yml"), []byte("name: Build Test\non: pull_request\njobs:\n  other: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fragmentDir, "frontend.yml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := requiredPlannerGate(root); err == nil || !strings.Contains(err.Error(), "test.yml") || !strings.Contains(err.Error(), "pr-plan") {
		t.Fatalf("missing planner job must fail before polling: %v", err)
	}
}

func TestTrustedFragmentsMakePlannerJobRequired(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	fragmentDir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	if err := os.MkdirAll(workflowDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fragmentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workflowDir, "test.yml"), []byte("name: Build Test\non: pull_request\njobs:\n  pr-plan: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fragmentDir, "frontend.yml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	selected, err := selectRequiredGates(&cigates.Registry{}, root, []string{"go/a.go"}, false)
	if err != nil || len(selected) != 1 || selected[0].WorkflowName != "Build Test" || selected[0].Job != "pr-plan" {
		t.Fatalf("planner requirement = %#v, err=%v", selected, err)
	}
}

func TestChangedPRPlanDefinitionRefusesDirectReuse(t *testing.T) {
	t.Parallel()
	if !changedPRPlanDefinition([]string{"specs/ci/pr-workflows.d/frontend.yml"}, false) {
		t.Fatal("manifest edit allowed reuse")
	}
	if !changedPRPlanDefinition([]string{"go/a.go"}, true) {
		t.Fatal("truncated paths allowed reuse")
	}
	if changedPRPlanDefinition([]string{"go/a.go"}, false) {
		t.Fatal("ordinary code path blocked reuse")
	}
}

func TestTransferPRPathsSafeRefusesRelocatedGateFragments(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"specs/ci-gates.v1.yaml",
		"specs/ci/gates.d/gates-01.yaml",
		"specs/ci/pr-workflows.d/contracts.yml",
		".github/workflows/test.yml",
		"scripts/verify-ci-gates-registry.sh",
	} {
		if transferPRPathsSafe([]string{path}, false) {
			t.Fatalf("transferPRPathsSafe(%q) = true, want false", path)
		}
	}
	if !transferPRPathsSafe([]string{"go/a.go"}, false) {
		t.Fatal("transferPRPathsSafe(go/a.go) = false, want true")
	}
}
