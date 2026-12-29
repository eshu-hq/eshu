// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	bodyClosingKeywordRE = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[[:space:]]+#[0-9]+`)
	issueRefRE           = regexp.MustCompile(`#[0-9]+`)
	closingRefPatternRE  = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\b[:[:space:](]*([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+|GH-[0-9]+|#[0-9]+)`)
	legacyReviewdBlockRE = regexp.MustCompile(`Missing required proof|\*\*P0\*\* [1-9]|\*\*P1\*\* [1-9]`)
)

// --- arm 5: threads ---

func runThreadsArm(rep *reporter, gh GHClient, owner, name string, pr int, want string, prInfo *PRInfo, authorsCSV string) {
	info, err := gh.ReviewThreads(owner, name, pr)
	if err != nil || info == nil {
		rep.fail("threads", "reviewThreads GraphQL read failed")
		return
	}
	if info.HasNextPage {
		rep.fail("threads", "more than 100 review threads; cannot verify all resolved")
		return
	}
	unresolved := 0
	for _, resolved := range info.Nodes {
		if !resolved {
			unresolved++
		}
	}
	var reviews []Review
	if prInfo != nil {
		reviews = prInfo.Reviews
	}
	verdict := evaluateReviewdVerdict(reviews, want, authorsCSV)
	switch {
	case unresolved > 0:
		rep.fail("threads", fmt.Sprintf("%d unresolved of %d", unresolved, info.TotalCount))
	case verdict == "unreadable":
		rep.fail("threads", fmt.Sprintf("reviewd verdict parse failed on %s", want))
	case verdict == "blocking":
		rep.fail("threads", fmt.Sprintf("blocking reviewd verdict on %s (0 unresolved of %d inline threads; fix findings and re-push)", want, info.TotalCount))
	default:
		rep.pass("threads", fmt.Sprintf("0 unresolved of %d", info.TotalCount))
	}
}

func evaluateReviewdVerdict(reviews []Review, want, authorsCSV string) string {
	allowed := make(map[string]struct{})
	for _, raw := range strings.Split(authorsCSV, ",") {
		a := strings.ToLower(strings.TrimSpace(raw))
		if a != "" {
			allowed[a] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return "unreadable"
	}

	headMarker := fmt.Sprintf("<!-- reviewd:head=%s -->", want)
	lastBody := ""
	for _, rev := range reviews {
		if rev.State == "DISMISSED" {
			continue
		}
		login := strings.ToLower(rev.Author.Login)
		if strings.HasPrefix(login, "app/") {
			login = strings.TrimPrefix(login, "app/") + "[bot]"
		}
		if _, ok := allowed[login]; !ok {
			continue
		}
		if hasExactLine(rev.Body, headMarker) {
			lastBody = rev.Body
		}
	}
	if lastBody == "" {
		return "none"
	}

	verdictLine := ""
	for _, line := range strings.Split(lastBody, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "<!-- reviewd:verdict=") {
			verdictLine = line
		}
	}
	switch {
	case strings.HasPrefix(verdictLine, "<!-- reviewd:verdict=blocking ") || verdictLine == "<!-- reviewd:verdict=blocking-->":
		return "blocking"
	case strings.HasPrefix(verdictLine, "<!-- reviewd:verdict=clean ") || verdictLine == "<!-- reviewd:verdict=clean-->":
		return "clean"
	case legacyReviewdBlockRE.MatchString(lastBody):
		return "blocking"
	default:
		return "clean"
	}
}

func hasExactLine(body, wantLine string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSuffix(line, "\r") == wantLine {
			return true
		}
	}
	return false
}

// --- arm 6: body ---

func runBodyArm(rep *reporter, body, aiPattern, privatePattern string, patternErr error) {
	closes := bodyClosingKeywordRE.FindAllString(body, -1)
	closesStr := strings.Join(closes, ",")

	references := uniqueSortedCaseInsensitive(issueRefRE.FindAllString(body, -1))
	closingRefs := toSet(uniqueSortedCaseInsensitive(issueRefRE.FindAllString(closesStr, -1)))
	var nonClosing []string
	for _, r := range references {
		if _, isClosing := closingRefs[r]; !isClosing {
			nonClosing = append(nonClosing, r)
		}
	}

	var bodyBad []string
	if len(closes) == 0 && len(references) == 0 {
		bodyBad = append(bodyBad, "no issue reference (#N or Closes/Fixes/Resolves #N)")
	}

	if patternErr != nil {
		bodyBad = append(bodyBad, fmt.Sprintf("attribution scan failed (%v); body not verified", patternErr))
	} else {
		aiRE, err := regexp.Compile("(?im)" + aiPattern)
		if err != nil {
			bodyBad = append(bodyBad, fmt.Sprintf("attribution scan failed (%v); body not verified", err))
		} else {
			hits := uniqueSortedCaseInsensitive(aiRE.FindAllString(body, -1))
			if len(hits) > 0 {
				bodyBad = append(bodyBad, "AI attribution: "+strings.Join(hits, ","))
			}
		}

		privRE, err := regexp.Compile(privatePattern)
		if err != nil {
			bodyBad = append(bodyBad, fmt.Sprintf("private-identifier scan failed (%v); body not verified", err))
		} else {
			var hitLines []string
			for i, line := range strings.Split(body, "\n") {
				line = strings.TrimSuffix(line, "\r")
				if privRE.MatchString(line) {
					hitLines = append(hitLines, strconv.Itoa(i+1))
				}
			}
			if len(hitLines) > 0 {
				bodyBad = append(bodyBad, "environment or organization identifier on body line(s) "+strings.Join(hitLines, ","))
			}
		}
	}

	if len(bodyBad) == 0 {
		var parts []string
		if closesStr != "" {
			parts = append(parts, fmt.Sprintf("closing keywords: %s (confirm each is meant to close)", closesStr))
		}
		if len(nonClosing) > 0 {
			parts = append(parts, fmt.Sprintf("non-closing references: %s (do not close on merge)", strings.Join(nonClosing, ",")))
		}
		rep.pass("body", strings.Join(parts, "; "))
		return
	}
	rep.fail("body", strings.Join(bodyBad, "; ")+"; ")
}

func uniqueSortedCaseInsensitive(items []string) []string {
	type entry struct {
		lower string
		orig  string
	}
	seen := make(map[string]string, len(items))
	for _, it := range items {
		if it == "" {
			continue
		}
		low := strings.ToLower(it)
		if _, ok := seen[low]; !ok {
			seen[low] = it
		}
	}
	entries := make([]entry, 0, len(seen))
	for low, orig := range seen {
		entries = append(entries, entry{lower: low, orig: orig})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].lower != entries[j].lower {
			return entries[i].lower < entries[j].lower
		}
		return entries[i].orig < entries[j].orig
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.orig
	}
	return out
}

// --- arm 7: shape ---

func runShapeArm(rep *reporter, checker ShapeChecker, scriptPath, body string) {
	out, rc, err := checker.Run(scriptPath, body)
	if err != nil {
		rep.fail("shape", fmt.Sprintf("check-shape.sh --pr failed (%v); the body was not verified", err))
		return
	}
	var failLines []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "FAIL ") {
			failLines = append(failLines, line)
			if len(failLines) == 5 {
				break
			}
		}
	}
	if len(failLines) > 0 {
		rep.fail("shape", strings.Join(failLines, "; "))
		return
	}
	if rc != 0 {
		rep.fail("shape", fmt.Sprintf("check-shape.sh --pr exited %d with no FAIL line; the body was not verified", rc))
		return
	}
	rep.pass("shape", "check-shape.sh --pr: no FAIL line")
}

// --- arm 8: closing ---

func extractClosingRefs(text string) []string {
	matches := closingRefPatternRE.FindAllStringSubmatch(text, -1)
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		ref := m[1]
		if len(ref) >= 3 && strings.EqualFold(ref[:3], "gh-") {
			ref = "#" + ref[3:]
		}
		seen[ref] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func firstNonBlankLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			return strings.TrimSuffix(line, "\r")
		}
	}
	return ""
}

func runClosingArm(rep *reporter, git GitClient, title, body, mergeBase, head, baseTip string) {
	from := baseTip
	if from == "" {
		from = mergeBase
	}
	declared := extractClosingRefs(firstNonBlankLine(body))
	declaredSet := toSet(declared)

	var undeclared []string
	scanSource := func(label, text string) {
		for _, ref := range extractClosingRefs(text) {
			if _, ok := declaredSet[ref]; !ok {
				undeclared = append(undeclared, fmt.Sprintf("%s in %s", ref, label))
			}
		}
	}
	scanSource("the PR title", title)
	scanSource("the PR body", body)

	if mergeBase == "" {
		rep.note("closing", "no merge base: the branch commit messages were not read (merge-main fails for the same cause)")
		return
	}

	commits, err := git.LogMessages(from + ".." + head)
	if err != nil {
		rep.fail("closing", fmt.Sprintf("git log %s..%s failed; the branch commit messages were not read", from, head))
		return
	}
	for _, c := range commits {
		shortSHA := c.SHA
		if len(shortSHA) > 9 {
			shortSHA = shortSHA[:9]
		}
		subj := c.Subject
		if len(subj) > 50 {
			subj = subj[:50]
		}
		scanSource(fmt.Sprintf("commit %s (%s)", shortSHA, subj), c.Body)
	}

	declText := "none"
	if len(declared) > 0 {
		declText = strings.Join(declared, ",")
	}
	if len(undeclared) > 0 {
		rep.fail("closing", strings.Join(undeclared, "; ")+"; closes on merge unless declared; make it Refs, or put Fixes #N. on the first body line")
		return
	}
	rep.pass("closing", fmt.Sprintf("no undeclared closing reference in the title, the body or %d commit(s) (declared by line 1: %s)", len(commits), declText))
}
