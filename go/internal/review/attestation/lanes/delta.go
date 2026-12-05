// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"bytes"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// tierSResult is one tier S measurement. An empty reason is a pass.
type tierSResult struct {
	counts map[string]int
	reason string
}

func tierSFail(counts map[string]int, format string, args ...any) tierSResult {
	return tierSResult{counts: counts, reason: fmt.Sprintf(format, args...)}
}

// fileDelta is one changed file of a numstat.
type fileDelta struct {
	path    string
	added   int
	deleted int
	binary  bool
}

// tierS measures git diff from..to against the tier S criteria (ruling 5.4).
// The first failing criterion is the reason.
func (c laneContext) tierS(from, to string) tierSResult {
	counts := map[string]int{"files": 0, "changed_lines": 0, "net_new_markdown_lines": 0}
	deltas, err := c.numstat(from, to)
	if err != nil {
		return tierSFail(counts, "cannot measure the delta: %v", err)
	}
	counts["files"] = len(deltas)
	markdown := 0
	for _, d := range deltas {
		counts["changed_lines"] += d.added + d.deleted
		if path.Ext(d.path) == ".md" {
			markdown += d.added - d.deleted
		}
	}
	counts["net_new_markdown_lines"] = markdown
	limits := c.spec.TierS
	switch {
	case counts["files"] > limits.MaxFiles:
		return tierSFail(counts, "size: %d files since the anchor, cap %d", counts["files"], limits.MaxFiles)
	case counts["changed_lines"] > limits.MaxChangedLines:
		return tierSFail(counts, "size: %d changed lines since the anchor, cap %d", counts["changed_lines"], limits.MaxChangedLines)
	case markdown > limits.MaxNetNewMarkdownLines:
		return tierSFail(counts, "size: %d net-new Markdown lines since the anchor, cap %d", markdown, limits.MaxNetNewMarkdownLines)
	}
	if reason := c.specialModes(from, to); reason != "" {
		return tierSFail(counts, "%s", reason)
	}
	for _, d := range deltas {
		if d.binary {
			return tierSFail(counts, "file class: %s is binary", d.path)
		}
		if !limits.FileClasses.matches(d.path) {
			return tierSFail(counts, "file class: %s is not a Markdown, shell, JSON, YAML, test or fixture file", d.path)
		}
	}
	for _, d := range deltas {
		if reason := c.excludedReason(d.path); reason != "" {
			return tierSFail(counts, "%s", reason)
		}
	}
	for _, d := range deltas {
		if d.deleted > 0 && c.spec.TestClass.matches(d.path) {
			return tierSFail(counts, "assertion edit: %s deletes a line of a test-class file", d.path)
		}
	}
	for _, d := range deltas {
		if reason := c.skipReason(from, to, d.path); reason != "" {
			return tierSFail(counts, "%s", reason)
		}
	}
	return tierSResult{counts: counts}
}

// excludedReason says why path may not be touched by a lane, or "".
func (c laneContext) excludedReason(p string) string {
	if p == SpecPath || c.spec.ExcludedPaths.Matcher.matches(p) {
		return fmt.Sprintf("excluded path: %s is a gate, hook or agent-rule file", p)
	}
	args := []string{"grep", "-l", "-F", "-e", p, c.head, "--"}
	args = append(args, c.spec.ExcludedPaths.GateRoots...)
	out, code, err := c.g.ExitStatus(args...)
	switch {
	case err != nil:
		return fmt.Sprintf("excluded path: cannot search the gate definitions for %s: %v", p, err)
	case code == 0:
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return fmt.Sprintf("excluded path: %s names %s, so it is a gate path", strings.TrimPrefix(first, c.head+":"), p)
	case code != 1:
		return fmt.Sprintf("excluded path: git grep for %s exited %d", p, code)
	}
	return ""
}

// numstat reads `git diff --numstat -z --no-renames`.
func (c laneContext) numstat(from, to string) ([]fileDelta, error) {
	raw, err := c.g.Output("diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", from, to)
	if err != nil {
		return nil, fmt.Errorf("git diff --numstat %s..%s: %w", shortRef(from), shortRef(to), err)
	}
	var deltas []fileDelta
	for _, record := range strings.Split(string(raw), "\x00") {
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected numstat record %q", record)
		}
		d := fileDelta{path: parts[2]}
		if parts[0] == "-" || parts[1] == "-" {
			d.binary = true
		} else {
			if d.added, err = strconv.Atoi(parts[0]); err != nil {
				return nil, fmt.Errorf("numstat added count %q: %w", parts[0], err)
			}
			if d.deleted, err = strconv.Atoi(parts[1]); err != nil {
				return nil, fmt.Errorf("numstat deleted count %q: %w", parts[1], err)
			}
		}
		deltas = append(deltas, d)
	}
	return deltas, nil
}

// specialModes fails a delta that adds, removes or changes a symlink or a
// submodule: neither is a reviewable text change.
func (c laneContext) specialModes(from, to string) string {
	raw, err := c.g.Output("diff", "--raw", "-z", "--no-renames", "--no-abbrev", "--no-ext-diff", from, to)
	if err != nil {
		return fmt.Sprintf("file class: cannot read modes: %v", err)
	}
	fields := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := fields[i]
		if strings.Contains(meta, " 120000 ") || strings.HasPrefix(meta, ":120000 ") ||
			strings.Contains(meta, " 160000 ") || strings.HasPrefix(meta, ":160000 ") {
			return fmt.Sprintf("file class: %s is a symlink or submodule", fields[i+1])
		}
	}
	return ""
}

// skipReason says which added line of path matches a skip pattern, or "".
func (c laneContext) skipReason(from, to, p string) string {
	base := path.Base(p)
	for _, glob := range c.spec.SkipPatterns.ExemptBasenameGlobs {
		if ok, _ := path.Match(glob, base); ok {
			return ""
		}
	}
	raw, err := c.g.Output("diff", "-U0", "--no-color", "--no-renames", "--no-ext-diff", from, to, "--", p)
	if err != nil {
		return fmt.Sprintf("assertion edit: cannot read the added lines of %s: %v", p, err)
	}
	inHunk := false
	for _, line := range bytes.Split(raw, []byte("\n")) {
		text := string(line)
		if strings.HasPrefix(text, "@@") {
			inHunk = true
			continue
		}
		if !inHunk || !strings.HasPrefix(text, "+") {
			continue
		}
		added := strings.TrimSuffix(text[1:], "\r")
		for _, pattern := range c.spec.SkipPatterns.Patterns {
			if !skipApplies(pattern, base) {
				continue
			}
			if pattern.Match == "whole_line" && strings.TrimSpace(added) == pattern.Text ||
				pattern.Match == "contains" && strings.Contains(added, pattern.Text) {
				return fmt.Sprintf("assertion edit: %s adds a line matching the skip pattern %q", p, pattern.Text)
			}
		}
	}
	return ""
}

func skipApplies(pattern SkipPattern, base string) bool {
	if len(pattern.OnlyBasenameGlobs) == 0 {
		return true
	}
	for _, glob := range pattern.OnlyBasenameGlobs {
		if ok, _ := path.Match(glob, base); ok {
			return true
		}
	}
	return false
}

// shortRef shortens a full commit hash for an error message and leaves a ref
// name alone.
func shortRef(ref string) string {
	if len(ref) == 40 {
		return ref[:10]
	}
	return ref
}
