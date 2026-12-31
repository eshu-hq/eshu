// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func assertGoCoreLinterWorkflow(t *testing.T, root string) {
	t.Helper()
	if problem := goCoreLinterProblem(readRepositoryFile(t, root, ".github/workflows/test.yml"), readRepositoryFile(t, root, ".github/actions/ci-go-core/action.yml")); problem != "" {
		t.Fatal(problem)
	}
}

func goCoreLinterProblem(workflowText, actionText string) string {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string
				If   string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(workflowText), &workflow); err != nil {
		return err.Error()
	}
	coreActionCalled := false
	for _, step := range workflow.Jobs["go-core"].Steps {
		if step.Uses != "./.github/actions/ci-go-core" {
			continue
		}
		// The cancellation guard is the only allowed step condition: the
		// lane job's own plan guard already selected the run, so a
		// selection guard here could only skip lint on a selected lane.
		coreActionCalled = step.If == "" || step.If == "${{ !cancelled() }}"
	}
	if !coreActionCalled {
		return "go-core must invoke the Go core composite action with at most a cancellation guard"
	}
	var action struct {
		Runs struct {
			Using string
			Steps []struct {
				Run              string
				If               string
				WorkingDirectory string `yaml:"working-directory"`
			}
		}
	}
	if err := yaml.Unmarshal([]byte(actionText), &action); err != nil {
		return err.Error()
	}
	lintRuns := false
	for _, step := range action.Runs.Steps {
		lintRuns = lintRuns || (step.Run == "golangci-lint run ./..." && step.WorkingDirectory == "go" &&
			step.If == "${{ !cancelled() && (inputs.mode != 'smoke' || contains(fromJSON(inputs.gates), 'go-lint')) }}")
	}
	if action.Runs.Using != "composite" || !lintRuns {
		return "Go core composite action must run golangci-lint"
	}
	return ""
}

// assertFactKindRegistryGate checks that the contract registry gate is enforced
// by a blocking pre-push gate that the registry loads and that still selects
// fact/reducer contract changes (retargeted from retired openapi-surface in
// #13261 after go/internal/query moved to eshu-api).
func assertFactKindRegistryGate(t *testing.T, root string) {
	t.Helper()
	registry := readRepositoryFile(t, root, "specs/ci-gates.v1.yaml")
	paths, err := filepath.Glob(filepath.Join(root, "specs", "ci", "gates.d", "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("list ci-gates fragments: %v (found %d)", err, len(paths))
	}
	fragments := make(map[string]string, len(paths))
	for _, path := range paths {
		body, err := os.ReadFile(path) // #nosec G304 -- test reads a repo fixture path
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		fragments["ci/gates.d/"+filepath.Base(path)] = string(body)
	}
	if problem := factKindRegistryGateProblem(registry, fragments); problem != "" {
		t.Fatal(problem)
	}
}

// factKindRegistryRequiredTriggers are the contract paths whose changes must
// select the fact-kind-registry gate.
var factKindRegistryRequiredTriggers = []string{
	"go/internal/facts/**",
	"go/internal/reducer/**",
	"specs/fact-kind-registry.v1.yaml",
}

// factKindRegistryGateProblem reads only the fragments the registry lists in
// gate_fragments, keyed by their path relative to specs/, so a gate in an
// unlisted fragment counts as missing. It also rejects every field that lets
// ci-gates select skip the gate on a contract change: a CI-only tier or a
// missing trigger.
func factKindRegistryGateProblem(registry string, fragments map[string]string) string {
	type gate struct {
		ID       string
		Tier     string
		Blocking bool
		Triggers []string
		Local    struct {
			Command string
			PrePush string `yaml:"pre_push"`
		}
	}
	var listing struct {
		GateFragments []string `yaml:"gate_fragments"`
	}
	if err := yaml.Unmarshal([]byte(registry), &listing); err != nil {
		return err.Error()
	}
	var found []gate
	for _, name := range listing.GateFragments {
		text, ok := fragments[name]
		if !ok {
			return "specs/ci-gates.v1.yaml lists missing fragment " + name
		}
		var fragment struct{ Gates []gate }
		if err := yaml.Unmarshal([]byte(text), &fragment); err != nil {
			return err.Error()
		}
		for _, g := range fragment.Gates {
			if g.ID == "fact-kind-registry" {
				found = append(found, g)
			}
		}
	}
	if len(found) != 1 {
		return "the registry's gate_fragments must load exactly one fact-kind-registry gate"
	}
	g := found[0]
	if !g.Blocking || g.Local.Command != "bash scripts/verify/fact-kind-registry.sh" || g.Local.PrePush != "floor" {
		return "fact-kind-registry must be blocking and run bash scripts/verify/fact-kind-registry.sh in the pre-push floor"
	}
	// ci-gates select never runs ci-heavy or manual gates in the local lane,
	// so either tier would deselect the gate whatever its triggers say.
	if !slices.Contains([]string{"pre-commit", "pre-push", "pre-pr"}, g.Tier) {
		return "fact-kind-registry must use a local tier (pre-commit, pre-push or pre-pr), not " + g.Tier
	}
	for _, want := range factKindRegistryRequiredTriggers {
		if !slices.Contains(g.Triggers, want) {
			return "fact-kind-registry must trigger on " + want
		}
	}
	return ""
}

func TestGoCoreLinterRejectsDisabledOrMisplacedStep(t *testing.T) {
	root := repositoryRoot(t)
	workflow := readRepositoryFile(t, root, ".github/workflows/test.yml")
	action := readRepositoryFile(t, root, ".github/actions/ci-go-core/action.yml")
	condition := "${{ !cancelled() && (inputs.mode != 'smoke' || contains(fromJSON(inputs.gates), 'go-lint')) }}"
	// Scope both mutations to the real "Lint Go" step: the bare "if: <cond>"
	// needle first-matches the "Lint tools/codemod" step above it (identical
	// condition since ef92432), so the disabled seed flipped the wrong step
	// and the guard still saw Lint Go enabled.
	lintGoStep := "    - name: Lint Go\n      if: " + condition
	if !strings.Contains(action, lintGoStep) {
		t.Fatal("seed anchor: Lint Go step with go-lint smoke condition not found")
	}
	lintGoRun := lintGoStep + "\n      working-directory: go\n      shell: bash\n      run: golangci-lint run ./..."
	if !strings.Contains(action, lintGoRun) {
		t.Fatal("seed anchor: Lint Go run block not found")
	}
	for name, mutated := range map[string]string{
		"disabled":        strings.Replace(action, lintGoStep, "    - name: Lint Go\n      if: ${{ false }}", 1),
		"wrong directory": strings.Replace(action, lintGoRun, lintGoStep+"\n      working-directory: .\n      shell: bash\n      run: golangci-lint run ./...", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if mutated == action {
				t.Fatal("seed did not alter the actual action")
			}
			if goCoreLinterProblem(workflow, mutated) == "" {
				t.Fatal("guard accepted a disabled or misplaced lint step")
			}
		})
	}
}

func TestGoCoreLinterRejectsDisabledCaller(t *testing.T) {
	root := repositoryRoot(t)
	workflow := readRepositoryFile(t, root, ".github/workflows/test.yml")
	action := readRepositoryFile(t, root, ".github/actions/ci-go-core/action.yml")
	before := "name: Run selected Go core checks\n        if: ${{ !cancelled() }}"
	mutated := strings.Replace(workflow, before, "name: Run selected Go core checks\n        if: ${{ false }}", 1)
	if mutated == workflow {
		t.Fatal("seed did not alter the actual workflow caller")
	}
	if goCoreLinterProblem(mutated, action) == "" {
		t.Fatal("guard accepted a disabled composite caller")
	}
}

func TestFactKindRegistryGateRejectsWeakenedRegistration(t *testing.T) {
	root := repositoryRoot(t)
	registry := readRepositoryFile(t, root, "specs/ci-gates.v1.yaml")
	const name = "ci/gates.d/gates-03.yaml"
	original := readRepositoryFile(t, root, "specs/"+name)
	start := strings.Index(original, "  - id: fact-kind-registry\n")
	if start < 0 {
		t.Fatal("fact-kind-registry gate not found in gates-03.yaml")
	}
	end := strings.Index(original[start+1:], "\n  - id: ")
	if end < 0 {
		end = len(original) - start - 1
	}
	entry := original[start : start+1+end]
	// Each seed rewrites only the fact-kind-registry entry, so an earlier gate's
	// identical line cannot satisfy it.
	seed := func(old, replacement string) string {
		return original[:start] + strings.Replace(entry, old, replacement, 1) + original[start+len(entry):]
	}
	with := func(text string) map[string]string { return map[string]string{name: text} }
	only := "gate_fragments:\n  - " + name + "\n"
	if problem := factKindRegistryGateProblem(only, with(original)); problem != "" {
		t.Fatalf("real fragment rejected: %s", problem)
	}
	for _, trigger := range factKindRegistryRequiredTriggers {
		if !strings.Contains(entry, "      - \""+trigger+"\"\n") {
			t.Fatalf("seed anchor for trigger %s not found", trigger)
		}
	}
	for label, mutated := range map[string]string{
		"not blocking":        seed("    blocking: true\n", "    blocking: false\n"),
		"wrong command":       seed(`command: "bash scripts/verify/fact-kind-registry.sh"`, `command: "true"`),
		"not in floor":        seed("      pre_push: floor\n", "      pre_push: pre-pr\n"),
		"missing gate":        seed("  - id: fact-kind-registry\n", "  - id: fact-kind-registry-renamed\n"),
		"no facts trigger":    seed("      - \"go/internal/facts/**\"\n", ""),
		"no reducer trigger":  seed("      - \"go/internal/reducer/**\"\n", ""),
		"no registry trigger": seed("      - \"specs/fact-kind-registry.v1.yaml\"\n", ""),
		"ci-heavy tier":       seed("    tier: pre-pr\n", "    tier: ci-heavy\n"),
		"manual tier":         seed("    tier: pre-pr\n", "    tier: manual\n"),
	} {
		t.Run(label, func(t *testing.T) {
			if mutated == original {
				t.Fatal("seed did not alter the real registry fragment")
			}
			if factKindRegistryGateProblem(only, with(mutated)) == "" {
				t.Fatal("guard accepted a weakened fact-kind-registry registration")
			}
		})
	}
	// The real registry must list the fragment; dropping it hides the gate.
	if !strings.Contains(registry, "\n  - "+name+"\n") {
		t.Fatal("seed anchor: specs/ci-gates.v1.yaml does not list " + name)
	}
	unlisted := strings.Replace(registry, "\n  - "+name+"\n", "\n", 1)
	if factKindRegistryGateProblem(unlisted, with(original)) == "" {
		t.Fatal("guard accepted a registry that no longer lists the fact-kind-registry fragment")
	}
	if factKindRegistryGateProblem("gate_fragments:\n  - a.yaml\n  - b.yaml\n",
		map[string]string{"a.yaml": original, "b.yaml": original}) == "" {
		t.Fatal("guard accepted a duplicate fact-kind-registry gate")
	}
	if factKindRegistryGateProblem("gate_fragments:\n  - gone.yaml\n", with(original)) == "" {
		t.Fatal("guard accepted a registry that lists a missing fragment")
	}
}
