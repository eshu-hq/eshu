// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestWorkflowDeployCheckoutsMatchPin requires every workflow checkout of
// eshu-deploy to use the pinned commit and the eshu-deploy path. A pin bump
// edits the Go constant beside it, so a workflow left behind fails before
// merge. A workflow that only a schedule or a dispatch runs must also be a
// go-race input in test.yml, so editing it alone still runs this test.
func TestWorkflowDeployCheckoutsMatchPin(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("../../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("list workflows: %v (found %d)", err, len(files))
	}
	testWorkflow, err := os.ReadFile("../../../.github/workflows/test.yml")
	if err != nil {
		t.Fatalf("read test.yml: %v", err)
	}
	checkouts := map[string]int{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var workflow struct {
			On   map[string]any `yaml:"on"`
			Jobs map[string]struct {
				Steps []struct {
					With map[string]any `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		name := filepath.Base(file)
		runsOnChange := slices.ContainsFunc([]string{"pull_request", "push", "workflow_call"}, func(event string) bool {
			_, ok := workflow.On[event]
			return ok
		})
		for job, definition := range workflow.Jobs {
			for _, step := range definition.Steps {
				if step.With["repository"] != "eshu-hq/eshu-deploy" {
					continue
				}
				checkouts[name]++
				if !runsOnChange && !strings.Contains(string(testWorkflow), "- '.github/workflows/"+name+"'") {
					t.Errorf("%s runs only on a schedule or dispatch and is not a go-race input in test.yml", name)
				}
				if step.With["ref"] != expectedDeployCheckoutCommit {
					t.Errorf("%s job %s checks out eshu-deploy at %v, want %s", name, job, step.With["ref"], expectedDeployCheckoutCommit)
				}
				if step.With["path"] != "eshu-deploy" {
					t.Errorf("%s job %s checks out eshu-deploy into %v, want eshu-deploy", name, job, step.With["path"])
				}
			}
		}
	}
	for _, required := range []string{"test.yml", "code-coverage-report.yml"} {
		if checkouts[required] == 0 {
			t.Errorf("%s has no eshu-deploy checkout step", required)
		}
	}
}
