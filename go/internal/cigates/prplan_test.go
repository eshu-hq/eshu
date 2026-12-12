// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestPostgresScheduledOwnedPathsSelectAllFullJobs(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	fragment, err := os.ReadFile(filepath.Join(root, "specs/ci-pr-workflows.d/postgres-scheduled-live.yml"))
	if err != nil {
		t.Fatal(err)
	}
	defs, err := ParsePRPlanFragment(fragment)
	if err != nil || len(defs) != 1 {
		t.Fatalf("PostgreSQL fragment: definitions=%d error=%v", len(defs), err)
	}
	workflow, err := os.ReadFile(filepath.Join(root, ".github/workflows/postgres-scheduled-live.yml"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := ValidateCallablePRWorkflow(defs[0], workflow)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		".github/actions/postgres-scheduled-bulk/action.yml",
		".github/actions/postgres-scheduled-readiness/action.yml",
		".github/actions/postgres-scheduled-storage/action.yml",
		"specs/ci-pr-workflows.d/postgres-scheduled-live.yml",
		// #7766: a production-only retirement mark change selects its live proof.
		"go/internal/storage/postgres/repository_retirements.go",
		"go/internal/storage/postgres/repository_retirements_fence_attempt.go",
		"go/internal/storage/postgres/repository_retirement_reads.go",
		// #12107: partition memo live proofs and shared helper select postgres-scheduled-live (scheduled-readiness runs them).
		"go/internal/storage/postgres/ingestion_backfill_partition_memo_argocd_signal_live_test.go",
		"go/internal/storage/postgres/ingestion_backfill_partition_memo_integration_live_test.go",
		"go/internal/storage/postgres/ingestion_backfill_partition_memo_proof_helpers_test.go",
		// #12049: production-only generation retention changes select the live proof.
		"go/internal/storage/postgres/generation_retention_relock.go",
		"go/internal/storage/postgres/retention/statements/targeted_candidate_lock.go",
		"go/internal/storage/postgres/search/index/retention/sql.go",
		// #11937 Part 2: changed_since scope-delete live proof, links writer, and migrations select postgres-scheduled-live.
		"go/internal/storage/postgres/freshness/links/changed_since_11937_live_test.go",
		"go/internal/storage/postgres/freshness/links/link.go",
		"go/internal/storage/postgres/migrations/400_changed_since_scope_delete_cleanup.sql",
		"go/internal/storage/postgres/migrations/401_changed_since_orphan_cleanup.sql",
		// #12268: readiness query SQL, workflow_control_schema_sql, and live proof select postgres-scheduled-live.
		"go/internal/query/readiness_subject_digest_shape_a_live_test.go",
		"go/internal/query/supply/chain/impact/readiness_package_consumption_query.go",
		"go/internal/query/supply/chain/impact/readiness_postgres_query.go",
		"go/internal/query/supply/chain/impact/readiness_postgres_query_source.go",
		"go/internal/query/supply/chain/impact/readiness_postgres_query_source_scantier.go",
		"go/internal/storage/postgres/workflow_control_schema_sql.go",
		// #12313/#12310: dynamic RouteWinners and EOL/supplement query builders, parity live proof, and generic-plan composite index proof select postgres-scheduled-live.
		"go/internal/query/findings_winners_route_live_test.go",
		"go/internal/query/supply/chain/impact/findings.go",
		"go/internal/query/supply/chain/impact/findings_queries.go",
		"go/internal/query/supply/chain/impact/findings_supplement_queries.go",
		"go/internal/query/supply/chain/impact/findings_winners_parity_live_test.go",
		"go/internal/query/supply/chain/impact/jit_off.go",
		// #12314: unscoped/grouped content search fast paths and live PG18 proof select postgres-scheduled-live.
		"go/internal/query/content_reader_search_fastpath_live_test.go",
		"go/internal/query/content_reader_search_page.go",
		"go/internal/query/content_reader_search_snippets.go",
		"go/internal/query/contentread/content_handler.go",
		"go/internal/query/contentread/rank_walk.go",
		"go/internal/query/contentread/search_request.go",
		"go/internal/query/contentread/unscoped_search.go",
		"go/internal/query/querycontract/paged_content_searcher.go",
		"go/internal/query/search/unscoped/extension.go",
		"go/internal/query/search/unscoped/files.go",
		"go/internal/query/search/unscoped/files_fastpath.go",
		"go/internal/query/search/unscoped/shape.go",
		"go/internal/query/search/unscoped/walk.go",
		// #12310: ssmhost fact loader, live partial-index proof, and migrations 458-459 select postgres-scheduled-live.
		"go/internal/storage/postgres/facts/ssmhost/loader.go",
		"go/internal/storage/postgres/facts/ssmhost/loader_live_test.go",
		"go/internal/storage/postgres/facts/ssmhost/sql.go",
		"go/internal/storage/postgres/migrations/458_fact_records_aws_ssm_host_app_name_lookup_idx.sql",
		"go/internal/storage/postgres/migrations/459_fact_records_aws_ssm_host_instance_lookup_idx.sql",
	} {
		t.Run(path, func(t *testing.T) {
			jobs, err := PlanPRWorkflows([]PRWorkflowDefinition{def}, []string{path}, false, "main", "full", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(jobs[def.File], def.Jobs) || len(jobs[def.File]) != 9 {
				t.Fatalf("full PostgreSQL jobs = %v; want all nine %v", jobs[def.File], def.Jobs)
			}
		})
	}
}

func TestPlanPRWorkflowsPreservesSynchronizeFilters(t *testing.T) {
	t.Parallel()
	defs := []PRWorkflowDefinition{
		{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core", "go-race-complete"}},
		{File: "frontend.yml", Name: "Frontend", Synchronize: true, Paths: []string{"apps/**"}, Jobs: []string{"console"}},
		{File: "build.yml", Name: "Docker Build", Synchronize: true, PathsIgnore: []string{"docs/**"}, Jobs: []string{"build"}},
		{File: "discord.yml", Name: "Discord", Synchronize: false, Jobs: []string{"invite"}},
	}
	got, err := PlanPRWorkflows(defs, []string{"docs/guide.md"}, false, "main", "full", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"test.yml": {"go-core", "go-race-complete"}}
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
	defs := []PRWorkflowDefinition{{File: "test.yml", Name: "Build Test", Synchronize: true, Jobs: []string{"go-core"}}}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "smoke", nil); err == nil {
		t.Fatal("smoke without an explicit fast job must not succeed")
	}
	if _, err := PlanPRWorkflows(defs, []string{"go/x.go"}, false, "main", "smoke", map[string][]string{"test.yml": {"unknown"}}); err == nil {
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
	defs := []PRWorkflowDefinition{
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
	reg := &Registry{Gates: []Gate{{CI: CI{Workflow: "test.yml"}}}, NonGateWorkflows: []NonGateWorkflow{{File: "build.yml"}}}
	known := []PRWorkflowDefinition{{File: "test.yml"}, {File: "build.yml"}}
	if HasUnknownPRWorkflowDefinitions(reg, known) {
		t.Fatal("known gate and non-gate workflows were rejected")
	}
	if !HasUnknownPRWorkflowDefinitions(reg, append(known, PRWorkflowDefinition{File: "new.yml"})) {
		t.Fatal("unknown workflow must forbid transfer")
	}
}

func TestSelectPRGateIDsDistinguishesSharedJobCells(t *testing.T) {
	t.Parallel()
	reg := &Registry{Gates: []Gate{
		{ID: "fast", Tier: TierPrePush, Triggers: []string{"go/**"}, CI: CI{Workflow: "static.yml", Job: "verify"}},
		{ID: "heavy", Tier: TierCIHeavy, Triggers: []string{"go/**"}, CI: CI{Workflow: "static.yml", Job: "verify"}},
	}}
	defs := []PRWorkflowDefinition{{File: "static.yml", Name: "Static", Synchronize: true, Jobs: []string{"verify"}}}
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
	def := PRWorkflowDefinition{
		File: "test.yml", Name: "Build Test", Synchronize: true,
		Jobs: []string{"verify", "test-verify", "queue-selection", "go-core-complete", "go-race-complete", "go-race"},
		JobNeeds: map[string][]string{
			"verify":           {"test-verify"},
			"test-verify":      {"queue-selection"},
			"go-core-complete": {"verify", "go-race"},
			"go-race-complete": {"go-race"},
		},
	}
	fast := map[string][]string{"test.yml": {"verify", "go-core-complete", "go-race-complete"}}
	got, err := PlanPRWorkflows([]PRWorkflowDefinition{def}, []string{"go/x.go"}, false, "main", "smoke", fast)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"verify", "test-verify", "queue-selection", "go-core-complete", "go-race-complete"} {
		if !slices.Contains(got["test.yml"], job) {
			t.Fatalf("smoke lost dependency %s: %v", job, got)
		}
	}
	if slices.Contains(got["test.yml"], "go-race") {
		t.Fatalf("heavy aggregate need re-admitted go-race: %v", got)
	}
}

func TestPlanPRWorkflowsMarkdownNegation(t *testing.T) {
	t.Parallel()
	defs := []PRWorkflowDefinition{
		{File: "e2e-tests.yml", Name: "End-to-end Tests", Synchronize: true, Paths: []string{"go/**", "!**/*.md"}, Jobs: []string{"test"}},
	}
	got, err := PlanPRWorkflows(defs, []string{"go/cmd/collector-cicd-run/README.md"}, false, "main", "full", nil)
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
	got, err = PlanPRWorkflows(defs, []string{"go/cmd/collector-cicd-run/main.go"}, false, "main", "full", nil)
	if err != nil || !slices.Equal(got["e2e-tests.yml"], []string{"test"}) {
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
	root := filepath.Join("..", "..", "..")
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
	var defs []PRWorkflowDefinition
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
	entries, err := os.ReadDir(filepath.Join(root, "specs", "ci-pr-workflows.d"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "specs", "ci-pr-workflows.d", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := ParsePRPlanFragment(raw)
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
		def, err := ValidateCallablePRWorkflow(parsed[0], workflowRaw)
		if err != nil {
			t.Fatalf("fragment %s: %v", entry.Name(), err)
		}
		defs = append(defs, def)
	}
	vectors := [][]string{
		{"docs/public/reference/local-testing.md"},
		{"go/internal/parser/rust/README.md"},
		{"sdk/go/factschema/azure/v1/README.md"},
		{"docs/public/reference/local-testing.md", "package.json"},
		{"skill-fragments/operating-standard.md"},
		{"expected/gemini-cli/GEMINI.md"},
		{"docs/mkdocs.yml"},
		{"docs/public/reference/local-testing.md", "go/cmd/ci-gates/main.go"},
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
			if gate.Workflow == "test.yml" {
				if allDocsSetChanged(paths) {
					if _, gated := codeGatedCIJobs[gate.Job]; gated {
						t.Errorf("paths %v: aggregate job test.yml/%s never runs on a docs-only PR",
							paths, gate.Job)
					}
				}
				if !slices.Contains(plan["test.yml"], gate.Job) {
					t.Errorf("paths %v: aggregate job test.yml/%s is not in the test.yml plan — never produced",
						paths, gate.Job)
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
			resolved, err := DornyFilterStepsResolved(root, raw)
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
				r = (code != nil && codeEvery && DornyEveryMatch(code, paths)) ||
					(lockstep != nil && !lockEvery && DornySomeMatch(lockstep, paths))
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
	if !DornyEveryMatch(code, []string{"go/main.go"}) {
		t.Errorf("every: go/main.go should survive the code filter")
	}
	if DornyEveryMatch(code, []string{"secret/guide.md"}) {
		t.Errorf("every: secret/guide.md must not survive the code filter")
	}
	if DornyEveryMatch(code, []string{"go/internal/reducer/README.md"}) {
		t.Errorf("every: a nested README must not survive the code filter")
	}
	if DornyEveryMatch(code, []string{"README.md"}) {
		t.Errorf("every: a root README must not survive the code filter")
	}
	lock := []string{"AGENTS.md", "go/internal/reducer/README.md"}
	if !DornySomeMatch(lock, []string{"go/internal/reducer/README.md"}) {
		t.Errorf("some: a listed lockstep input must select the filter")
	}
	if DornySomeMatch(lock, []string{"docs/guide.md"}) {
		t.Errorf("some: an unlisted path must not select the filter")
	}
}

func TestDocsOnlyPathsSkipHeavyFragments(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	files := []string{"bench.yml", "build.yml", "e2e-tests.yml", "live-backend-tests.yml", "sdk-go.yml"}
	var defs []PRWorkflowDefinition
	for _, file := range files {
		raw, err := os.ReadFile(filepath.Join(root, "specs/ci-pr-workflows.d", file))
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := ParsePRPlanFragment(raw)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("fragment %s: definitions=%d error=%v", file, len(parsed), err)
		}
		defs = append(defs, parsed[0])
	}
	nestedMD := []string{"go/cmd/collector-cicd-run/README.md"}
	got, _ := PlanPRWorkflows(defs, nestedMD, false, "main", "full", nil)
	if len(got) != 0 {
		t.Fatalf("nested markdown must not select heavy workflows: %#v", got)
	}
	docsJSON := []string{"docs/public/reference/code-coverage-shield.json"}
	got, _ = PlanPRWorkflows(defs, docsJSON, false, "main", "full", nil)
	if _, ok := got["build.yml"]; ok {
		t.Fatalf("docs JSON must not select the build workflow: %#v", got)
	}
	for _, probe := range [][]string{
		{"package.json"},
		{"package-lock.json"},
		{"scripts/lib/new-tool-inventory.json"},
		{"docs/public/reference/code-coverage-shield.json"},
	} {
		got, _ := PlanPRWorkflows(defs, probe, false, "main", "full", nil)
		for _, heavy := range []string{"bench.yml", "build.yml", "e2e-tests.yml", "live-backend-tests.yml", "sdk-go.yml"} {
			if _, ok := got[heavy]; ok {
				t.Fatalf("scoped JSON %v must not select heavy workflow %s: %#v", probe, heavy, got)
			}
		}
	}
	pinned := []string{"specs/ci-images.v1.json"}
	got, err := PlanPRWorkflows(defs, pinned, false, "main", "full", nil)
	if err != nil || slices.Contains(got["e2e-tests.yml"], "test") == false {
		t.Fatalf("an explicitly pinned image JSON must still select e2e: %#v, %v", got, err)
	}
	if _, ok := got["build.yml"]; ok {
		t.Fatalf("build.yml compiles Go binaries without container images and must skip specs/ci-images.v1.json: %#v", got)
	}
	weights := []string{"specs/live-postgres-readiness-weights.v2.json"}
	got, _ = PlanPRWorkflows(defs, weights, false, "main", "full", nil)
	if _, ok := got["build.yml"]; ok {
		t.Fatalf("readiness weights JSON must not select build.yml: %#v", got)
	}
	goJSON := []string{"go/cmd/collector-cicd-run/config.json"}
	got, err = PlanPRWorkflows(defs, goJSON, false, "main", "full", nil)
	if err != nil || len(got["e2e-tests.yml"]) == 0 {
		t.Fatalf("go-tree JSON stays code and must still select e2e: %#v, %v", got, err)
	}
	control := []string{"go/cmd/collector-cicd-run/main.go"}
	got, err = PlanPRWorkflows(defs, control, false, "main", "full", nil)
	if err != nil || len(got) == 0 {
		t.Fatalf("go source must still select heavy workflows: %#v, %v", got, err)
	}
}
