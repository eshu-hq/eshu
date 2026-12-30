// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dorny

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type pathFilterStep struct {
	Uses string                 `yaml:"uses"`
	With map[string]interface{} `yaml:"with"`
}

type pathFilterJob struct {
	Name  string           `yaml:"name"`
	If    string           `yaml:"if"`
	Steps []pathFilterStep `yaml:"steps"`
}

type pathFilterWorkflowFile struct {
	Jobs map[string]pathFilterJob `yaml:"jobs"`
}

// DornyFiltersFile resolves a workflow's local filters file from the same
// checkout, then returns the parsed filters. Inline filters also work.
func DornyFiltersFile(path string) (map[string][]string, bool, error) {
	filters, every, _, err := dornyFiltersFile(path)
	return filters, every, err
}

func dornyFiltersFile(path string) (map[string][]string, bool, string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- caller supplies a repository workflow path.
	if err != nil {
		return nil, false, "", fmt.Errorf("read workflow %s: %w", path, err)
	}
	var wf pathFilterWorkflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, false, "", fmt.Errorf("parse workflow %s: %w", path, err)
	}
	keys := make([]string, 0, len(wf.Jobs))
	for key := range wf.Jobs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		job := wf.Jobs[key]
		for _, step := range job.Steps {
			if !strings.Contains(step.Uses, "dorny/paths-filter") {
				continue
			}
			ref, ok := step.With["filters"].(string)
			if !ok {
				return nil, false, key, fmt.Errorf("workflow %s has no string dorny filters", path)
			}
			var inline map[string][]string
			if err := yaml.Unmarshal([]byte(ref), &inline); err == nil && len(inline) > 0 {
				filters, every, host := dornyFilters(raw)
				return filters, every, host, nil
			}
			if strings.Contains(ref, "\n") || ref == "" || filepath.IsAbs(ref) || filepath.Clean(ref) != ref || strings.HasPrefix(ref, "..") {
				return nil, false, key, fmt.Errorf("workflow %s has invalid dorny filters reference %q", path, ref)
			}
			root := filepath.Dir(filepath.Dir(filepath.Dir(path)))
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				return nil, false, key, fmt.Errorf("resolve workflow root for %s: %w", path, err)
			}
			resolved, err := filepath.EvalSymlinks(filepath.Join(root, ref))
			if err != nil {
				return nil, false, key, fmt.Errorf("resolve dorny filters %q: %w", ref, err)
			}
			rel, err := filepath.Rel(root, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, false, key, fmt.Errorf("dorny filters %q escapes repository", ref)
			}
			content, err := os.ReadFile(resolved) // #nosec G304 -- path is repository-confined.
			if err != nil {
				return nil, false, key, fmt.Errorf("read dorny filters %q: %w", ref, err)
			}
			var filters map[string][]string
			if err := yaml.Unmarshal(content, &filters); err != nil {
				return nil, false, key, fmt.Errorf("dorny filters %q are malformed: %w", ref, err)
			}
			if len(filters) == 0 {
				return nil, false, key, fmt.Errorf("dorny filters %q are empty", ref)
			}
			q, _ := step.With["predicate-quantifier"].(string)
			return filters, q == "every", key, nil
		}
	}
	return nil, false, "", nil
}

// dornyFilters returns the parsed "key -> path glob list" map from the first
// dorny/paths-filter step found in raw, or nil if no such step is present or
// its filters block does not parse. A workflow with no such step (true for
// most workflows) returns nil so callers skip it rather than false-erroring.
//
// Jobs are visited in sorted key order and steps in document order, so
// "first" is deterministic even now that the code-gated workflows host a
// second dorny step. Callers that need the lockstep step must select it by
// filter key with DornyFilterStepWithKey, never by position: Go randomises
// map iteration, so positional selection would silently vary run to run,
// the same randomised-iteration hazard ifGatedFilterKeys reports as
// ambiguous rather than guessing at (#6145 review).
func dornyFilters(raw []byte) (map[string][]string, bool, string) {
	steps := DornyFilterSteps(raw)
	if len(steps) == 0 {
		return nil, false, ""
	}
	return steps[0].Filters, steps[0].Every, steps[0].Job
}

// FiltersFileWithJob is DornyFiltersFile plus the host job name.
func FiltersFileWithJob(path string) (map[string][]string, bool, string, error) {
	return dornyFiltersFile(path)
}

// DornyFilters returns the parsed "filter key -> path glob list" map from the
// first dorny/paths-filter step in the raw workflow file bytes, taking the
// jobs in sorted key order, plus whether that step sets
// `predicate-quantifier: every`. The map is nil when no such step is present
// or its filters block does not parse. The evidence-continuity
// trigger-coverage self-check uses DornyFiltersFile to resolve file
// references in workflows. Callers that need to distinguish "no dorny step"
// from "empty filters" must treat nil as absent and fail loudly rather than
// skip.
//
// The quantifier flag is part of the contract, not a detail: under dorny's
// default ("some") a file is selected when ANY pattern matches, but under
// `every` it is selected only when ALL patterns match. A coverage proof built
// on the ANY reading is unsound for an `every` filter, so callers proving
// coverage with single-glob matching must fail loudly when every is true
// rather than report coverage they did not prove.
func DornyFilters(raw []byte) (map[string][]string, bool) {
	filters, every, _ := dornyFilters(raw)
	return filters, every
}
