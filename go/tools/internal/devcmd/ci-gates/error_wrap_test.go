// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplanmanifest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

func TestRunCommandWrapsBothRunErrAndReportErr(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	registry := writeRegistry(t, root, `version: v1
gates:
  - id: failing-gate
    name: Failing Gate
    category: hygiene
    tier: pre-pr
    blocking: true
    triggers: ["go/**"]
    local:
      command: "exit 1"
    ci:
      workflow: test.yml
      job: failing
    requirements: []
    ci_only_reason: ""
`)
	paths := writePathsFile(t, root, []string{"go/product.go"})
	// Block report creation by using a regular file as the parent directory.
	blocker := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile(blocker) error = %v", err)
	}
	reportPath := filepath.Join(blocker, "report.json")

	err := runRun([]string{
		"--registry", registry,
		"--tier", "pre-pr",
		"--paths-from", paths,
		"--repo-root", root,
		"--report-file", reportPath,
	})
	if err == nil {
		t.Fatal("runRun() error = nil, want combined run and report error")
	}
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("runRun() error = %v, want wrapped *os.PathError from report write", err)
	}
	multi, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("runRun() error = %T (%v), want multi-wrapped error preserving runErr and reportErr", err, err)
	}
	unwrapped := multi.Unwrap()
	if len(unwrapped) != 2 || unwrapped[0] == nil || !strings.Contains(unwrapped[0].Error(), "one or more blocking gates failed") {
		t.Fatalf("runRun() unwrapped = %#v, want [runErr, reportErr]", unwrapped)
	}
}

func TestRequiredPlannerGateWithResolverErrorHandling(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		workflowDir := filepath.Join(root, ".github", "workflows")
		fragmentDir := filepath.Join(root, "specs", "ci-pr-workflows.d")
		for _, dir := range []string{workflowDir, fragmentDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(workflowDir, "test.yml"), []byte("name: Build Test\non: pull_request\njobs:\n  pr-plan: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("wraps resolver error", func(t *testing.T) {
		t.Parallel()
		root := setup(t)
		sentinel := errors.New("workflow resolver boom")
		_, _, err := requiredPlannerGateWithResolver(root, func(string, []cigates.RequiredGate) ([]resolvedRequiredGate, error) {
			return nil, sentinel
		})
		if err == nil {
			t.Fatal("requiredPlannerGateWithResolver() error = nil, want sentinel error")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("requiredPlannerGateWithResolver() error = %v, want errors.Is(sentinel)", err)
		}
	})

	t.Run("unexpected gate count has clean message without nil", func(t *testing.T) {
		t.Parallel()
		root := setup(t)
		_, _, err := requiredPlannerGateWithResolver(root, func(string, []cigates.RequiredGate) ([]resolvedRequiredGate, error) {
			return nil, nil
		})
		if err == nil {
			t.Fatal("requiredPlannerGateWithResolver() error = nil, want count mismatch error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("requiredPlannerGateWithResolver() error = %q, must not contain %%!w or <nil>", err.Error())
		}
	})
}

type prBaseProbeRunner struct {
	baseCalls int
	secondErr error
	secondVal string
}

func (r *prBaseProbeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "--json headRefOid"):
		return []byte(headSHAFixture), nil
	case strings.Contains(joined, "--json changedFiles"):
		return []byte("1"), nil
	case strings.Contains(joined, "/pulls/42/files"):
		return []byte(`[[{"filename":".github/workflows/test.yml"}]]`), nil
	case strings.Contains(joined, "--json baseRefName"):
		r.baseCalls++
		if r.baseCalls == 1 {
			return []byte("main"), nil
		}
		if r.secondErr != nil {
			return nil, r.secondErr
		}
		return []byte(r.secondVal), nil
	default:
		return nil, errors.New("unexpected gh call: " + joined)
	}
}

func TestBuildPRPlanBaseReverifyErrors(t *testing.T) {
	t.Parallel()

	defs := []prplanmanifest.PRWorkflowDefinition{
		{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core"}},
	}
	reg := &cigates.Registry{
		Gates: []cigates.Gate{{
			ID:       "go-core",
			Tier:     cigates.TierPrePR,
			Triggers: []string{".github/**"},
			CI:       cigates.CI{Workflow: "test.yml", Job: "go-core"},
		}},
	}
	ctx := withTestedInput(context.Background(), testedInput{
		RunID:     101,
		Attempt:   1,
		MergeSHA:  testedMergeSHA,
		MergeTree: testedTreeSHA,
	})

	t.Run("wraps error when second baseRefName read fails", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("gh api timeout")
		runner := &prBaseProbeRunner{secondErr: sentinel}
		_, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil {
			t.Fatal("buildPRPlan() error = nil, want base re-verify error")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("buildPRPlan() error = %v, want errors.Is(sentinel)", err)
		}
	})

	t.Run("changed base ref without error has clean message without nil", func(t *testing.T) {
		t.Parallel()
		runner := &prBaseProbeRunner{secondVal: "release"}
		_, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil {
			t.Fatal("buildPRPlan() error = nil, want base-changed error")
		}
		if strings.Contains(err.Error(), "%!w") || strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("buildPRPlan() error = %q, must not contain %%!w or <nil>", err.Error())
		}
		if !strings.Contains(err.Error(), "main -> release") {
			t.Fatalf("buildPRPlan() error = %q, want base transition main -> release", err.Error())
		}
	})
}
