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
// excused violation, "<go/-relative path> <identity>". A clock
// identity is the enclosing function plus a hash of the full
// normalized source span of the enclosing statement. A nolint
// identity is the enclosing function of the suppressed code, the
// directive's linter list, and a hash of the suppressed
// statement's full normalized span. In both, function literals
// carry their ordinal within the enclosing declaration
// (Outer/func#2), and exact repeats within a file are
// ordinal-suffixed. The ratchet guarantees non-growth of the
// excused identity multiset, nothing more: an analyzer reports
// every violation whose identity is absent from its file's set, so
// existing code stays green, new files start empty, and any net
// addition, any violation in a different function or, while the
// surrounding literals are unchanged, a different closure, and
// any violation whose innermost statement text differs from every
// baselined one in that function reports — even at net-zero total
// count. By construction, an edit preserving the file's identity
// multiset passes — e.g. recreating a deleted violation's
// innermost statement textually unchanged in the same func, or,
// for a clock call, as the identical init clause of a new if/for.
// (For a clock call in an if/for condition, the innermost
// statement is the whole compound statement, so that placement
// changes the identity.) Identities carry no line numbers, so
// unrelated line shifts keep an entry valid; renaming the
// enclosing function renames its identities, so update those
// baseline lines in the same commit. Deleting a violation just
// leaves a stale entry, which the regeneration below prunes —
// delete the stale line in the same commit that removes the
// violation.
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
