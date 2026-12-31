// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// docsCLIWorkflowClean is the smallest static-contract-gates.yml shape that
// satisfies the decoded docs-cli-env-refs contract: the gate job carries only
// the plan-selector `if`, and exactly one step runs the gate script with no
// guard keys. The second step keeps a legitimate `if:` so every mutant below
// proves the ban is scoped to the gate step, not file-wide.
const docsCLIWorkflowClean = `name: Static Contract Gates
on: [push]
jobs:
  gate:
    if: ${{ (github.event_name != 'schedule') && (github.event_name != 'pull_request' || (needs.pr-plan.result == 'success' && contains(fromJSON(needs.pr-plan.outputs.jobs || '{}')['ci.yml'], 'gate'))) }}
    name: Product Contract Gates
    runs-on: ubuntu-24.04
    defaults: {run: {shell: bash}}
    steps:
      - name: Verify docs CLI/env refs gate
        run: bash scripts/verify/docs-cli-env-refs.sh
      - name: Save static-contract cache
        if: ${{ github.event_name == 'push' }}
        run: echo ok
`

const (
	docsCLIRunLine       = "        run: bash scripts/verify/docs-cli-env-refs.sh\n"
	docsCLIJobIf         = "    if: ${{ (github.event_name != 'schedule') && (github.event_name != 'pull_request' || (needs.pr-plan.result == 'success' && contains(fromJSON(needs.pr-plan.outputs.jobs || '{}')['ci.yml'], 'gate'))) }}\n"
	docsCLIJobName       = "    name: Product Contract Gates\n"
	docsCLIJobDefaults   = "    defaults: {run: {shell: bash}}\n"
	docsCLIStepHead      = "      - name: Verify docs CLI/env refs gate\n" + docsCLIRunLine
	docsCLIStepEnvKnobs  = "        env:\n          ESHU_DOCS_CLI_ENV_DOCS_ROOT: /tmp/empty\n          ESHU_DOCS_CLI_ENV_MIN_ATTRIBUTED_SEGMENTS: '0'\n          ESHU_DOCS_CLI_ENV_PINNED_SKIPPED_LINES: '0'\n"
	docsCLIWorkflowShell = "defaults:\n  run:\n    shell: 'true {0}'\n"
)

// docsCLIStaticErrors returns only the DriftCheck errors raised by the
// decoded docs-cli-env-refs step check, so a fixture can stay minimal without
// every sibling drift check having to pass on it.
func docsCLIStaticErrors(errs []error) []string {
	var got []string
	for _, err := range errs {
		if msg := err.Error(); strings.Contains(msg, "docs-cli-env-refs static-contract") {
			got = append(got, msg)
		}
	}
	return got
}

// buildDocsCLIRepo writes a hermetic repo whose only workflow is
// static-contract-gates.yml with the given content.
func buildDocsCLIRepo(t *testing.T, workflow string) string {
	t.Helper()
	root := t.TempDir()
	wfDir := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".pre-commit-config.yaml"),
		[]byte(minimalPreCommit("docs-cli-env-refs")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "ci.yml"),
		[]byte(workflow), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// docsCLIRegistry builds the one-gate registry that arms the decoded check.
func docsCLIRegistry() *cigates.Registry {
	gate := gateWith("docs-cli-env-refs", "docs-cli-env-refs", "ci.yml")
	gate.CI.Job = "Product Contract Gates"
	return minimalReg([]cigates.Gate{gate}, nil, nil)
}

// TestCheckDocsCLIEnvRefsStepDecoded pins the #12118 round-4 contract: the
// guards assert on the DECODED workflow, so every YAML spelling that decodes
// to a neutering key fails — unicode-escaped quoted keys, the explicit
// `? key` form, flow mappings, folded keys — not just the bare `key:` form
// the retired shell regexes matched. Key PRESENCE is the violation: a
// `continue-on-error: false` still fails, because the registry claims a
// blocking runner with no such key at all.
func TestCheckDocsCLIEnvRefsStepDecoded(t *testing.T) {
	t.Parallel()

	afterRun := func(extra string) string {
		return strings.Replace(docsCLIWorkflowClean, docsCLIRunLine, docsCLIRunLine+extra, 1)
	}
	afterJobName := func(extra string) string {
		return strings.Replace(docsCLIWorkflowClean, docsCLIJobName, docsCLIJobName+extra, 1)
	}
	// withoutJobDefaults strips the clean fixture's required job shell pin.
	withoutJobDefaults := func(workflow string) string {
		return strings.Replace(workflow, docsCLIJobDefaults, "", 1)
	}
	// atRoot inserts workflow-level keys before the jobs mapping.
	atRoot := func(workflow, extra string) string {
		return strings.Replace(workflow, "jobs:\n", extra+"jobs:\n", 1)
	}

	tests := []struct {
		name     string
		workflow string
		wantErr  bool
	}{
		{name: "clean", workflow: docsCLIWorkflowClean},
		{name: "step continue-on-error plain", workflow: afterRun("        continue-on-error: true\n"), wantErr: true},
		{name: "step continue-on-error false still banned", workflow: afterRun("        continue-on-error: false\n"), wantErr: true},
		{name: "step continue-on-error double-quoted key", workflow: afterRun("        \"continue-on-error\": true\n"), wantErr: true},
		{name: "step continue-on-error single-quoted key", workflow: afterRun("        'continue-on-error': true\n"), wantErr: true},
		{name: "step continue-on-error space before colon", workflow: afterRun("        continue-on-error : true\n"), wantErr: true},
		{name: "step continue-on-error unicode-escaped key", workflow: afterRun("        \"continue-on-\\u0065rror\": true\n"), wantErr: true},
		{name: "step continue-on-error case variant key", workflow: afterRun("        Continue-On-Error: true\n"), wantErr: true},
		{name: "step continue-on-error explicit key", workflow: afterRun("        ? continue-on-error\n        : true\n"), wantErr: true},
		{name: "step continue-on-error folded key", workflow: afterRun("        \"continue-on-\\\n          error\": true\n"), wantErr: true},
		{name: "step if plain", workflow: afterRun("        if: ${{ false }}\n"), wantErr: true},
		{name: "step if unicode-escaped key", workflow: afterRun("        \"\\u0069f\": ${{ false }}\n"), wantErr: true},
		{name: "step if quoted key", workflow: afterRun("        'if': ${{ false }}\n"), wantErr: true},
		{name: "step flow mapping with continue-on-error", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIStepHead,
			"      - {name: \"Verify docs CLI/env refs gate\", run: \"bash scripts/verify/docs-cli-env-refs.sh\", continue-on-error: true}\n", 1), wantErr: true},
		{name: "step duplicate run key", workflow: afterRun("        run: echo neutered\n"), wantErr: true},
		{name: "step removed", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIStepHead, "", 1), wantErr: true},
		{name: "step renamed", workflow: strings.Replace(docsCLIWorkflowClean,
			"      - name: Verify docs CLI/env refs gate\n", "      - name: Verify docs references\n", 1), wantErr: true},
		{name: "step run changed", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIRunLine, "        run: echo ok\n", 1), wantErr: true},
		{name: "job continue-on-error plain", workflow: afterJobName("    continue-on-error: true\n"), wantErr: true},
		{name: "job continue-on-error unicode-escaped key", workflow: afterJobName("    \"continue-on-\\u0065rror\": \"true\"\n"), wantErr: true},
		{name: "job if neutered", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIJobIf, "    if: ${{ false }}\n", 1), wantErr: true},
		{name: "job if removed", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIJobIf, "", 1), wantErr: true},
		{name: "job if block scalar false", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIJobIf, "    if: >-\n      ${{ false }}\n", 1), wantErr: true},
		{name: "step shell true template", workflow: afterRun("        shell: 'true {0}'\n"), wantErr: true},
		{name: "step shell unicode-escaped key", workflow: afterRun("        \"\\u0073hell\": bash\n"), wantErr: true},
		{name: "step shell bash still banned", workflow: afterRun("        shell: bash\n"), wantErr: true},
		{name: "step working-directory", workflow: afterRun("        working-directory: docs/public\n"), wantErr: true},
		{name: "step working-directory benign value still banned", workflow: afterRun("        working-directory: .\n"), wantErr: true},
		{name: "job defaults shell true template", workflow: afterJobName("    defaults:\n      run:\n        shell: 'true {0}'\n"), wantErr: true},
		{name: "job defaults shell flow true template", workflow: afterJobName("    defaults: {run: {shell: 'true {0}'}}\n"), wantErr: true},
		{name: "job defaults shell sh not pinned", workflow: afterJobName("    defaults: {run: {shell: sh}}\n"), wantErr: true},
		{name: "job defaults shell bash pinned", workflow: afterJobName("    defaults: {run: {shell: bash}}\n")},
		{name: "job defaults removed", workflow: withoutJobDefaults(docsCLIWorkflowClean), wantErr: true},
		{name: "job defaults without shell", workflow: strings.Replace(docsCLIWorkflowClean, docsCLIJobDefaults, "    defaults: {run: {working-directory: .}}\n", 1), wantErr: true},
		{name: "job defaults working-directory", workflow: afterJobName("    defaults: {run: {working-directory: docs/public}}\n"), wantErr: true},
		{name: "workflow defaults shell true with job defaults removed", workflow: withoutJobDefaults(atRoot(docsCLIWorkflowClean, docsCLIWorkflowShell)), wantErr: true},
		{name: "workflow defaults shell true with job bash pin", workflow: atRoot(docsCLIWorkflowClean, docsCLIWorkflowShell), wantErr: true},
		{name: "workflow defaults shell sh", workflow: atRoot(docsCLIWorkflowClean, "defaults: {run: {shell: sh}}\n"), wantErr: true},
		{name: "workflow defaults shell flow true template", workflow: atRoot(docsCLIWorkflowClean, "defaults: {run: {shell: 'true {0}'}}\n"), wantErr: true},
		{name: "workflow defaults shell bash with job pin", workflow: atRoot(docsCLIWorkflowClean, "defaults: {run: {shell: bash}}\n")},
		{name: "workflow defaults shell bash without job pin", workflow: withoutJobDefaults(atRoot(docsCLIWorkflowClean, "defaults: {run: {shell: bash}}\n")), wantErr: true},
		{name: "workflow defaults working-directory", workflow: atRoot(docsCLIWorkflowClean, "defaults: {run: {working-directory: docs/public}}\n"), wantErr: true},
		{name: "step env checker knobs", workflow: afterRun(docsCLIStepEnvKnobs), wantErr: true},
		{name: "step env checker knob lowercase key", workflow: afterRun("        env: {eshu_docs_cli_env_docs_root: /tmp/empty}\n"), wantErr: true},
		{name: "step env checker knob unicode-escaped key", workflow: afterRun("        env: {\"ESHU_DOCS_CLI_ENV_\\u0044OCS_ROOT\": /tmp/empty}\n"), wantErr: true},
		{name: "step env BASH_ENV", workflow: afterRun("        env: {BASH_ENV: /tmp/prelude.sh}\n"), wantErr: true},
		{name: "step env bash_env lowercase", workflow: afterRun("        env: {bash_env: /tmp/prelude.sh}\n"), wantErr: true},
		{name: "job env BASH_ENV", workflow: afterJobName("    env: {BASH_ENV: /tmp/prelude.sh}\n"), wantErr: true},
		{name: "workflow env BASH_ENV", workflow: atRoot(docsCLIWorkflowClean, "env: {BASH_ENV: /tmp/prelude.sh}\n"), wantErr: true},
		{name: "step env PATH", workflow: afterRun("        env: {PATH: /tmp/bin:/usr/bin:/bin}\n"), wantErr: true},
		{name: "job env checker knobs", workflow: afterJobName("    env:\n      ESHU_DOCS_CLI_ENV_DOCS_ROOT: /tmp/empty\n      ESHU_DOCS_CLI_ENV_MIN_ATTRIBUTED_SEGMENTS: '0'\n      ESHU_DOCS_CLI_ENV_PINNED_SKIPPED_LINES: '0'\n"), wantErr: true},
		{name: "workflow env checker knobs", workflow: atRoot(docsCLIWorkflowClean, "env:\n  ESHU_DOCS_CLI_ENV_DOCS_ROOT: /tmp/empty\n  ESHU_DOCS_CLI_ENV_MIN_ATTRIBUTED_SEGMENTS: '0'\n  ESHU_DOCS_CLI_ENV_PINNED_SKIPPED_LINES: '0'\n"), wantErr: true},
		{name: "step env unrelated key still banned", workflow: afterRun("        env: {SOME_OTHER_FLAG: '1'}\n"), wantErr: true},
		{name: "unrelated workflow and job env pass", workflow: func() string {
			wf := atRoot(docsCLIWorkflowClean, "env: {CGO_CFLAGS: '-O2 -g -std=gnu17'}\n")
			return strings.Replace(wf, docsCLIJobName, docsCLIJobName+"    env: {GOTOOLCHAIN: local, GOCACHE: /tmp/eshu-ci/go-build, GOMODCACHE: /tmp/eshu-ci/go-mod}\n", 1)
		}()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := buildDocsCLIRepo(t, tt.workflow)
			got := docsCLIStaticErrors(cigates.DriftCheck(root, docsCLIRegistry()))
			if tt.wantErr && len(got) == 0 {
				t.Fatalf("mutant %q: got no docs-cli-env-refs error, want one", tt.name)
			}
			if !tt.wantErr && len(got) != 0 {
				t.Fatalf("clean fixture: got %d docs-cli-env-refs errors, want 0:\n%s",
					len(got), strings.Join(got, "\n"))
			}
		})
	}
}

// TestCheckDocsCLIEnvRefsStepSkipsWithoutGate proves synthetic drift fixtures
// stay untouched: with no docs-cli-env-refs gate in the registry the decoded
// check does not read the workflow at all, even a neutered one.
func TestCheckDocsCLIEnvRefsStepSkipsWithoutGate(t *testing.T) {
	t.Parallel()

	neutered := strings.Replace(docsCLIWorkflowClean, docsCLIRunLine,
		docsCLIRunLine+"        continue-on-error: true\n", 1)
	root := buildDocsCLIRepo(t, neutered)
	reg := minimalReg([]cigates.Gate{gateWith("other-gate", "other-gate", "ci.yml")}, nil, nil)

	if got := docsCLIStaticErrors(cigates.DriftCheck(root, reg)); len(got) != 0 {
		t.Fatalf("registry without the gate: got %d errors, want 0:\n%s", len(got), strings.Join(got, "\n"))
	}
}

// TestCheckDocsCLIEnvRefsStepEnvKnobs proves every env knob the gate script
// reads (scripts/verify/docs-cli-env-refs.sh) is rejected on the gate step:
// each maps to a checker flag, a built binary, or the build cache, so any one
// of them can make the gate check nothing or run a stand-in binary.
func TestCheckDocsCLIEnvRefsStepEnvKnobs(t *testing.T) {
	t.Parallel()

	knobs := []string{
		"ESHU_DOCS_CLI_ENV_DOCS_ROOT",
		"ESHU_DOCS_CLI_ENV_INTERNAL_DOCS_ROOT",
		"ESHU_DOCS_CLI_ENV_BASELINE_PATH",
		"ESHU_DOCS_CLI_ENV_BASELINE_CEILING_PATH",
		"ESHU_DOCS_CLI_ENV_GOCACHE",
		"ESHU_DOCS_CLI_ENV_ESHU_BINARY",
		"ESHU_DOCS_CLI_ENV_CHECKER_BINARY",
		"ESHU_DOCS_CLI_ENV_PINNED_SKIPPED_LINES",
		"ESHU_DOCS_CLI_ENV_MIN_ATTRIBUTED_SEGMENTS",
		"ESHU_DOCS_CLI_ENV_INTERNAL_PINNED_SKIPPED_LINES",
		"ESHU_DOCS_CLI_ENV_INTERNAL_MIN_ATTRIBUTED_SEGMENTS",
	}
	for _, knob := range knobs {
		t.Run(knob, func(t *testing.T) {
			t.Parallel()

			workflow := strings.Replace(docsCLIWorkflowClean, docsCLIRunLine,
				docsCLIRunLine+"        env: {"+knob+": neutered}\n", 1)
			root := buildDocsCLIRepo(t, workflow)
			if got := docsCLIStaticErrors(cigates.DriftCheck(root, docsCLIRegistry())); len(got) == 0 {
				t.Fatalf("step env %s: got no docs-cli-env-refs error, want one", knob)
			}
		})
	}
}

// TestCheckDocsCLIEnvRefsStepCommittedWorkflow is the live GREEN proof: the
// committed static-contract-gates.yml satisfies the decoded contract today.
func TestCheckDocsCLIEnvRefsStepCommittedWorkflow(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..", "..")
	reg := mustLoadCommittedRegistryForPrewarmTest(t, repoRoot)
	if got := docsCLIStaticErrors(cigates.DriftCheck(repoRoot, reg)); len(got) != 0 {
		t.Fatalf("committed workflow: got %d errors, want 0:\n%s", len(got), strings.Join(got, "\n"))
	}
}

func mustLoadCommittedRegistryForPrewarmTest(t *testing.T, repoRoot string) *cigates.Registry {
	t.Helper()
	reg, err := cigates.Load(filepath.Join(repoRoot, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatalf("Load(specs/ci-gates.v1.yaml): %v", err)
	}
	return reg
}
