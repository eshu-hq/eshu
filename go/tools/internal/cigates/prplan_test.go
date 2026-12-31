// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"
)

func TestPostgresScheduledOwnedPathsSelectAllFullJobs(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	fragment, err := os.ReadFile(filepath.Join(root, "specs/ci/pr-workflows.d/postgres-and-concurrency.yml"))
	if err != nil {
		t.Fatal(err)
	}
	defs, err := manifest.ParsePRPlanFragment(fragment)
	if err != nil || len(defs) != 1 {
		t.Fatalf("PostgreSQL fragment: definitions=%d error=%v", len(defs), err)
	}
	workflow, err := os.ReadFile(filepath.Join(root, ".github/workflows/postgres-and-concurrency.yml"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := manifest.ValidateCallablePRWorkflow(defs[0], workflow)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		".github/actions/postgres-scheduled-bulk/action.yml",
		".github/actions/postgres-scheduled-readiness/action.yml",
		".github/actions/postgres-scheduled-storage/action.yml",
		"specs/ci/pr-workflows.d/postgres-and-concurrency.yml",
		// #7766: a production-only retirement mark change selects its live proof.
		"go/internal/storage/postgres/retirement/store/records.go",
		"go/internal/storage/postgres/retirement/store/fence_attempt.go",
		"go/internal/storage/postgres/retirement/store/reads.go",
		// #12107: partition memo live proofs and shared helper select postgres-scheduled-live (scheduled-readiness runs them).
		"go/internal/storage/postgres/ingestion/backfill_partition_memo_argocd_signal_live_test.go",
		"go/internal/storage/postgres/ingestion/backfill_partition_memo_integration_live_test.go",
		"go/internal/storage/postgres/ingestion/backfill_partition_memo_proof_helpers_test.go",
		// #12049: production-only generation retention changes select the live proof.
		"go/internal/storage/postgres/retention/generation/relock.go",
		"go/internal/storage/postgres/retention/statements/targeted_candidate_lock.go",
		"go/internal/storage/postgres/search/index/retention/sql.go",
		// #11937 Part 2: changed_since scope-delete live proof, links writer, and migrations select postgres-scheduled-live.
		"go/internal/storage/postgres/freshness/links/changed_since_11937_live_test.go",
		"go/internal/storage/postgres/freshness/links/link.go",
		"go/internal/storage/postgres/migrations/400_changed_since_scope_delete_cleanup.sql",
		"go/internal/storage/postgres/migrations/401_changed_since_orphan_cleanup.sql",
		"go/internal/storage/postgres/workflow/control/schema_sql.go",
		// #12310: ssmhost fact loader, live partial-index proof, and migrations 458-459 select postgres-scheduled-live.
		"go/internal/storage/postgres/facts/ssmhost/loader.go",
		"go/internal/storage/postgres/facts/ssmhost/loader_live_test.go",
		"go/internal/storage/postgres/facts/ssmhost/sql.go",
		"go/internal/storage/postgres/migrations/458_fact_records_aws_ssm_host_app_name_lookup_idx.sql",
		"go/internal/storage/postgres/migrations/459_fact_records_aws_ssm_host_instance_lookup_idx.sql",
	} {
		t.Run(path, func(t *testing.T) {
			jobs, err := PlanPRWorkflows([]manifest.PRWorkflowDefinition{def}, []string{path}, false, "main", "full", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(jobs[def.File], def.Jobs) {
				t.Fatalf("full PostgreSQL jobs = %v; want all %v", jobs[def.File], def.Jobs)
			}
		})
	}
}

func TestPlanPRWorkflowsPreservesSynchronizeFilters(t *testing.T) {
	t.Parallel()
	defs := []manifest.PRWorkflowDefinition{
		{File: "ci.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-race-complete"}},
		{File: "frontend.yml", Name: "Frontend", Synchronize: true, Paths: []string{"apps/**"}, Jobs: []string{"console"}},
		{File: "build.yml", Name: "Docker Build", Synchronize: true, PathsIgnore: []string{"docs/**"}, Jobs: []string{"build"}},
		{File: "discord.yml", Name: "Discord", Synchronize: false, Jobs: []string{"invite"}},
	}
	got, err := PlanPRWorkflows(defs, []string{"docs/guide.md"}, false, "main", "full", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"ci.yml": {"go-core", "go-race-complete"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("jobs = %#v; want %#v", got, want)
	}
	got, err = PlanPRWorkflows(defs, []string{"apps/console/src/x.ts"}, false, "main", "full", nil)
	if err != nil || len(got) != 3 {
		t.Fatalf("mixed path selection = %#v, %v; want 3 workflows", got, err)
	}
}

func TestPlanPRWorkflowsRejectsEmptyOrUnknownSmoke(t *testing.T) {
	t.Parallel()
	defs := []manifest.PRWorkflowDefinition{{File: "ci.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core"}}}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "smoke", nil); err == nil {
		t.Fatal("smoke without an explicit fast job must not succeed")
	}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "smoke", map[string][]string{"ci.yml": {"unknown"}}); err == nil {
		t.Fatal("unknown fast job must not pass")
	}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "smoke", map[string][]string{"missing.yml": {"go-core"}}); err == nil {
		t.Fatal("unknown smoke workflow must not be omitted")
	}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "reuse", nil); err != nil {
		t.Fatalf("a separately proven reuse may select zero jobs: %v", err)
	}
}

func TestParsePRWorkflowDefinitionEventTypes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		raw      string
		wantSync bool
	}{
		{"default", "name: Default\non:\n  pull_request:\njobs:\n  test:\n    runs-on: ubuntu-latest\n", true},
		{"opened", "name: Opened\non:\n  pull_request:\n    types: [opened]\njobs:\n  invite:\n    runs-on: ubuntu-latest\n", false},
		{"sync", "name: Sync\non:\n  pull_request:\n    types: [opened, synchronize]\njobs:\n  test:\n    runs-on: ubuntu-latest\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, included, err := ParsePRWorkflowDefinition(tc.name+".yml", []byte(tc.raw))
			if err != nil || !included || got.Synchronize != tc.wantSync {
				t.Fatalf("definition = %#v, included=%v, err=%v", got, included, err)
			}
		})
	}
}

func TestPlanPRWorkflowsHonorsBaseBranch(t *testing.T) {
	t.Parallel()
	defs := []manifest.PRWorkflowDefinition{
		{File: "main.yml", Name: "Main", Synchronize: true, Branches: []string{"main"}, Jobs: []string{"test"}},
		{File: "release.yml", Name: "Release", Synchronize: true, BranchesIgnore: []string{"main"}, Jobs: []string{"test"}},
	}
	got, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "full", nil)
	if err != nil || len(got) != 1 || len(got["main.yml"]) != 1 {
		t.Fatalf("main plan = %#v, err=%v", got, err)
	}
	got, err = PlanPRWorkflows(defs, []string{"go/x.go"}, false, "release/v1", "full", nil)
	if err != nil || len(got) != 1 || len(got["release.yml"]) != 1 {
		t.Fatalf("release plan = %#v, err=%v", got, err)
	}
}

func TestUnknownPRWorkflowDefinitionsForbidTransfer(t *testing.T) {
	t.Parallel()
	reg := &Registry{Gates: []Gate{{CI: CI{Workflow: "ci.yml"}}}, NonGateWorkflows: []NonGateWorkflow{{File: "build.yml"}}}
	known := []manifest.PRWorkflowDefinition{{File: "ci.yml"}, {File: "build.yml"}}
	if HasUnknownPRWorkflowDefinitions(reg, known) {
		t.Fatal("known gate and non-gate workflows were rejected")
	}
	if !HasUnknownPRWorkflowDefinitions(reg, append(known, manifest.PRWorkflowDefinition{File: "new.yml"})) {
		t.Fatal("unknown workflow must forbid transfer")
	}
}

func TestSelectPRGateIDsDistinguishesSharedJobCells(t *testing.T) {
	t.Parallel()
	reg := &Registry{Gates: []Gate{
		{ID: "fast", Tier: TierPrePush, Triggers: []string{"go/**"}, CI: CI{Workflow: "static.yml", Job: "verify"}},
		{ID: "heavy", Tier: TierCIHeavy, Triggers: []string{"go/**"}, CI: CI{Workflow: "static.yml", Job: "verify"}},
	}}
	defs := []manifest.PRWorkflowDefinition{{File: "static.yml", Name: "Static", Synchronize: true, Jobs: []string{"verify"}}}
	jobs := map[string][]string{"static.yml": {"verify"}}
	full, err := SelectPRGateIDs(reg, defs, []string{"go/a.go"}, false, "full", jobs)
	if err != nil || !reflect.DeepEqual(full, []string{"fast", "heavy"}) {
		t.Fatalf("full gates = %v, err=%v", full, err)
	}
	smoke, err := SelectPRGateIDs(reg, defs, []string{"go/a.go"}, false, "smoke", jobs)
	if err != nil || !reflect.DeepEqual(smoke, []string{"fast"}) {
		t.Fatalf("smoke gates = %v, err=%v", smoke, err)
	}
	reuse, err := SelectPRGateIDs(reg, defs, []string{"go/a.go"}, false, "reuse", map[string][]string{})
	if err != nil || reuse == nil || len(reuse) != 0 {
		t.Fatalf("reuse gates = %v, err=%v", reuse, err)
	}
}

func TestPlanPRWorkflowsSmokeClosesFastNeedsWithoutHeavyAggregateNeeds(t *testing.T) {
	t.Parallel()
	def := manifest.PRWorkflowDefinition{
		File: "ci.yml", Name: "Build Test", Synchronize: true,
		Jobs: []string{"verify", "test-verify", "queue-selection", "go-core-complete", "go-race-complete", "go-race"},
		JobNeeds: map[string][]string{
			"verify":           {"test-verify"},
			"test-verify":      {"queue-selection"},
			"go-core-complete": {"verify", "go-race"},
			"go-race-complete": {"go-race"},
		},
	}
	fast := map[string][]string{"ci.yml": {"verify", "go-core-complete", "go-race-complete"}}
	got, err := PlanPRWorkflows([]manifest.PRWorkflowDefinition{def}, []string{"go/x.go"}, false, "main", "smoke", fast)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"verify", "test-verify", "queue-selection", "go-core-complete", "go-race-complete"} {
		if !slices.Contains(got["ci.yml"], job) {
			t.Fatalf("smoke lost dependency %s: %v", job, got)
		}
	}
	if slices.Contains(got["ci.yml"], "go-race") {
		t.Fatalf("heavy aggregate need re-admitted go-race: %v", got)
	}
}

func TestPlanPRWorkflowsMarkdownNegation(t *testing.T) {
	t.Parallel()
	defs := []manifest.PRWorkflowDefinition{
		{File: "e2e-integration.yml", Name: "End-to-end Tests", Synchronize: true, Paths: []string{"go/**", "!**/*.md"}, Jobs: []string{"test"}},
	}
	got, err := PlanPRWorkflows(defs, []string{"go/cmd/collector-git/README.md"}, false, "main", "full", nil)
	if err != nil {
		// A docs-only PR that selects nothing is a valid empty plan only in
		// reuse mode; in full mode the planner errors, which still proves the
		// heavy workflow was not selected for nested markdown.
		if len(got) != 0 {
			t.Fatalf("nested markdown selected heavy jobs: %#v", got)
		}
		return
	}
	if len(got) != 0 {
		t.Fatalf("nested markdown selected heavy jobs: %#v", got)
	}
	got, err = PlanPRWorkflows(defs, []string{"go/cmd/collector-git/main.go"}, false, "main", "full", nil)
	if err != nil || !slices.Equal(got["e2e-integration.yml"], []string{"test"}) {
		t.Fatalf("go source must still select the heavy workflow: %#v, %v", got, err)
	}
}

// TestDocsOnlyAggregateIsPlannable proves the docs-only carve-out never
// strands required-gates-complete: every aggregate-selected blocking gate
// must be producible on the PR — its workflow planned with the gate in the
// plan set, and, for test.yml lanes, its job actually running (not
// code-gated). A vector that selects a gate no job produces would wait out
// the await timeout instead of merging.
func TestDocsOnlyAggregateIsPlannable(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	reg, err := Load(filepath.Join(root, "specs", "ci-gates.v1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// Mirror trustedPRWorkflowDefinitions: direct pull_request workflows plus
	// validated callable fragments, so the plan under test is the production
	// plan rather than a fragment-only subset.
	workflowPaths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var defs []manifest.PRWorkflowDefinition
	seen := make(map[string]bool)
	for _, path := range workflowPaths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		def, include, err := ParsePRWorkflowDefinition(filepath.Base(path), raw)
		if err != nil {
			t.Fatal(err)
		}
		if include {
			defs = append(defs, def)
			seen[def.File] = true
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "specs", "ci", "pr-workflows.d"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "specs", "ci", "pr-workflows.d", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := manifest.ParsePRPlanFragment(raw)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("fragment %s: definitions=%d error=%v", entry.Name(), len(parsed), err)
		}
		if seen[parsed[0].File] {
			t.Fatalf("duplicate PR workflow %s", parsed[0].File)
		}
		seen[parsed[0].File] = true
		workflowRaw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", parsed[0].File))
		if err != nil {
			t.Fatal(err)
		}
		def, err := manifest.ValidateCallablePRWorkflow(parsed[0], workflowRaw)
		if err != nil {
			t.Fatalf("fragment %s: %v", entry.Name(), err)
		}
		defs = append(defs, def)
	}
	vectors := [][]string{
		{"docs/public/reference/local-testing.md"},
		{"go/internal/parser/rust/README.md"},
		{"docs/public/reference/local-testing.md", "package.json"},
		{"docs/mkdocs.yml"},
		{"docs/public/reference/local-testing.md", "go/tools/internal/devcmd/ci-gates/main.go"},
	}
	// Every lockstep test input must keep its lanes plannable and
	// runnable: the manifest is the carve-out's code-equivalence list,
	// so each entry gets the same aggregate proof as a code path.
	for _, entry := range dsManifest(t, root) {
		vectors = append(vectors, []string{entry})
	}
	for _, paths := range vectors {
		required, err := reg.RequiredGates(paths)
		if err != nil {
			t.Fatalf("RequiredGates(%v): %v", paths, err)
		}
		plan, err := PlanPRWorkflows(defs, paths, false, "main", "full", nil)
		if err != nil {
			t.Fatalf("PlanPRWorkflows(%v): %v", paths, err)
		}
		planned, err := SelectPRGateIDs(reg, defs, paths, false, "full", plan)
		if err != nil {
			t.Fatalf("SelectPRGateIDs(%v): %v", paths, err)
		}
		inPlan := make(map[string]struct{}, len(planned))
		for _, id := range planned {
			inPlan[id] = struct{}{}
		}
		for _, gate := range required {
			for _, id := range gate.GateIDs {
				if _, ok := inPlan[id]; !ok {
					t.Errorf("paths %v: aggregate gate %q (job %s/%s) has no producing plan entry — strands the await",
						paths, id, gate.Workflow, gate.Job)
				}
			}
			if gate.Workflow == "ci.yml" {
				if dorny.AllDocsSetChanged(paths) {
					if _, gated := dorny.CodeGatedCIJobs[gate.Job]; gated {
						t.Errorf("paths %v: aggregate job ci.yml/%s never runs on a docs-only PR",
							paths, gate.Job)
					}
				}
				jobKey := gate.Job
				for _, def := range defs {
					if def.File == "ci.yml" {
						for k, display := range def.JobNames {
							if display == gate.Job {
								jobKey = k
								break
							}
						}
					}
				}
				if !slices.Contains(plan["ci.yml"], jobKey) {
					t.Errorf("paths %v: aggregate job ci.yml/%s (key %s) is not in the ci.yml plan — never produced",
						paths, gate.Job, jobKey)
				}
			} else if _, ok := plan[gate.Workflow]; !ok {
				t.Errorf("paths %v: aggregate workflow %s is not planned — call never runs",
					paths, gate.Workflow)
			}
		}
		// Runnability: a required code-gated job must actually run at CI
		// runtime, not merely be planned. The registry selects the job;
		// the dorny `code` or `lockstep` filter must then select the
		// changed paths, or the job is skipped and the aggregate await
		// fails red on a selected-but-skipped gate. Jobs the aggregate
		// does not require are out of scope: skipping them strands nothing.
		gatedCache := map[string]map[string]string{}
		gatedFor := func(workflow string) map[string]string {
			if g, ok := gatedCache[workflow]; ok {
				return g
			}
			g := workflowCodeGatedJobs(t, workflow)
			gatedCache[workflow] = g
			return g
		}
		dornyRuns := map[string]bool{}
		runsFor := func(workflow string) bool {
			if r, ok := dornyRuns[workflow]; ok {
				return r
			}
			r := true
			raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", workflow))
			if err != nil {
				t.Fatal(err)
			}
			var code, lockstep []string
			codeEvery := true
			lockEvery := false
			// Steps resolve through the shared leaf filter files (#10980):
			// an unresolvable reference fails this test rather than reading
			// the workflow as unfiltered.
			resolved, err := dorny.DornyFilterStepsResolved(root, raw)
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range resolved {
				if pats, ok := step.Filters["code"]; ok && code == nil {
					code, codeEvery = pats, step.Every
				}
				if pats, ok := step.Filters["lockstep"]; ok && lockstep == nil {
					lockstep, lockEvery = pats, step.Every
				}
			}
			if code != nil || lockstep != nil {
				r = (code != nil && codeEvery && dorny.DornyEveryMatch(code, paths)) ||
					(lockstep != nil && !lockEvery && dorny.DornySomeMatch(lockstep, paths))
			}
			dornyRuns[workflow] = r
			return r
		}
		for _, gate := range required {
			if _, ok := gatedFor(gate.Workflow)[gate.Job]; !ok {
				continue
			}
			if !runsFor(gate.Workflow) {
				t.Errorf("paths %v: aggregate gate %q (job %s/%s) is code-gated but both dorny filters skip the paths — selected but never run",
					paths, gate.GateIDs, gate.Workflow, gate.Job)
			}
		}
	}
}

// TestDornyRunnabilityModelsBothQuantifiers pins the two dorny
// evaluations the runnability arm relies on: `every` needs all patterns
// to hold per path, `some` needs one pattern on one path.
func TestDornyRunnabilityModelsBothQuantifiers(t *testing.T) {
	t.Parallel()
	code := []string{"**", "!secret/**", "!*.md", "!**/*.md"}
	if !dorny.DornyEveryMatch(code, []string{"go/main.go"}) {
		t.Errorf("every: go/main.go should survive the code filter")
	}
	if dorny.DornyEveryMatch(code, []string{"secret/guide.md"}) {
		t.Errorf("every: secret/guide.md must not survive the code filter")
	}
	if dorny.DornyEveryMatch(code, []string{"go/internal/reducer/README.md"}) {
		t.Errorf("every: a nested README must not survive the code filter")
	}
	if dorny.DornyEveryMatch(code, []string{"README.md"}) {
		t.Errorf("every: a root README must not survive the code filter")
	}
	lock := []string{"AGENTS.md", "go/internal/reducer/README.md"}
	if !dorny.DornySomeMatch(lock, []string{"go/internal/reducer/README.md"}) {
		t.Errorf("some: a listed lockstep input must select the filter")
	}
	if dorny.DornySomeMatch(lock, []string{"docs/guide.md"}) {
		t.Errorf("some: an unlisted path must not select the filter")
	}
}

func TestDocsOnlyPathsSkipHeavyFragments(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	files := []string{"benchmarks.yml", "conformance-suite.yml", "e2e-integration.yml", "postgres-and-concurrency.yml"}
	var defs []manifest.PRWorkflowDefinition
	for _, file := range files {
		raw, err := os.ReadFile(filepath.Join(root, "specs/ci/pr-workflows.d", file))
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := manifest.ParsePRPlanFragment(raw)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("fragment %s: definitions=%d error=%v", file, len(parsed), err)
		}
		defs = append(defs, parsed[0])
	}
	nestedMD := []string{"go/cmd/collector-git/README.md"}
	got, _ := PlanPRWorkflows(defs, nestedMD, false, "main", "full", nil)
	if len(got) != 0 {
		t.Fatalf("nested markdown must not select heavy workflows: %#v", got)
	}
	docsJSON := []string{"docs/public/reference/code-coverage-shield.json"}
	got, _ = PlanPRWorkflows(defs, docsJSON, false, "main", "full", nil)
	if _, ok := got["conformance-suite.yml"]; ok {
		t.Fatalf("docs JSON must not select the conformance workflow: %#v", got)
	}
	for _, probe := range [][]string{
		{"package.json"},
		{"package-lock.json"},
		{"scripts/lib/new-tool-inventory.json"},
		{"docs/public/reference/code-coverage-shield.json"},
	} {
		got, _ := PlanPRWorkflows(defs, probe, false, "main", "full", nil)
		for _, heavy := range []string{"benchmarks.yml", "conformance-suite.yml", "e2e-integration.yml", "postgres-and-concurrency.yml"} {
			if _, ok := got[heavy]; ok {
				t.Fatalf("scoped JSON %v must not select heavy workflow %s: %#v", probe, heavy, got)
			}
		}
	}
	pinned := []string{"specs/ci/images.v1.json"}
	got, err := PlanPRWorkflows(defs, pinned, false, "main", "full", nil)
	if err != nil || !slices.Contains(got["e2e-integration.yml"], "e2e-neo4j") {
		t.Fatalf("an explicitly pinned image JSON must still select e2e: %#v, %v", got, err)
	}
	if _, ok := got["build.yml"]; ok {
		t.Fatalf("build.yml compiles Go binaries without container images and must skip specs/ci/images.v1.json: %#v", got)
	}
	weights := []string{"specs/generated/live-postgres-readiness-weights.v2.json"}
	got, _ = PlanPRWorkflows(defs, weights, false, "main", "full", nil)
	if _, ok := got["build.yml"]; ok {
		t.Fatalf("readiness weights JSON must not select build.yml: %#v", got)
	}
	goJSON := []string{"go/cmd/collector-git/config.json"}
	got, err = PlanPRWorkflows(defs, goJSON, false, "main", "full", nil)
	if err != nil || len(got["e2e-integration.yml"]) == 0 {
		t.Fatalf("go-tree JSON stays code and must still select e2e: %#v, %v", got, err)
	}
	control := []string{"go/cmd/collector-git/main.go"}
	got, err = PlanPRWorkflows(defs, control, false, "main", "full", nil)
	if err != nil || len(got) == 0 {
		t.Fatalf("go source must still select heavy workflows: %#v, %v", got, err)
	}
}
