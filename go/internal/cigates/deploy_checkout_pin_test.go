// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestWorkflowDeployCheckoutsMatchPin requires every workflow checkout of
// eshu-deploy to use the ref test.yml uses and the eshu-deploy path. test.yml
// is held to the Go pins by the tests that read the checkout, so this keeps the
// other workflows in step, including those only a schedule runs. The ci-gate
// registry mirror runs this package on any .github/workflows change.
func TestWorkflowDeployCheckoutsMatchPin(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("../../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("list workflows: %v (found %d)", err, len(files))
	}
	type checkout struct{ workflow, job, ref, path string }
	var checkouts []checkout
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var workflow struct {
			Jobs map[string]struct {
				Steps []struct {
					With map[string]any `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for job, definition := range workflow.Jobs {
			for _, step := range definition.Steps {
				if step.With["repository"] != "eshu-hq/eshu-deploy" {
					continue
				}
				ref, _ := step.With["ref"].(string)
				path, _ := step.With["path"].(string)
				checkouts = append(checkouts, checkout{filepath.Base(file), job, ref, path})
			}
		}
	}

	pins := map[string]bool{}
	present := map[string]bool{}
	for _, c := range checkouts {
		present[c.workflow] = true
		if c.workflow == "test.yml" {
			pins[c.ref] = true
		}
	}
	for _, required := range []string{"test.yml", "code-coverage-report.yml"} {
		if !present[required] {
			t.Errorf("%s has no eshu-deploy checkout step", required)
		}
	}
	if len(pins) != 1 || pins[""] {
		t.Fatalf("test.yml eshu-deploy refs = %v, want exactly one commit", pins)
	}
	for _, c := range checkouts {
		if !pins[c.ref] {
			t.Errorf("%s job %s checks out eshu-deploy at %q, not test.yml's ref", c.workflow, c.job, c.ref)
		}
		if c.path != "eshu-deploy" {
			t.Errorf("%s job %s checks out eshu-deploy into %q, want eshu-deploy", c.workflow, c.job, c.path)
		}
	}
}
