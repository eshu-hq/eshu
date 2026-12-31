// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestWorkflowDeployCheckoutsMatchPin requires every workflow checkout of
// eshu-deploy to use the ref test.yml uses and the eshu-deploy path. test.yml
// is held to the Go pins by the tests that read the checkout, so this keeps the
// other workflows in step, including those only a schedule runs. The ci-gate
// registry mirror runs this package on any .github/workflows change, which the
// test also asserts. It requires the coverage generator step to export
// ESHU_DEPLOY_CHECKOUT in a job that checks eshu-deploy out in an earlier,
// unconditional step: each job has its own workspace and steps run in order.
func TestWorkflowDeployCheckoutsMatchPin(t *testing.T) {
	t.Parallel()

	var files []string
	for _, extension := range []string{"*.yml", "*.yaml"} {
		matches, err := filepath.Glob("../../../../.github/workflows/" + extension)
		if err != nil {
			t.Fatalf("list %s workflows: %v", extension, err)
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		t.Fatal("found no workflows")
	}
	registry, err := Load("../../../../specs/ci-gates.v1.yaml")
	if err != nil {
		t.Fatalf("load ci-gate registry: %v", err)
	}
	if !slices.ContainsFunc(registry.Gates, func(g Gate) bool {
		return g.ID == "ci-gate-registry" && slices.Contains(g.Triggers, ".github/workflows/**")
	}) {
		t.Error("gate ci-gate-registry no longer triggers on .github/workflows/**; this test would not run")
	}
	type generator struct {
		job  string
		step int
	}
	var generators []generator
	type checkout struct {
		workflow, job, ref, path string
		step                     int
		condition                string
	}
	var checkouts []checkout
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var workflow struct {
			Env  map[string]string `yaml:"env"`
			Jobs map[string]struct {
				Steps []struct {
					If   string            `yaml:"if"`
					Run  string            `yaml:"run"`
					Env  map[string]string `yaml:"env"`
					With map[string]any    `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for job, definition := range workflow.Jobs {
			for index, step := range definition.Steps {
				if filepath.Base(file) == "maintenance-scheduled.yml" && strings.Contains(step.Run, "scripts/generate/code-coverage-report.sh") {
					generators = append(generators, generator{job, index})
					if got := step.Env["ESHU_DEPLOY_CHECKOUT"]; got != "${{ github.workspace }}/eshu-deploy" {
						t.Errorf("maintenance-scheduled.yml job %s generator step sets ESHU_DEPLOY_CHECKOUT=%q, want the eshu-deploy checkout", job, got)
					}
				}
				if step.With["repository"] != "eshu-hq/eshu-deploy" {
					continue
				}
				ref, _ := step.With["ref"].(string)
				ref = resolveWorkflowEnvRef(ref, workflow.Env)
				path, _ := step.With["path"].(string)
				checkouts = append(checkouts, checkout{filepath.Base(file), job, ref, path, index, step.If})
			}
		}
	}

	if len(generators) == 0 {
		t.Error("maintenance-scheduled.yml has no coverage generator step")
	}
	for _, g := range generators {
		if !slices.ContainsFunc(checkouts, func(c checkout) bool {
			return c.workflow == "maintenance-scheduled.yml" && c.job == g.job && c.step < g.step && c.condition == ""
		}) {
			t.Errorf("maintenance-scheduled.yml job %s runs the generator without an earlier, unconditional eshu-deploy checkout", g.job)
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
	for _, required := range []string{"test.yml", "maintenance-scheduled.yml"} {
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

func resolveWorkflowEnvRef(ref string, env map[string]string) string {
	trimmed := strings.TrimSpace(ref)
	if !strings.HasPrefix(trimmed, "${{") || !strings.HasSuffix(trimmed, "}}") {
		return ref
	}
	expr := strings.TrimSpace(trimmed[3 : len(trimmed)-2])
	key, ok := strings.CutPrefix(expr, "env.")
	if !ok || strings.ContainsAny(key, " \t.") {
		return ref
	}
	return env[key]
}

func TestResolveWorkflowEnvRef(t *testing.T) {
	t.Parallel()

	env := map[string]string{"ESHU_DEPLOY_REF": "abc123"}
	if got := resolveWorkflowEnvRef("${{ env.ESHU_DEPLOY_REF }}", env); got != "abc123" {
		t.Fatalf("resolveWorkflowEnvRef(defined) = %q, want abc123", got)
	}
	if got := resolveWorkflowEnvRef("${{ env.MISSING_REF }}", env); got != "" {
		t.Fatalf("resolveWorkflowEnvRef(missing) = %q, want empty (fail closed)", got)
	}
	if got := resolveWorkflowEnvRef("deadbeef", env); got != "deadbeef" {
		t.Fatalf("resolveWorkflowEnvRef(literal) = %q, want deadbeef", got)
	}
}
