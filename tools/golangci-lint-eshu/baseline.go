// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	_ "embed"
	"strconv"
	"strings"
)

// Ratchet baselines (#12384): per-file counts of pre-existing
// violations, keyed by go/-relative path. An analyzer reports only
// occurrences past the baselined count in that file, so existing code
// stays green, new files start at zero, and any new violation in an
// old file fails. Counts may only shrink: when a file drops below
// its baseline, lower the number in the same commit.
//
// Regenerate counts from the tree with the AST counter described in
// README.md; never raise a count to silence a new violation.

//go:embed baseline_clock.txt
var baselineClockText string

//go:embed baseline_nolint.txt
var baselineNolintText string

//go:embed baseline_exhaustive.txt
var baselineExhaustiveText string

var (
	baselineClock      = parseBaseline(baselineClockText)
	baselineNolint     = parseBaseline(baselineNolintText)
	baselineExhaustive = parseBaseline(baselineExhaustiveText)
)

func parseBaseline(text string) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		path, count, found := strings.Cut(line, " ")
		if !found {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(count))
		if err == nil {
			out[path] = n
		}
	}
	return out
}

// baselineKey normalizes an absolute file path to its go/-relative
// form (the baseline key). Paths outside a go/ tree (analysistest
// fixtures, scratch seeds) keep their full path, which never appears
// in a baseline, so they start at an allowance of zero.
func baselineKey(path string) string {
	if i := strings.Index(path, "/go/"); i >= 0 {
		return path[i+len("/go/"):]
	}
	return path
}

// excess returns how many leading occurrences the baseline covers,
// clamped so a stale (too-high) baseline cannot panic a slice.
func excess(allowed, found int) int {
	if allowed > found {
		return found
	}
	if allowed < 0 {
		return 0
	}
	return allowed
}

func skipCommon(path string) bool {
	return strings.HasSuffix(path, "_test.go") ||
		inTestdata(path) ||
		strings.Contains(path, "/vendor/")
}

// inTestdata reports fixture-tree membership, exempting the
// analysistest layout (testdata/src/...) whose packages ARE the
// code under test.
func inTestdata(path string) bool {
	return strings.Contains(path, "/testdata/") &&
		!strings.Contains(path, "/testdata/src/")
}
