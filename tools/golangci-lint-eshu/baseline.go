// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	_ "embed"
	"strconv"
	"strings"
)

// Ratchet baselines (#12384). eshuclock and eshunolint key their
// baselines by call-site identity (identity.go): one line per
// excused violation, "<go/-relative path> <identity>". An analyzer
// reports every violation whose identity is absent from its file's
// set, so existing code stays green, new files start empty, and a
// brand-new violation in a baselined file fails even when another
// violation leaves in the same change (net-zero churn, B1).
// Identities carry no line numbers, so unrelated line shifts keep
// an entry valid; deleting a violation just leaves a stale entry,
// which the regeneration below prunes — delete the stale line in
// the same commit that removes the violation.
//
// eshuexhaustive keeps a per-file count baseline: its nine
// pre-existing partial switches predate identity keying, and a
// switch has no single carrying line to hash. Its claim is the
// weaker count one; see README.md.
//
// Regenerate the identity baselines from the tree with:
//
//	ESHU_UPDATE_BASELINES=1 go test -run TestUpdateBaselines -count=1 .
//
// Never add an identity to silence a NEW violation; fix the call
// site (or cite the issue) instead.

//go:embed baseline_clock.txt
var baselineClockText string

//go:embed baseline_nolint.txt
var baselineNolintText string

//go:embed baseline_exhaustive.txt
var baselineExhaustiveText string

var (
	baselineClockIDs   = parseIdentityBaseline(baselineClockText)
	baselineNolintIDs  = parseIdentityBaseline(baselineNolintText)
	baselineExhaustive = parseBaseline(baselineExhaustiveText)
)

// parseIdentityBaseline reads "<path> <identity>" lines into a
// per-file identity set.
func parseIdentityBaseline(text string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		path, id, found := strings.Cut(line, " ")
		if !found {
			continue
		}
		if out[path] == nil {
			out[path] = map[string]bool{}
		}
		out[path][strings.TrimSpace(id)] = true
	}
	return out
}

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
// form (the baseline key). analysistest fixtures key by their
// testdata/src/-relative path so tests can name them. Other paths
// keep their full form, which never appears in a baseline, so they
// start with an empty identity set.
func baselineKey(path string) string {
	if i := strings.Index(path, "/testdata/src/"); i >= 0 {
		return path[i+len("/testdata/src/"):]
	}
	if i := strings.Index(path, "/go/"); i >= 0 {
		return path[i+len("/go/"):]
	}
	return path
}

// excess returns how many leading occurrences a count baseline
// covers, clamped so a stale (too-high) baseline cannot panic a
// slice. Used only by the count-ratcheted exhaustive analyzer.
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
