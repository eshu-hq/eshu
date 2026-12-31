// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/prplan/manifest"
	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// prPlan is the versioned, fail-closed interface consumed by the central PR
// scheduler. An empty jobs map is valid only for a proven reuse.
type prPlan struct {
	SchemaVersion int                 `json:"schema_version"`
	Mode          string              `json:"mode"`
	HeadSHA       string              `json:"head_sha"`
	SourceSHA     string              `json:"source_sha,omitempty"`
	SourceFullSHA string              `json:"source_full_sha,omitempty"`
	Tree          string              `json:"tree,omitempty"`
	TargetRunID   int64               `json:"target_run_id"`
	TargetAttempt int                 `json:"target_run_attempt"`
	MergeSHA      string              `json:"merge_sha"`
	MergeTree     string              `json:"merge_tree"`
	Workflows     []string            `json:"workflows"`
	Jobs          map[string][]string `json:"jobs"`
	Gates         []string            `json:"gates"`
	Reason        string              `json:"reason"`
}

func runPRPlan(args []string) error {
	fs := flag.NewFlagSet("pr-plan", flag.ContinueOnError)
	registry := fs.String("registry", "", "trusted default-branch registry")
	repoRoot := fs.String("repo-root", "", "trusted default-branch checkout")
	repo := fs.String("repo", "", "GitHub owner/name")
	pr := fs.Int("pr", 0, "pull request number")
	headSHA := fs.String("head-sha", "", "exact PR head SHA")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if *registry == "" || *repoRoot == "" || !validRepoName(*repo) || *pr <= 0 || !commitSHAPattern.MatchString(*headSHA) {
		return fmt.Errorf("--registry, --repo-root, --repo owner/name, --pr, and --head-sha are required")
	}
	root, err := resolveRepoRoot(*repoRoot)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	registryPath, err := filepath.Abs(*registry)
	if err != nil {
		return err
	}
	if filepath.Clean(registryPath) != filepath.Join(root, "specs", "ci-gates.v1.yaml") {
		return fmt.Errorf("--registry must be specs/ci-gates.v1.yaml in --repo-root trusted checkout")
	}
	reg, err := cigates.Load(registryPath)
	if err != nil {
		return fmt.Errorf("load trusted registry: %w", err)
	}
	if errs := reg.ValidateRequiredStatusChecks(); len(errs) > 0 {
		return fmt.Errorf("invalid trusted registry: %v", errs)
	}
	defs, err := trustedPRWorkflowDefinitions(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runID, attempt, err := nativeRunAttempt()
	if err != nil {
		return err
	}
	input, err := readTestedInput(ctx, execGHRunner{}, *repo, *pr, *headSHA, runID, attempt)
	if err != nil {
		return fmt.Errorf("bind PR plan to caller: %w", err)
	}
	ctx = withTestedInput(ctx, input)
	plan, err := buildPRPlan(ctx, execGHRunner{}, reg, defs, *repo, *pr, *headSHA)
	if err != nil {
		return err
	}
	if err := validatePRPlan(plan); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}

func trustedPRWorkflowDefinitions(root string) ([]manifest.PRWorkflowDefinition, error) {
	paths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		return nil, err
	}
	yamlPaths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yaml"))
	if err != nil {
		return nil, err
	}
	paths = append(paths, yamlPaths...)
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, fmt.Errorf("trusted checkout has no workflow definitions")
	}
	var defs []manifest.PRWorkflowDefinition
	for _, path := range paths {
		raw, err := os.ReadFile(path) // #nosec G304 -- only paths enumerated under the trusted checkout
		if err != nil {
			return nil, err
		}
		def, include, err := cigates.ParsePRWorkflowDefinition(filepath.Base(path), raw)
		if err != nil {
			return nil, err
		}
		if include {
			defs = append(defs, def)
		}
	}
	seen := make(map[string]bool, len(defs))
	for _, def := range defs {
		seen[def.File] = true
	}
	callable, _, err := trustedCallablePRWorkflowDefinitions(root, seen)
	if err != nil {
		return nil, err
	}
	defs = append(defs, callable...)
	if len(defs) == 0 {
		return nil, fmt.Errorf("trusted checkout has no PR workflow definition")
	}
	files := make([]string, 0, len(defs))
	for _, def := range defs {
		files = append(files, def.File)
	}
	if err := manifest.ValidatePRWorkflowCallerStems(files); err != nil {
		return nil, err
	}
	return defs, nil
}

func trustedCallablePRWorkflowDefinitions(root string, seen map[string]bool) ([]manifest.PRWorkflowDefinition, bool, error) {
	dir := filepath.Join(root, "specs", "ci", "pr-workflows.d")
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat PR plan fragments: %w", err)
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("PR plan fragments path is not a directory")
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, false, err
	}
	ymlPaths, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil {
		return nil, false, err
	}
	paths = append(paths, ymlPaths...)
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, true, fmt.Errorf("PR plan fragment directory is empty")
	}
	var defs []manifest.PRWorkflowDefinition
	for _, path := range paths {
		raw, err := os.ReadFile(path) // #nosec G304 -- trusted fragment path from a confined glob
		if err != nil {
			return nil, true, err
		}
		rows, err := manifest.ParsePRPlanFragment(raw)
		if err != nil {
			return nil, true, fmt.Errorf("fragment %s: %w", filepath.Base(path), err)
		}
		for _, row := range rows {
			if seen[row.File] {
				return nil, true, fmt.Errorf("duplicate direct/callable PR workflow %s", row.File)
			}
			seen[row.File] = true
			workflowPath := filepath.Join(root, ".github", "workflows", row.File)
			workflowRaw, err := os.ReadFile(workflowPath) // #nosec G304 -- fragment filename is basename-validated
			if err != nil {
				return nil, true, fmt.Errorf("read callable %s: %w", row.File, err)
			}
			def, err := manifest.ValidateCallablePRWorkflow(row, workflowRaw)
			if err != nil {
				return nil, true, err
			}
			defs = append(defs, def)
		}
	}
	return defs, true, nil
}

func buildPRPlan(ctx context.Context, runner ghRunner, reg *cigates.Registry, defs []manifest.PRWorkflowDefinition, repo string, pr int, headSHA string) (prPlan, error) {
	target, bound := currentTestedInput(ctx)
	if !bound {
		return prPlan{}, fmt.Errorf("PR plan has no exact tested caller input")
	}
	if err := verifyPRHead(ctx, runner, repo, pr, headSHA); err != nil {
		return prPlan{}, err
	}
	baseRef, err := readPRBaseRef(ctx, runner, repo, pr)
	if err != nil {
		return prPlan{}, err
	}
	paths, truncated, err := changedPathsForPR(ctx, runner, repo, pr)
	if err != nil {
		return prPlan{}, err
	}
	var required []cigates.RequiredGate
	if truncated {
		required, err = reg.AllBlockingGates()
	} else {
		required, err = reg.RequiredGates(paths)
	}
	if err != nil {
		return prPlan{}, err
	}
	known := make(map[string]bool, len(defs))
	for _, def := range defs {
		known[def.File] = true
	}
	for _, gate := range required {
		if !known[gate.Workflow] {
			return prPlan{}, fmt.Errorf("selected blocking workflow %s lacks a trusted direct trigger or callable fragment", gate.Workflow)
		}
	}
	plan := prPlan{SchemaVersion: 2, Mode: "full", HeadSHA: headSHA, TargetRunID: target.RunID, TargetAttempt: target.Attempt, MergeSHA: target.MergeSHA, MergeTree: target.MergeTree, Reason: "full applicable synchronize selection"}
	// A PR that edits gate definitions cannot transfer a prior verdict. The
	// default-branch publisher keeps judging with trusted definitions until
	// the changed definitions land, so this path must be a full execution.
	definitionsChanged := !transferPRPathsSafe(paths, truncated) || cigates.HasUnknownPRWorkflowDefinitions(reg, defs)
	if !definitionsChanged {
		reuse, probeErr := probeReuseForAwait(ctx, runner, reg, repo, pr, headSHA)
		if probeErr == nil && reuse.Reuse {
			plan.Mode, plan.SourceSHA, plan.SourceFullSHA, plan.Tree, plan.Reason = "reuse", reuse.SourceSHA, reuse.FullRootSHA, reuse.Tree, reuse.Reason
		} else {
			smoke, smokeErr := probeSmokeForAwait(ctx, runner, reg, repo, pr, headSHA, paths, truncated)
			if smokeErr == nil && smoke.Applied {
				plan.Mode, plan.SourceSHA, plan.SourceFullSHA, plan.Tree, plan.Reason = "smoke", smoke.SourceSHA, smoke.FullRootSHA, smoke.Tree, "full-backed clean rebase; explicit fast jobs only"
			}
		}
	} else {
		plan.Reason = "gate definition changed or changed-file listing truncated; full selection required"
	}
	var fast map[string][]string
	if plan.Mode == "smoke" {
		fast, err = smokeJobIDs(reg, defs, paths)
		if err != nil {
			plan.Mode, plan.SourceSHA, plan.SourceFullSHA, plan.Tree, plan.Reason = "full", "", "", "", "smoke job ownership unresolved; full selection required: "+err.Error()
		}
	}
	plan.Jobs, err = cigates.PlanPRWorkflows(defs, paths, truncated, baseRef, plan.Mode, fast)
	if err != nil && plan.Mode == "smoke" {
		plan.Mode, plan.SourceSHA, plan.SourceFullSHA, plan.Tree, plan.Reason = "full", "", "", "", "smoke selection incomplete; full selection required: "+err.Error()
		plan.Jobs, err = cigates.PlanPRWorkflows(defs, paths, truncated, baseRef, "full", nil)
	}
	if err != nil {
		return prPlan{}, err
	}
	plan.Gates, err = cigates.SelectPRGateIDs(reg, defs, paths, truncated, plan.Mode, plan.Jobs)
	if err != nil && plan.Mode == "smoke" {
		plan.Mode, plan.SourceSHA, plan.SourceFullSHA, plan.Tree, plan.Reason = "full", "", "", "", "smoke gate-cell ownership unresolved; full selection required: "+err.Error()
		plan.Jobs, err = cigates.PlanPRWorkflows(defs, paths, truncated, baseRef, "full", nil)
		if err != nil {
			return prPlan{}, err
		}
		plan.Gates, err = cigates.SelectPRGateIDs(reg, defs, paths, truncated, "full", plan.Jobs)
	}
	if err != nil {
		return prPlan{}, err
	}
	if target.CallerPath == ".github/workflows/ci.yml" {
		hasTest, hasCI := false, false
		for _, def := range defs {
			if def.File == "test.yml" {
				hasTest = true
			}
			if def.File == "ci.yml" {
				hasCI = true
			}
		}
		if !hasTest || hasCI {
			return prPlan{}, fmt.Errorf("consolidated ci.yml cutover bridge requires pre-cutover default branch (test.yml present, ci.yml absent; got test.yml=%v ci.yml=%v); remove bridge after #13729", hasTest, hasCI)
		}
		trustedFullJobs, err := cigates.PlanPRWorkflows(defs, paths, truncated, baseRef, "full", nil)
		if err != nil {
			return prPlan{}, err
		}
		selectedGates, err := cigates.SelectPRGateIDs(reg, defs, paths, truncated, "full", trustedFullJobs)
		if err != nil {
			return prPlan{}, err
		}
		cutoverJobs, err := loadConsolidatedCutoverJobs(ctx, runner, reg, repo, target.MergeSHA)
		if err != nil {
			return prPlan{}, err
		}
		plan.Mode = "full"
		plan.SourceSHA, plan.SourceFullSHA, plan.Tree = "", "", ""
		plan.Reason = "consolidated ci.yml workflow cutover; full selection required"
		plan.Jobs = cutoverJobs
		plan.Gates = selectedGates
	}
	plan.Workflows = make([]string, 0, len(plan.Jobs))
	for workflow := range plan.Jobs {
		plan.Workflows = append(plan.Workflows, workflow)
	}
	sort.Strings(plan.Workflows)
	if err := verifyPRHead(ctx, runner, repo, pr, headSHA); err != nil {
		return prPlan{}, err
	}
	currentBase, err := readPRBaseRef(ctx, runner, repo, pr)
	if err != nil {
		return prPlan{}, fmt.Errorf("re-verify PR base during planning: %w", err)
	}
	if currentBase != baseRef {
		return prPlan{}, fmt.Errorf("PR base changed during planning: %s -> %s", baseRef, currentBase)
	}
	return plan, nil
}

func smokeJobIDs(reg *cigates.Registry, defs []manifest.PRWorkflowDefinition, paths []string) (map[string][]string, error) {
	required, err := reg.RequiredGates(paths)
	if err != nil {
		return nil, err
	}
	tiers := make(map[string]cigates.Tier)
	for _, gate := range reg.Gates {
		tiers[gate.ID] = gate.Tier
	}
	defByFile := make(map[string]manifest.PRWorkflowDefinition)
	for _, def := range defs {
		defByFile[def.File] = def
	}
	fast := make(map[string][]string)
	fastRequired := 0
	for _, gate := range required {
		keep := false
		for _, id := range gate.GateIDs {
			tier, known := tiers[id]
			if !known || tier == cigates.TierPreCommit || tier == cigates.TierPrePush {
				keep = true
			}
		}
		if !keep {
			continue
		}
		fastRequired++
		def, known := defByFile[gate.Workflow]
		if !known {
			return nil, fmt.Errorf("unknown workflow %s", gate.Workflow)
		}
		match := ""
		for _, job := range def.Jobs {
			if job == gate.Job || def.JobNames[job] == gate.Job {
				if match != "" {
					return nil, fmt.Errorf("ambiguous job %s in %s", gate.Job, gate.Workflow)
				}
				match = job
			}
		}
		if match == "" {
			return nil, fmt.Errorf("unknown job %s in %s", gate.Job, gate.Workflow)
		}
		exists := false
		for _, job := range fast[gate.Workflow] {
			if job == match {
				exists = true
			}
		}
		if !exists {
			fast[gate.Workflow] = append(fast[gate.Workflow], match)
		}
	}
	if fastRequired == 0 {
		return nil, fmt.Errorf("smoke has no selected fast blocking gate")
	}
	for _, check := range reg.RequiredStatusChecks {
		if check.Context != "go-core-complete" && check.Context != "go-race-complete" {
			continue
		}
		def, known := defByFile[check.Workflow]
		if !known {
			return nil, fmt.Errorf("required status workflow %s is absent", check.Workflow)
		}
		job := ""
		for _, localID := range def.Jobs {
			if localID == check.Job || def.JobNames[localID] == check.Job {
				if job != "" {
					return nil, fmt.Errorf("required status %s has ambiguous local job", check.Context)
				}
				job = localID
			}
		}
		if job == "" {
			return nil, fmt.Errorf("required status %s has no local job", check.Context)
		}
		if !slices.Contains(fast[check.Workflow], job) {
			fast[check.Workflow] = append(fast[check.Workflow], job)
		}
	}
	return fast, nil
}

func readPRBaseRef(ctx context.Context, runner ghRunner, repo string, pr int) (string, error) {
	output, err := runner.Run(ctx, "pr", "view", fmt.Sprint(pr), "--repo", repo, "--json", "baseRefName", "--jq", ".baseRefName")
	if err != nil {
		return "", fmt.Errorf("read PR base: %w", err)
	}
	base := strings.TrimSpace(string(output))
	if base == "" {
		return "", fmt.Errorf("PR has no base branch")
	}
	return base, nil
}

// loadConsolidatedCutoverJobs derives the full-mode job selection for a
// pre-cutover PR migrating from test.yml to .github/workflows/ci.yml by
// reading ci.yml and every local reusable workflow it invokes at the
// API-bound immutable PR merge commit. Failing closed on missing files,
// invalid workflow definitions, or missing required status-check jobs ensures
// zero drift against the live workflow graph (temporary bridge; remove after
// #13729 merges).
func loadConsolidatedCutoverJobs(ctx context.Context, runner ghRunner, reg *cigates.Registry, repo, mergeSHA string) (map[string][]string, error) {
	if !fullLowerSHA(mergeSHA) {
		return nil, fmt.Errorf("invalid merge SHA %q for consolidated cutover", mergeSHA)
	}
	ciRaw, err := readRepoFileAtRef(ctx, runner, repo, ".github/workflows/ci.yml", mergeSHA)
	if err != nil {
		return nil, fmt.Errorf("read consolidated ci.yml at %s: %w", mergeSHA, err)
	}
	ciDef, include, err := cigates.ParsePRWorkflowDefinition("ci.yml", ciRaw)
	if err != nil {
		return nil, fmt.Errorf("parse consolidated ci.yml at %s: %w", mergeSHA, err)
	}
	if !include || !ciDef.Synchronize || ciDef.Name != "CI" {
		return nil, fmt.Errorf("consolidated ci.yml at %s is not a synchronize CI workflow", mergeSHA)
	}
	for _, check := range reg.RequiredStatusChecks {
		if check.External {
			continue
		}
		if !workflowHasJob(ciDef, check.Job) {
			return nil, fmt.Errorf("consolidated ci.yml at %s missing required status check job %q (%s)", mergeSHA, check.Job, check.Context)
		}
	}
	callees, err := parseLocalReusableCallees(ciRaw)
	if err != nil {
		return nil, fmt.Errorf("parse consolidated ci.yml callees at %s: %w", mergeSHA, err)
	}
	jobs := map[string][]string{"ci.yml": slices.Clone(ciDef.Jobs)}
	files := make([]string, 0, 1+len(callees))
	files = append(files, "ci.yml")
	for _, wf := range callees {
		calleeRaw, err := readRepoFileAtRef(ctx, runner, repo, ".github/workflows/"+wf, mergeSHA)
		if err != nil {
			return nil, fmt.Errorf("read consolidated callee %s at %s: %w", wf, mergeSHA, err)
		}
		calleeJobs, err := parseWorkflowCallJobs(wf, calleeRaw)
		if err != nil {
			return nil, fmt.Errorf("parse consolidated callee %s at %s: %w", wf, mergeSHA, err)
		}
		jobs[wf] = calleeJobs
		files = append(files, wf)
	}
	if err := manifest.ValidatePRWorkflowCallerStems(files); err != nil {
		return nil, fmt.Errorf("validate consolidated workflow stems at %s: %w", mergeSHA, err)
	}
	return jobs, nil
}

func workflowHasJob(def manifest.PRWorkflowDefinition, target string) bool {
	if target == "" {
		return false
	}
	for _, job := range def.Jobs {
		if job == target || def.JobNames[job] == target {
			return true
		}
	}
	return false
}

func readRepoFileAtRef(ctx context.Context, runner ghRunner, repo, filePath, ref string) ([]byte, error) {
	raw, err := runner.Run(ctx, "api", "repos/"+repo+"/contents/"+filePath+"?ref="+ref)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode contents response for %s: %w", filePath, err)
	}
	if payload.Encoding != "base64" {
		return nil, fmt.Errorf("unsupported contents encoding %q for %s", payload.Encoding, filePath)
	}
	cleaned := strings.NewReplacer("\n", "", "\r", "").Replace(payload.Content)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("decode base64 contents for %s: %w", filePath, err)
	}
	return decoded, nil
}

func parseLocalReusableCallees(raw []byte) ([]string, error) {
	var wf struct {
		Jobs map[string]struct {
			Uses string `yaml:"uses"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, err
	}
	const prefix = "./.github/workflows/"
	seen := make(map[string]bool)
	callees := make([]string, 0)
	for jobID, job := range wf.Jobs {
		uses := strings.TrimSpace(job.Uses)
		if !strings.HasPrefix(uses, prefix) {
			continue
		}
		file := strings.TrimPrefix(uses, prefix)
		if filepath.Base(file) != file || strings.Contains(file, "..") || (!strings.HasSuffix(file, ".yml") && !strings.HasSuffix(file, ".yaml")) {
			return nil, fmt.Errorf("job %s references invalid local workflow %q", jobID, uses)
		}
		if !seen[file] {
			seen[file] = true
			callees = append(callees, file)
		}
	}
	sort.Strings(callees)
	return callees, nil
}

func parseWorkflowCallJobs(file string, raw []byte) ([]string, error) {
	var wf struct {
		Name string    `yaml:"name"`
		On   yaml.Node `yaml:"on"`
		Jobs map[string]struct {
			Name string `yaml:"name"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, err
	}
	if strings.TrimSpace(wf.Name) == "" {
		return nil, fmt.Errorf("workflow %s has no name", file)
	}
	if !workflowHasTrigger(&wf.On, "workflow_call") {
		return nil, fmt.Errorf("workflow %s does not declare workflow_call", file)
	}
	jobs := make([]string, 0, len(wf.Jobs))
	for jobID := range wf.Jobs {
		jobs = append(jobs, jobID)
	}
	sort.Strings(jobs)
	if len(jobs) == 0 {
		return nil, fmt.Errorf("workflow %s has no jobs", file)
	}
	return jobs, nil
}

func workflowHasTrigger(on *yaml.Node, trigger string) bool {
	if on == nil {
		return false
	}
	switch on.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(on.Content); i += 2 {
			if on.Content[i].Value == trigger {
				return true
			}
		}
	case yaml.SequenceNode:
		for _, item := range on.Content {
			if item.Value == trigger {
				return true
			}
		}
	case yaml.ScalarNode:
		return on.Value == trigger
	}
	return false
}
