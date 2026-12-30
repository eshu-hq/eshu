// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifest_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"
)

func TestPRWorkflowStem(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		file string
		stem string
		ok   bool
	}{
		{file: "test.yml", stem: "test", ok: true},
		{file: "test.yaml", stem: "test", ok: true},
		{file: "test.txt", ok: false},
		{file: ".yml", ok: false},
		{file: "dir/test.yml", ok: false},
	} {
		stem, ok := manifest.PRWorkflowStem(tc.file)
		if ok != tc.ok || (ok && stem != tc.stem) {
			t.Fatalf("PRWorkflowStem(%q) = (%q, %v), want stem %q with ok %v", tc.file, stem, ok, tc.stem, tc.ok)
		}
	}
}

func TestValidatePRWorkflowCallerStemsRejectsDuplicateStem(t *testing.T) {
	t.Parallel()

	if err := manifest.ValidatePRWorkflowCallerStems([]string{"a.yml", "b.yaml"}); err != nil {
		t.Fatalf("distinct stems: %v", err)
	}
	if err := manifest.ValidatePRWorkflowCallerStems([]string{"a.yml", "a.yaml"}); err == nil {
		t.Fatal("duplicate stem across .yml/.yaml accepted, want error")
	}
}

func TestParsePRPlanFragment(t *testing.T) {
	t.Parallel()

	raw := []byte(`
schema_version: 1
workflows:
  - file: test.yml
    name: Build Test
    synchronize: true
    jobs: [go-core]
`)
	defs, err := manifest.ParsePRPlanFragment(raw)
	if err != nil {
		t.Fatalf("ParsePRPlanFragment() error = %v", err)
	}
	if len(defs) != 1 || defs[0].File != "test.yml" || !defs[0].Callable {
		t.Fatalf("ParsePRPlanFragment() = %+v, want one callable test.yml definition", defs)
	}

	badSchema := []byte(`
schema_version: 2
workflows:
  - file: test.yml
    name: Build Test
    synchronize: true
    jobs: [go-core]
`)
	if _, err := manifest.ParsePRPlanFragment(badSchema); err == nil {
		t.Fatal("ParsePRPlanFragment(schema 2) succeeded, want error")
	}
}

func TestValidateCallablePRWorkflowParsesJobNeeds(t *testing.T) {
	t.Parallel()

	def := manifest.PRWorkflowDefinition{
		File: "test.yml",
		Name: "Build Test",
		Jobs: []string{"build", "test"},
	}
	raw := []byte(`
name: Build Test
on: [workflow_call]
jobs:
  build:
    runs-on: ubuntu-latest
  test:
    needs: build
    runs-on: ubuntu-latest
`)
	got, err := manifest.ValidateCallablePRWorkflow(def, raw)
	if err != nil {
		t.Fatalf("ValidateCallablePRWorkflow() error = %v", err)
	}
	if !got.Callable || len(got.JobNeeds["test"]) != 1 || got.JobNeeds["test"][0] != "build" {
		t.Fatalf("ValidateCallablePRWorkflow() = %+v, want callable with test needing build", got)
	}
}
