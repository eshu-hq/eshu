// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

// LaneSpecPath is the repository path of the lane data file. It is the one
// source for every cap and path list the receipt-less lanes use.
const LaneSpecPath = "specs/review-lanes.v1.yaml"

// laneSpecSchema is the only schema version ParseLaneSpec accepts.
const laneSpecSchema = "eshu.review-lanes.v1"

// PathMatcher selects paths. A path matches when any field matches.
type PathMatcher struct {
	Prefixes      []string `yaml:"prefixes"`
	Exact         []string `yaml:"exact"`
	Basenames     []string `yaml:"basenames"`
	BasenameGlobs []string `yaml:"basename_globs"`
	PathGlobs     []string `yaml:"path_globs"`
	PathSegments  []string `yaml:"path_segments"`
}

func (m PathMatcher) matches(p string) bool {
	base := path.Base(p)
	for _, prefix := range m.Prefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for _, exact := range m.Exact {
		if p == exact {
			return true
		}
	}
	for _, name := range m.Basenames {
		if base == name {
			return true
		}
	}
	for _, glob := range m.BasenameGlobs {
		if ok, _ := path.Match(glob, base); ok {
			return true
		}
	}
	for _, glob := range m.PathGlobs {
		if ok, _ := path.Match(glob, p); ok {
			return true
		}
	}
	dir := path.Dir(p)
	if dir != "." {
		for _, segment := range strings.Split(dir, "/") {
			for _, want := range m.PathSegments {
				if segment == want {
					return true
				}
			}
		}
	}
	return false
}

func (m PathMatcher) empty() bool {
	return len(m.Prefixes)+len(m.Exact)+len(m.Basenames)+len(m.BasenameGlobs)+len(m.PathGlobs)+len(m.PathSegments) == 0
}

func (m PathMatcher) validate(name string) error {
	if m.empty() {
		return fmt.Errorf("%s: no path rules", name)
	}
	for _, list := range [][]string{m.Prefixes, m.Exact, m.Basenames, m.BasenameGlobs, m.PathGlobs, m.PathSegments} {
		for _, entry := range list {
			if entry == "" {
				return fmt.Errorf("%s: empty path rule", name)
			}
		}
	}
	for _, glob := range append(append([]string{}, m.BasenameGlobs...), m.PathGlobs...) {
		if _, err := path.Match(glob, "x"); err != nil {
			return fmt.Errorf("%s: bad glob %q: %w", name, glob, err)
		}
	}
	return nil
}

// TierSSpec is the size cap and file classes of tier S.
type TierSSpec struct {
	MaxFiles               int         `yaml:"max_files"`
	MaxChangedLines        int         `yaml:"max_changed_lines"`
	MaxNetNewMarkdownLines int         `yaml:"max_net_new_markdown_lines"`
	FileClasses            PathMatcher `yaml:"file_classes"`
}

// ExcludedPaths is the gate, hook and agent-rule path list.
type ExcludedPaths struct {
	Matcher   PathMatcher `yaml:",inline"`
	GateRoots []string    `yaml:"gate_roots"`
}

// SkipPattern is one way to turn a test off.
type SkipPattern struct {
	Text              string   `yaml:"text"`
	Match             string   `yaml:"match"`
	OnlyBasenameGlobs []string `yaml:"only_basename_globs"`
}

// SkipPatterns lists the added-line patterns that fail tier S.
type SkipPatterns struct {
	ExemptBasenameGlobs []string      `yaml:"exempt_basename_globs"`
	Patterns            []SkipPattern `yaml:"patterns"`
}

// ConflictCap bounds one conflict lane.
type ConflictCap struct {
	MaxFiles       int `yaml:"max_files"`
	MaxChoiceLines int `yaml:"max_choice_lines"`
}

// ConflictLanes holds the rebase conflict lane caps.
type ConflictLanes struct {
	Row4a       ConflictCap `yaml:"row_4a"`
	ConflictFix ConflictCap `yaml:"conflict_fix"`
}

// LaneSpec is specs/review-lanes.v1.yaml.
type LaneSpec struct {
	Schema        string        `yaml:"schema"`
	TierS         TierSSpec     `yaml:"tier_s"`
	ExcludedPaths ExcludedPaths `yaml:"excluded_paths"`
	TestClass     PathMatcher   `yaml:"test_class"`
	SkipPatterns  SkipPatterns  `yaml:"skip_patterns"`
	ConflictLanes ConflictLanes `yaml:"conflict_lanes"`
}

// ParseLaneSpec decodes and validates the lane spec. Unknown fields, a wrong
// schema, a non-positive cap or an invalid pattern are errors.
func ParseLaneSpec(raw []byte) (LaneSpec, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	var spec LaneSpec
	if err := decoder.Decode(&spec); err != nil {
		return LaneSpec{}, fmt.Errorf("decode %s: %w", LaneSpecPath, err)
	}
	if err := spec.validate(); err != nil {
		return LaneSpec{}, fmt.Errorf("invalid %s: %w", LaneSpecPath, err)
	}
	return spec, nil
}

func (s LaneSpec) validate() error {
	if s.Schema != laneSpecSchema {
		return fmt.Errorf("schema %q, want %q", s.Schema, laneSpecSchema)
	}
	for name, value := range map[string]int{
		"tier_s.max_files":                             s.TierS.MaxFiles,
		"tier_s.max_changed_lines":                     s.TierS.MaxChangedLines,
		"tier_s.max_net_new_markdown_lines":            s.TierS.MaxNetNewMarkdownLines,
		"conflict_lanes.row_4a.max_files":              s.ConflictLanes.Row4a.MaxFiles,
		"conflict_lanes.row_4a.max_choice_lines":       s.ConflictLanes.Row4a.MaxChoiceLines,
		"conflict_lanes.conflict_fix.max_files":        s.ConflictLanes.ConflictFix.MaxFiles,
		"conflict_lanes.conflict_fix.max_choice_lines": s.ConflictLanes.ConflictFix.MaxChoiceLines,
	} {
		if value <= 0 {
			return fmt.Errorf("%s must be positive, got %d", name, value)
		}
	}
	if err := s.TierS.FileClasses.validate("tier_s.file_classes"); err != nil {
		return err
	}
	if err := s.ExcludedPaths.Matcher.validate("excluded_paths"); err != nil {
		return err
	}
	if len(s.ExcludedPaths.GateRoots) == 0 {
		return fmt.Errorf("excluded_paths.gate_roots must name at least one root")
	}
	if err := s.TestClass.validate("test_class"); err != nil {
		return err
	}
	if len(s.SkipPatterns.Patterns) == 0 {
		return fmt.Errorf("skip_patterns.patterns must not be empty")
	}
	for _, glob := range s.SkipPatterns.ExemptBasenameGlobs {
		if _, err := path.Match(glob, "x"); err != nil {
			return fmt.Errorf("skip_patterns.exempt_basename_globs: bad glob %q: %w", glob, err)
		}
	}
	for i, pattern := range s.SkipPatterns.Patterns {
		if pattern.Text == "" {
			return fmt.Errorf("skip_patterns.patterns[%d]: empty text", i)
		}
		if pattern.Match != "contains" && pattern.Match != "whole_line" {
			return fmt.Errorf("skip_patterns.patterns[%d]: match %q, want contains or whole_line", i, pattern.Match)
		}
		for _, glob := range pattern.OnlyBasenameGlobs {
			if _, err := path.Match(glob, "x"); err != nil {
				return fmt.Errorf("skip_patterns.patterns[%d]: bad glob %q: %w", i, glob, err)
			}
		}
	}
	return nil
}

// LoadLaneSpecAt reads the spec from the commit's own tree. The hook never
// reads the worktree file: lanes run after a receipt failed to verify, which a
// dirty worktree can cause, so a worktree edit would widen the caps the hook
// reads. The commit the hook reads is the reviewed anchor.
func LoadLaneSpecAt(g gitRepo, commit string) (LaneSpec, error) {
	raw, err := g.output("show", commit+":"+LaneSpecPath)
	if err != nil {
		return LaneSpec{}, fmt.Errorf("the anchor %s has no %s, so no receipt-less lane applies until a review is captured on a commit that carries it: %w", shortHash(commit), LaneSpecPath, err)
	}
	return ParseLaneSpec(raw)
}
