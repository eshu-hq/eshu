// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifest

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// PRWorkflowDefinition is the trusted, parsed pull-request scheduling contract
// for one workflow. Synchronize is false for opened-only and labeled-only jobs.
type PRWorkflowDefinition struct {
	File           string              `yaml:"file"`
	Name           string              `yaml:"name"`
	Synchronize    bool                `yaml:"synchronize"`
	Branches       []string            `yaml:"branches"`
	BranchesIgnore []string            `yaml:"branches_ignore"`
	Paths          []string            `yaml:"paths"`
	PathsIgnore    []string            `yaml:"paths_ignore"`
	Jobs           []string            `yaml:"jobs"`
	JobNames       map[string]string   `yaml:"job_names"`
	JobNeeds       map[string][]string `yaml:"-"`
	// Callable reports that the workflow is workflow_call-only: its direct
	// pull_request trigger was removed and the central PR scheduler invokes it.
	// A branch filter never applies to a workflow_call, so the planner treats a
	// callable workflow's base as the default branch rather than dropping it
	// for a stacked PR (#9766).
	Callable bool `yaml:"-"`
}

// PRWorkflowStem returns the caller stem of a basename workflow filename.
// Both GitHub Actions YAML suffixes have the same callable identity.
func PRWorkflowStem(file string) (string, bool) {
	stem, ok := strings.CutSuffix(file, ".yml")
	if !ok {
		stem, ok = strings.CutSuffix(file, ".yaml")
	}
	return stem, ok && stem != "" && !strings.ContainsAny(stem, "/\\")
}

// ValidatePRWorkflowCallerStems rejects distinct workflow filenames that
// would publish the same call-<stem> check identity.
func ValidatePRWorkflowCallerStems(files []string) error {
	seen := make(map[string]string, len(files))
	for _, file := range files {
		stem, ok := PRWorkflowStem(file)
		if !ok {
			return fmt.Errorf("invalid caller workflow filename %q", file)
		}
		if prior, duplicate := seen[stem]; duplicate && prior != file {
			return fmt.Errorf("duplicate caller stem %q for %q and %q", stem, prior, file)
		}
		seen[stem] = file
	}
	return nil
}

// ParsePRPlanFragment reads one trusted, versioned inventory fragment for
// callable workflows whose direct PR triggers were removed.
func ParsePRPlanFragment(raw []byte) ([]PRWorkflowDefinition, error) {
	var fragment struct {
		SchemaVersion int                    `yaml:"schema_version"`
		Workflows     []PRWorkflowDefinition `yaml:"workflows"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fragment); err != nil {
		return nil, fmt.Errorf("decode PR plan fragment: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("PR plan fragment has invalid trailing YAML document: %w", err)
		}
		return nil, fmt.Errorf("PR plan fragment has an unexpected extra document")
	}
	if fragment.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported PR plan fragment schema %d", fragment.SchemaVersion)
	}
	if len(fragment.Workflows) == 0 {
		return nil, fmt.Errorf("PR plan fragment contains no workflows")
	}
	seen := make(map[string]bool)
	for _, def := range fragment.Workflows {
		if _, ok := PRWorkflowStem(def.File); !ok || filepath.Base(def.File) != def.File || seen[def.File] {
			return nil, fmt.Errorf("invalid or duplicate PR plan workflow filename %q", def.File)
		}
		seen[def.File] = true
		if def.Name == "" || !def.Synchronize || len(def.Jobs) == 0 {
			return nil, fmt.Errorf("PR plan workflow %q lacks name, synchronize, or jobs", def.File)
		}
		if len(def.Branches) > 0 && len(def.BranchesIgnore) > 0 || len(def.Paths) > 0 && len(def.PathsIgnore) > 0 {
			return nil, fmt.Errorf("PR plan workflow %q declares opposing filters", def.File)
		}
		jobIDs := make(map[string]bool)
		for _, job := range def.Jobs {
			if job == "" || jobIDs[job] {
				return nil, fmt.Errorf("PR plan workflow %q has empty or duplicate job %q", def.File, job)
			}
			jobIDs[job] = true
		}
		for job := range def.JobNames {
			if !jobIDs[job] {
				return nil, fmt.Errorf("PR plan workflow %q names unknown job %q", def.File, job)
			}
		}
	}
	// Every fragment describes a workflow_call-only leaf: the direct
	// pull_request trigger was removed and the central scheduler invokes it.
	for i := range fragment.Workflows {
		fragment.Workflows[i].Callable = true
	}
	return fragment.Workflows, nil
}

// ValidateCallablePRWorkflow verifies a fragment row against the callable
// workflow that will actually run. Metadata cannot preserve a removed trigger
// by merely naming a file with different jobs or an additional direct trigger.
func ValidateCallablePRWorkflow(def PRWorkflowDefinition, raw []byte) (PRWorkflowDefinition, error) {
	var wf struct {
		Name string    `yaml:"name"`
		On   yaml.Node `yaml:"on"`
		Jobs map[string]struct {
			Name  string    `yaml:"name"`
			Needs yaml.Node `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return PRWorkflowDefinition{}, fmt.Errorf("parse callable %s: %w", def.File, err)
	}
	if wf.Name != def.Name {
		return PRWorkflowDefinition{}, fmt.Errorf("callable %s name %q differs from fragment %q", def.File, wf.Name, def.Name)
	}
	if hasWorkflowEvent(&wf.On, "pull_request") || !hasWorkflowEvent(&wf.On, "workflow_call") {
		return PRWorkflowDefinition{}, fmt.Errorf("callable %s must have workflow_call and no direct pull_request trigger", def.File)
	}
	actualJobs := make([]string, 0, len(wf.Jobs))
	needs := make(map[string][]string, len(wf.Jobs))
	for job, value := range wf.Jobs {
		actualJobs = append(actualJobs, job)
		if value.Name != def.JobNames[job] {
			return PRWorkflowDefinition{}, fmt.Errorf("callable %s job %s name differs from fragment", def.File, job)
		}
		parsed, err := ParsePRJobNeeds(&value.Needs)
		if err != nil {
			return PRWorkflowDefinition{}, fmt.Errorf("callable %s job %s needs: %w", def.File, job, err)
		}
		needs[job] = parsed
	}
	slices.Sort(actualJobs)
	declaredJobs := slices.Clone(def.Jobs)
	slices.Sort(declaredJobs)
	if !slices.Equal(actualJobs, declaredJobs) {
		return PRWorkflowDefinition{}, fmt.Errorf("callable %s job IDs differ from fragment", def.File)
	}
	def.Jobs = actualJobs
	def.JobNeeds = needs
	// The trigger set is proven here, so the callable flag is set at the same
	// point that proves it: any caller of this validator gets a definition whose
	// branch filter is inert, with no second place to keep in sync (#9766).
	def.Callable = true
	if def.JobNames == nil {
		def.JobNames = make(map[string]string)
	}
	return def, nil
}

func hasWorkflowEvent(on *yaml.Node, name string) bool {
	switch on.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(on.Content); i += 2 {
			if on.Content[i].Value == name {
				return true
			}
		}
	case yaml.SequenceNode:
		for _, event := range on.Content {
			if event.Value == name {
				return true
			}
		}
	case yaml.ScalarNode:
		return on.Value == name
	case yaml.DocumentNode, yaml.AliasNode:
		return false
	}
	return false
}

// ParsePRJobNeeds reads one job's `needs` value (scalar, sequence, or absent)
// into the job keys it depends on, rejecting any other YAML shape.
func ParsePRJobNeeds(node *yaml.Node) ([]string, error) {
	switch node.Kind {
	case 0:
		return nil, nil
	case yaml.ScalarNode:
		if node.Tag == "!!null" {
			return nil, nil
		}
		if node.Value == "" {
			return nil, fmt.Errorf("empty dependency")
		}
		return []string{node.Value}, nil
	case yaml.SequenceNode:
		needs := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode || item.Value == "" {
				return nil, fmt.Errorf("non-literal dependency")
			}
			needs = append(needs, item.Value)
		}
		return needs, nil
	default:
		return nil, fmt.Errorf("unsupported dependency shape")
	}
}
