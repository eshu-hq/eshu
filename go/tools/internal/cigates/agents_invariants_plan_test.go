// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// The ledger of scripts/verify/audit-agents-invariants.py holds columns derived from
// the head graph and line numbers of READMEs. Regenerating it is therefore
// asked only of pull requests that change the audit files; every other pull
// request and every push to main must not run check mode (#12036).
const (
	ledgerGate   = "agents-invariants-ledger"
	enforceGate  = "agents-invariants"
	checkCommand = "audit-agents-invariants.py --check"
)

func TestAgentsInvariantsLedgerGateIsPathSelected(t *testing.T) {
	t.Parallel()
	reg, err := cigates.Load("../../../../specs/ci-gates.v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[string][]string{"test.yml": {"verify-contracts"}}
	for _, tt := range []struct {
		path   string
		ledger bool
	}{
		{path: "go/internal/query/handler.go"},
		{path: "go/internal/query/README.md"},
		{path: "go/internal/invariants/imports_test.go"},
		{path: "specs/agents-invariant-audit/ledger.tsv", ledger: true},
		{path: "specs/agents-invariant-audit/exceptions.tsv", ledger: true},
		{path: "scripts/verify/audit-agents-invariants.py", ledger: true},
		{path: "scripts/lib/agents_audit/ledger.py", ledger: true},
	} {
		ids, err := cigates.SelectPRGateIDs(reg, nil, []string{tt.path}, false, "full", jobs)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(ids, ledgerGate); got != tt.ledger {
			t.Errorf("%s selects %s = %v, want %v", tt.path, ledgerGate, got, tt.ledger)
		}
		if strings.HasPrefix(tt.path, "go/") && strings.HasSuffix(tt.path, ".go") && !slices.Contains(ids, enforceGate) {
			t.Errorf("%s does not select %s", tt.path, enforceGate)
		}
	}
}

// TestDocumentedMarkdownRunsTheInvariants covers a pull request that edits only
// a Markdown file the ledger cites with documented:. Its Go test must run:
// the plan must select the enforcement gate (so verify-contracts is planned
// and its invariants step's gate condition holds), and the lockstep filter
// must match the file (so test.yml does not skip the job as docs-only).
func TestDocumentedMarkdownRunsTheInvariants(t *testing.T) {
	t.Parallel()
	reg, err := cigates.Load("../../../../specs/ci-gates.v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../../../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := dorny.DornyFilterStepsResolved("../../../..", raw)
	if err != nil {
		t.Fatal(err)
	}
	lockstep, ok := dorny.DornyFilterStepWithKey(steps, "lockstep")
	if !ok {
		t.Fatal("test.yml has no lockstep filter")
	}
	ledger, err := os.ReadFile("../../../../specs/agents-invariant-audit/ledger.tsv")
	if err != nil {
		t.Fatal(err)
	}
	cited := map[string]bool{}
	for _, line := range strings.Split(string(ledger), "\n") {
		cols := strings.Split(line, "\t")
		if len(cols) < 9 {
			continue
		}
		if rest, ok := strings.CutPrefix(cols[8], "documented:"); ok {
			if path, _, _ := strings.Cut(rest, ":"); strings.HasSuffix(path, ".md") {
				cited[path] = true
			}
		}
	}
	if len(cited) == 0 {
		t.Fatal("ledger cites no Markdown file")
	}
	jobs := map[string][]string{"test.yml": {"verify-contracts"}}
	for path := range cited {
		ids, err := cigates.SelectPRGateIDs(reg, nil, []string{path}, false, "full", jobs)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(ids, enforceGate) {
			t.Errorf("%s alone does not select %s", path, enforceGate)
		}
		if !dorny.DornySomeMatch(lockstep.Filters["lockstep"], []string{path}) {
			t.Errorf("%s alone does not match the test.yml lockstep filter", path)
		}
	}
}

// The planner's two other modes bound the promise above: a truncated file
// listing selects every gate, so check mode can run on a large unrelated pull
// request, and a smoke plan keeps only fast tiers, so it never runs check mode.
func TestAgentsInvariantsLedgerGateInOtherPlanModes(t *testing.T) {
	t.Parallel()
	reg, err := cigates.Load("../../../../specs/ci-gates.v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[string][]string{"test.yml": {"verify-contracts"}}
	// A smoke plan must know the job of every fast gate it matches.
	owned := map[string][]string{}
	for _, gate := range reg.Gates {
		if job := gate.CI.Job; job != "" && !slices.Contains(owned[gate.CI.Workflow], job) {
			owned[gate.CI.Workflow] = append(owned[gate.CI.Workflow], job)
		}
	}
	var defs []manifest.PRWorkflowDefinition
	for file, names := range owned {
		defs = append(defs, manifest.PRWorkflowDefinition{File: file, Jobs: names})
	}
	for _, tt := range []struct {
		name, path, mode string
		truncated, want  bool
	}{
		{name: "truncated listing", path: "go/internal/query/handler.go", mode: "full", truncated: true, want: true},
		{name: "smoke", path: "specs/agents-invariant-audit/ledger.tsv", mode: "smoke"},
	} {
		ids, err := cigates.SelectPRGateIDs(reg, defs, []string{tt.path}, tt.truncated, tt.mode, jobs)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(ids, ledgerGate); got != tt.want {
			t.Errorf("%s selects %s = %v, want %v", tt.name, ledgerGate, got, tt.want)
		}
	}
}

func TestAgentsInvariantsLedgerStepRunsOnlyOnPullRequests(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../../../.github/actions/ci-verify-contracts/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	var action struct {
		Runs struct {
			Steps []struct {
				If  string `yaml:"if"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(data, &action); err != nil {
		t.Fatal(err)
	}
	const want = "${{ github.event_name == 'pull_request' && contains(fromJSON(inputs.gates || '[]'), '" + ledgerGate + "') }}"
	steps := 0
	for _, step := range action.Runs.Steps {
		if !strings.Contains(step.Run, checkCommand) {
			continue
		}
		steps++
		if step.If != want {
			t.Errorf("check-mode step condition = %q, want %q", step.If, want)
		}
	}
	if steps != 1 {
		t.Fatalf("%d steps run check mode, want 1", steps)
	}

	// Check mode reads the corpus and each evidence commit from history.
	workflow, err := os.ReadFile("../../../../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string         `yaml:"uses"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(workflow, &parsed); err != nil {
		t.Fatal(err)
	}
	full := false
	for _, step := range parsed.Jobs["verify-contracts"].Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			full = step.With["fetch-depth"] == 0
		}
	}
	if !full {
		t.Error("verify-contracts does not check out full history")
	}
}
