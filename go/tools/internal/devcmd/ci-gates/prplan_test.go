// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
	"github.com/eshu-hq/eshu/go/tools/internal/reporoot"
	"gopkg.in/yaml.v3"
)

func TestTrustedPRWorkflowDefinitionsKeepNonGateEventSemantics(t *testing.T) {
	defs, err := trustedPRWorkflowDefinitions(reporoot.MustRoot())
	if err != nil {
		t.Fatal(err)
	}
	byFile := make(map[string]manifest.PRWorkflowDefinition)
	for _, def := range defs {
		byFile[def.File] = def
	}
	for _, file := range []string{"test.yml", "build.yml"} {
		if _, ok := byFile[file]; !ok {
			t.Fatalf("missing PR workflow %s", file)
		}
	}
	if !byFile["test.yml"].Synchronize || !byFile["build.yml"].Synchronize {
		t.Fatal("synchronize workflows were not parsed")
	}
	if !reflect.DeepEqual(byFile["build.yml"].Branches, []string{"main"}) {
		t.Fatalf("build workflow lost base branch filter: %v", byFile["build.yml"].Branches)
	}
	if len(byFile["build.yml"].Paths) == 0 {
		t.Fatal("non-gate build workflow lost paths allowlist")
	}
	// Real-tree guard: decode every workflow in .github/workflows/ and verify
	// that any workflow whose on.pull_request.types omits synchronize (such as
	// labeled-only or opened-only workflows) never joins the synchronize plan.
	realEntries, err := os.ReadDir(filepath.Join(reporoot.MustRoot(), ".github", "workflows"))
	if err != nil {
		t.Fatalf("read real workflows dir: %v", err)
	}
	for _, entry := range realEntries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yml") && !strings.HasSuffix(entry.Name(), ".yaml")) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(reporoot.MustRoot(), ".github", "workflows", entry.Name()))
		if err != nil {
			t.Fatalf("read real workflow %s: %v", entry.Name(), err)
		}
		var doc struct {
			On yaml.Node `yaml:"on"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse real workflow %s: %v", entry.Name(), err)
		}
		prTypes := pullRequestEventTypes(&doc.On)
		if len(prTypes) > 0 && !slices.Contains(prTypes, "synchronize") {
			def, ok := byFile[entry.Name()]
			if !ok {
				t.Fatalf("real workflow %s declares pull_request.types=%v but is missing from trusted PR defs", entry.Name(), prTypes)
			}
			if def.Synchronize {
				t.Fatalf("real workflow %s declares pull_request.types=%v without synchronize but joined synchronize plan", entry.Name(), prTypes)
			}
		}
	}

	t.Run("labeled_only_stays_off_synchronize", func(t *testing.T) {
		root := t.TempDir()
		workflowDir := filepath.Join(root, ".github", "workflows")
		if err := os.MkdirAll(workflowDir, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			filepath.Join(workflowDir, "sync.yml"):    "name: Sync\non:\n  pull_request:\n    types: [opened, synchronize]\njobs:\n  check:\n    runs-on: ubuntu-latest\n",
			filepath.Join(workflowDir, "labeled.yml"): "name: Labeled Only\non:\n  pull_request:\n    types: [labeled]\njobs:\n  optin:\n    runs-on: ubuntu-latest\n",
		}
		for path, body := range files {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		fixtureDefs, err := trustedPRWorkflowDefinitions(root)
		if err != nil {
			t.Fatal(err)
		}
		fixtureByFile := make(map[string]manifest.PRWorkflowDefinition, len(fixtureDefs))
		for _, def := range fixtureDefs {
			fixtureByFile[def.File] = def
		}
		if _, ok := fixtureByFile["labeled.yml"]; !ok {
			t.Fatalf("missing labeled-only PR workflow in fixture defs: %#v", fixtureDefs)
		}
		if !fixtureByFile["sync.yml"].Synchronize {
			t.Fatal("synchronize fixture workflow must join synchronize plan")
		}
		if fixtureByFile["labeled.yml"].Synchronize {
			t.Fatal("opened/labeled-only workflows must not join synchronize plan")
		}
	})
}

func pullRequestEventTypes(onNode *yaml.Node) []string {
	if onNode == nil || onNode.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(onNode.Content); i += 2 {
		if onNode.Content[i].Value != "pull_request" {
			continue
		}
		prNode := onNode.Content[i+1]
		if prNode.Kind != yaml.MappingNode {
			return nil
		}
		for j := 0; j+1 < len(prNode.Content); j += 2 {
			if prNode.Content[j].Value != "types" {
				continue
			}
			typesNode := prNode.Content[j+1]
			switch typesNode.Kind {
			case yaml.ScalarNode:
				if s := strings.TrimSpace(typesNode.Value); s != "" {
					return []string{s}
				}
			case yaml.SequenceNode:
				var out []string
				for _, item := range typesNode.Content {
					if s := strings.TrimSpace(item.Value); s != "" {
						out = append(out, s)
					}
				}
				return out
			}
		}
	}
	return nil
}

func TestTrustedPRWorkflowDefinitionsExcludeScheduledHeavyWorkflows(t *testing.T) {
	defs, err := trustedPRWorkflowDefinitions(reporoot.MustRoot())
	if err != nil {
		t.Fatal(err)
	}
	scheduledOnly := map[string]bool{
		"maintenance-scheduled.yml":   true,
		"reducer-contention-gate.yml": true,
		"golden-corpus-gate.yml":      true,
		"health-alarms.yml":           true,
	}
	for _, def := range defs {
		if scheduledOnly[def.File] {
			t.Errorf("scheduled-only workflow %q must not be in trusted PR workflow definitions", def.File)
		}
	}
}

func TestCallableFragmentOnlyChangeSelectsOwnFullJobs(t *testing.T) {
	defs, err := trustedPRWorkflowDefinitions(reporoot.MustRoot())
	if err != nil {
		t.Fatal(err)
	}
	fragmentCount := 0
	for _, def := range defs {
		path := filepath.ToSlash(filepath.Join("specs", "ci", "pr-workflows.d", def.File))
		if _, err := os.Stat(filepath.Join(reporoot.MustRoot(), path)); os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		fragmentCount++
		t.Run(def.File, func(t *testing.T) {
			jobs, err := cigates.PlanPRWorkflows(defs, []string{path}, false, "main", "full", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(jobs[def.File], def.Jobs) {
				t.Fatalf("fragment-only plan selected %v for %s; want all %v", jobs[def.File], def.File, def.Jobs)
			}
		})
	}
	if fragmentCount != 13 {
		t.Fatalf("checked %d callable fragments; want 13", fragmentCount)
	}
}

func TestBuildPRPlanWorkflowDefinitionChangeForcesFull(t *testing.T) {
	t.Parallel()
	runner := &endpointRunner{routes: map[string]string{
		"--json headRefOid":   headSHAFixture,
		"--json changedFiles": "1",
		"--json baseRefName":  "main",
		"/pulls/42/files":     `[[{"filename":".github/workflows/test.yml"}]]`,
	}}
	defs := []manifest.PRWorkflowDefinition{
		{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-race-complete"}},
		{File: "opened.yml", Name: "Opened", Synchronize: false, Jobs: []string{"invite"}},
	}
	reg := &cigates.Registry{Gates: []cigates.Gate{{ID: "go-core", Tier: cigates.TierPrePR, Triggers: []string{".github/**"}, CI: cigates.CI{Workflow: "test.yml", Job: "go-core"}}}}
	ctx := withTestedInput(context.Background(), testedInput{RunID: 101, Attempt: 1, MergeSHA: testedMergeSHA, MergeTree: testedTreeSHA})
	got, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != 2 || got.Mode != "full" || got.HeadSHA != headSHAFixture || got.TargetRunID != 101 || got.TargetAttempt != 1 || got.MergeSHA != testedMergeSHA || got.MergeTree != testedTreeSHA || !reflect.DeepEqual(got.Workflows, []string{"test.yml"}) || !reflect.DeepEqual(got.Jobs["test.yml"], []string{"go-core", "go-race-complete"}) || !reflect.DeepEqual(got.Gates, []string{"go-core"}) {
		t.Fatalf("plan = %#v", got)
	}
	for _, call := range runner.calls {
		if strings.Contains(call, "git/commits") || strings.Contains(call, "graphql") {
			t.Fatalf("definition change tried a transfer probe: %s", call)
		}
	}
}

func TestValidatePRPlanRejectsMissingAndUnsupportedOutputs(t *testing.T) {
	t.Parallel()
	good := prPlan{SchemaVersion: 2, Mode: "full", HeadSHA: headSHAFixture, TargetRunID: 101, TargetAttempt: 1, MergeSHA: testedMergeSHA, MergeTree: testedTreeSHA, Workflows: []string{"test.yml"}, Jobs: map[string][]string{"test.yml": {"go-core"}}, Gates: []string{"go-core"}, Reason: "full"}
	if err := validatePRPlan(good); err != nil {
		t.Fatalf("valid plan: %v", err)
	}
	bad := []prPlan{
		{SchemaVersion: 2, Mode: good.Mode, HeadSHA: good.HeadSHA, Workflows: good.Workflows, Jobs: good.Jobs, Gates: good.Gates, Reason: good.Reason},
		{SchemaVersion: 1, Mode: "full", HeadSHA: headSHAFixture, Workflows: []string{}, Jobs: map[string][]string{}, Gates: []string{}, Reason: "full"},
		{SchemaVersion: 1, Mode: "reuse", HeadSHA: headSHAFixture, Workflows: []string{}, Jobs: map[string][]string{}, Gates: []string{}, Reason: "reuse"},
		{SchemaVersion: 1, Mode: "smoke", HeadSHA: headSHAFixture, Workflows: []string{"test.yml"}, Jobs: map[string][]string{}, Gates: []string{}, Reason: "smoke"},
		{SchemaVersion: 1, Mode: "smoke", HeadSHA: headSHAFixture, Workflows: good.Workflows, Jobs: good.Jobs, Gates: good.Gates, Reason: "smoke"},
		{SchemaVersion: 1, Mode: "full", HeadSHA: headSHAFixture, SourceSHA: reuseOldSHA, Tree: reuseOtherTree, Workflows: good.Workflows, Jobs: good.Jobs, Gates: good.Gates, Reason: "full"},
	}
	for _, plan := range bad {
		if err := validatePRPlan(plan); err == nil {
			t.Fatalf("invalid plan accepted: %#v", plan)
		}
	}
}

func TestTrustedPRWorkflowDefinitionsIncludeCallableFragment(t *testing.T) {
	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	fragmentDir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	if err := os.MkdirAll(workflowDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fragmentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	workflow := "name: Frontend\non:\n  workflow_call:\njobs:\n  console:\n    name: Console\n    runs-on: ubuntu-latest\n"
	if err := os.WriteFile(filepath.Join(workflowDir, "frontend.yml"), []byte(workflow), 0o644); err != nil {
		t.Fatal(err)
	}
	fragment := "schema_version: 1\nworkflows:\n  - file: frontend.yml\n    name: Frontend\n    synchronize: true\n    branches: [main]\n    paths: ['apps/**']\n    jobs: [console]\n    job_names: {console: Console}\n"
	if err := os.WriteFile(filepath.Join(fragmentDir, "frontend.yaml"), []byte(fragment), 0o644); err != nil {
		t.Fatal(err)
	}
	defs, err := trustedPRWorkflowDefinitions(root)
	if err != nil || len(defs) != 1 || defs[0].File != "frontend.yml" || !reflect.DeepEqual(defs[0].Paths, []string{"apps/**"}) {
		t.Fatalf("callable fragment = %#v, err=%v", defs, err)
	}
	if err := os.WriteFile(filepath.Join(workflowDir, "frontend.yml"), []byte(strings.Replace(workflow, "workflow_call:", "pull_request:\n  workflow_call:", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := trustedPRWorkflowDefinitions(root); err == nil {
		t.Fatal("manifest leaf retained a direct pull_request trigger")
	}
}

func TestTrustedPRWorkflowDefinitionsRejectDuplicateCallerStem(t *testing.T) {
	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	fragmentDir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	for _, dir := range []string{workflowDir, fragmentDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(workflowDir, "frontend.yml"):  "name: Frontend Old\non: {pull_request: {types: [opened, synchronize]}}\njobs: {console: {runs-on: ubuntu-latest}}\n",
		filepath.Join(workflowDir, "frontend.yaml"): "name: Frontend New\non: {workflow_call: {}}\njobs: {console: {runs-on: ubuntu-latest}}\n",
		filepath.Join(fragmentDir, "frontend.yml"):  "schema_version: 1\nworkflows:\n- file: frontend.yaml\n  name: Frontend New\n  synchronize: true\n  jobs: [console]\n",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := trustedPRWorkflowDefinitions(root); err == nil || !strings.Contains(err.Error(), "caller stem") {
		t.Fatalf("same caller stem across direct and callable leaves must fail: %v", err)
	}
}

func TestTrustedPRWorkflowDefinitionsRejectManifestDrift(t *testing.T) {
	for _, fragment := range []string{
		"schema_version: 2\nworkflows:\n  - file: frontend.yml\n    name: Frontend\n    synchronize: true\n    jobs: [console]\n    job_names: {console: Console}\n",
		"schema_version: 1\nworkflows:\n  - file: frontend.yml\n    name: Frontend\n    synchronize: true\n    jobs: [missing]\n    job_names: {missing: Console}\n",
	} {
		root := t.TempDir()
		workflowDir := filepath.Join(root, ".github", "workflows")
		fragmentDir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
		if err := os.MkdirAll(workflowDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(fragmentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workflowDir, "frontend.yml"), []byte("name: Frontend\non: {workflow_call: {}}\njobs:\n  console:\n    name: Console\n    runs-on: ubuntu-latest\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fragmentDir, "frontend.yaml"), []byte(fragment), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := trustedPRWorkflowDefinitions(root); err == nil {
			t.Fatalf("drift accepted: %s", fragment)
		}
	}
}

func TestSmokeJobIDsKeepRequiredGoUmbrellas(t *testing.T) {
	t.Parallel()
	reg := &cigates.Registry{
		Gates:                []cigates.Gate{{ID: "fast", Blocking: true, Tier: cigates.TierPrePush, Triggers: []string{"go/**"}, CI: cigates.CI{Workflow: "test.yml", Job: "go-core"}}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{{Context: "go-core-complete", Workflow: "test.yml", Job: "go-core-complete"}, {Context: "go-race-complete", Workflow: "test.yml", Job: "go-race-complete"}},
	}
	defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
	got, err := smokeJobIDs(reg, defs, []string{"go/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"go-core", "go-core-complete", "go-race-complete"} {
		if !slices.Contains(got["test.yml"], job) {
			t.Fatalf("smoke lost %s: %v", job, got)
		}
	}
}

func TestBuildPRPlanRejectsMissingSelectedGateWorkflow(t *testing.T) {
	t.Parallel()
	runner := &endpointRunner{routes: map[string]string{
		"--json headRefOid":   headSHAFixture,
		"--json baseRefName":  "main",
		"--json changedFiles": "1",
		"/pulls/42/files":     `[[{"filename":".github/workflows/test.yml"}]]`,
	}}
	defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core"}}}
	reg := &cigates.Registry{Gates: []cigates.Gate{{ID: "missing", Blocking: true, Triggers: []string{".github/**"}, CI: cigates.CI{Workflow: "missing.yml", Job: "verify"}}}}
	if _, err := buildPRPlan(context.Background(), runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture); err == nil {
		t.Fatal("selected blocking workflow absent from direct or fragment inventory")
	}
}

func TestSmokeJobIDsRejectsAggregateOnlySelection(t *testing.T) {
	t.Parallel()
	reg := &cigates.Registry{
		Gates:                []cigates.Gate{{ID: "heavy", Blocking: true, Tier: cigates.TierCIHeavy, Triggers: []string{"go/**"}, CI: cigates.CI{Workflow: "test.yml", Job: "go-race"}}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{{Context: "go-core-complete", Workflow: "test.yml", Job: "go-core-complete"}, {Context: "go-race-complete", Workflow: "test.yml", Job: "go-race-complete"}},
	}
	defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-race", "go-core-complete", "go-race-complete"}}}
	if _, err := smokeJobIDs(reg, defs, []string{"go/x.go"}); err == nil {
		t.Fatal("aggregate-only smoke must fall back to full")
	}
}

func ghContentsJSON(t *testing.T, body string) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}{
		Encoding: "base64",
		Content:  base64.StdEncoding.EncodeToString([]byte(body)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestBuildPRPlanConsolidatedCICutoverForcesFullConsolidatedPlan(t *testing.T) {
	t.Parallel()
	ciYAML := `name: CI
on:
  pull_request:
    types: [opened, synchronize]
jobs:
  pr-plan:
    runs-on: ubuntu-latest
  go-core:
    runs-on: ubuntu-latest
  go-core-complete:
    runs-on: ubuntu-latest
  go-race:
    runs-on: ubuntu-latest
  go-race-complete:
    runs-on: ubuntu-latest
  call-conformance-suite:
    uses: ./.github/workflows/conformance-suite.yml
`
	conformanceYAML := `name: Conformance Suite
on:
  workflow_call: {}
jobs:
  replay:
    runs-on: ubuntu-latest
  determinism:
    runs-on: ubuntu-latest
`
	baseRoutes := func(ciContent, confContent string) map[string]string {
		routes := map[string]string{
			"--json headRefOid":   headSHAFixture,
			"--json baseRefName":  "main",
			"--json changedFiles": "1",
			"/pulls/42/files":     `[[{"filename":".github/workflows/ci.yml"}]]`,
			"contents/.github/workflows/ci.yml?ref=" + testedMergeSHA: ghContentsJSON(t, ciContent),
		}
		if confContent != "" {
			routes["contents/.github/workflows/conformance-suite.yml?ref="+testedMergeSHA] = ghContentsJSON(t, confContent)
		}
		return routes
	}
	reg := &cigates.Registry{
		Gates: []cigates.Gate{
			{ID: "go-build", Blocking: true, Tier: cigates.TierPrePR, Triggers: []string{".github/**"}, CI: cigates.CI{Workflow: "test.yml", Job: "go-core"}},
			{ID: "docs-only", Blocking: false, Tier: cigates.TierPrePR, Triggers: []string{"docs/**"}, CI: cigates.CI{Workflow: "docs.yml", Job: "docs"}},
			{ID: "local-precommit", Blocking: false, Tier: cigates.TierPreCommit, Triggers: []string{".github/**"}},
		},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{
			{Context: "go-core-complete", Workflow: "test.yml", Job: "go-core-complete"},
			{Context: "go-race-complete", Workflow: "test.yml", Job: "go-race-complete"},
		},
	}
	ctx := withTestedInput(context.Background(), testedInput{
		RunID: 101, Attempt: 1, MergeSHA: testedMergeSHA, MergeTree: testedTreeSHA,
		CallerPath: ".github/workflows/ci.yml",
	})

	t.Run("pre_cutover_derives_live_jobs_and_filters_gates", func(t *testing.T) {
		runner := &endpointRunner{routes: baseRoutes(ciYAML, conformanceYAML)}
		defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
		plan, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err != nil {
			t.Fatalf("buildPRPlan for consolidated ci.yml cutover: %v", err)
		}
		if err := validatePRPlan(plan); err != nil {
			t.Fatalf("validatePRPlan failed: %v", err)
		}
		if plan.Mode != "full" {
			t.Fatalf("mode = %q, want full", plan.Mode)
		}
		if !reflect.DeepEqual(plan.Workflows, []string{"ci.yml", "conformance-suite.yml"}) {
			t.Fatalf("workflows = %v, want [ci.yml conformance-suite.yml]", plan.Workflows)
		}
		wantCIJobs := []string{"call-conformance-suite", "go-core", "go-core-complete", "go-race", "go-race-complete", "pr-plan"}
		if !reflect.DeepEqual(plan.Jobs["ci.yml"], wantCIJobs) {
			t.Fatalf("ci.yml jobs = %v, want %v", plan.Jobs["ci.yml"], wantCIJobs)
		}
		wantConfJobs := []string{"determinism", "replay"}
		if !reflect.DeepEqual(plan.Jobs["conformance-suite.yml"], wantConfJobs) {
			t.Fatalf("conformance-suite.yml jobs = %v, want %v", plan.Jobs["conformance-suite.yml"], wantConfJobs)
		}
		if !reflect.DeepEqual(plan.Gates, []string{"go-build"}) {
			t.Fatalf("gates = %v, want [go-build] (unscheduled docs-only and local-precommit must be excluded)", plan.Gates)
		}
	})

	t.Run("post_cutover_default_branch_fails_closed", func(t *testing.T) {
		runner := &endpointRunner{routes: baseRoutes(ciYAML, conformanceYAML)}
		defs := []manifest.PRWorkflowDefinition{{File: "ci.yml", Name: "CI", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
		postReg := &cigates.Registry{
			Gates: []cigates.Gate{{ID: "go-build", Blocking: true, Tier: cigates.TierPrePR, Triggers: []string{".github/**"}, CI: cigates.CI{Workflow: "ci.yml", Job: "go-core"}}},
		}
		_, err := buildPRPlan(ctx, runner, postReg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil || !strings.Contains(err.Error(), "#13729") {
			t.Fatalf("post-cutover bridge must fail closed naming #13729, got: %v", err)
		}
	})

	t.Run("neither_test_nor_ci_in_trusted_defs_fails_closed", func(t *testing.T) {
		runner := &endpointRunner{routes: baseRoutes(ciYAML, conformanceYAML)}
		defs := []manifest.PRWorkflowDefinition{{File: "other.yml", Name: "Other", Synchronize: true, Jobs: []string{"check"}}}
		otherReg := &cigates.Registry{
			Gates: []cigates.Gate{{ID: "other", Blocking: true, Tier: cigates.TierPrePR, Triggers: []string{".github/**"}, CI: cigates.CI{Workflow: "other.yml", Job: "check"}}},
		}
		_, err := buildPRPlan(ctx, runner, otherReg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil || !strings.Contains(err.Error(), "#13729") {
			t.Fatalf("missing test.yml/ci.yml must fail closed naming #13729, got: %v", err)
		}
	})

	t.Run("renamed_required_status_job_fails_closed", func(t *testing.T) {
		driftedCI := strings.Replace(ciYAML, "go-core-complete:", "go-core-completz:", 1)
		runner := &endpointRunner{routes: baseRoutes(driftedCI, conformanceYAML)}
		defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
		_, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil || !strings.Contains(err.Error(), "go-core-complete") {
			t.Fatalf("renamed required status job must fail closed, got: %v", err)
		}
	})

	t.Run("callee_without_workflow_call_fails_closed", func(t *testing.T) {
		badCallee := "name: Conformance Suite\non:\n  push:\njobs:\n  replay:\n    runs-on: ubuntu-latest\n"
		runner := &endpointRunner{routes: baseRoutes(ciYAML, badCallee)}
		defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
		_, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil || !strings.Contains(err.Error(), "workflow_call") {
			t.Fatalf("callee lacking workflow_call must fail closed, got: %v", err)
		}
	})

	t.Run("missing_callee_workflow_fails_closed", func(t *testing.T) {
		runner := &endpointRunner{routes: baseRoutes(ciYAML, "")}
		defs := []manifest.PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-core-complete", "go-race-complete"}}}
		_, err := buildPRPlan(ctx, runner, reg, defs, "eshu-hq/eshu", 42, headSHAFixture)
		if err == nil || !strings.Contains(err.Error(), "conformance-suite.yml") {
			t.Fatalf("missing callee workflow must fail closed, got: %v", err)
		}
	})
}
