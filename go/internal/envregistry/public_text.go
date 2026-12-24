// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"regexp"
	"strings"
)

// issueRefExpr matches a raw tracker reference such as "#7047" or
// "eshu-hq/eshu#12471". Entry descriptions keep these for maintainers; the
// public reference drops them because a bare number tells an operator nothing.
const issueRefExpr = `(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#[0-9]{3,6}`

var (
	// issuePhrasePattern matches one tracker reference plus the planning words
	// that only make sense next to it: the whitespace before it, a leading
	// "issue", "epic", "per", "see", or "since", and trailing delivery labels
	// such as "Stage 2B", "PR3b-2", "item 3", "box 6", "leaf 1", "Phase 3",
	// or "schedule leg". Consuming the leading whitespace keeps the words on
	// either side one space apart once the phrase is gone.
	issuePhrasePattern = regexp.MustCompile(
		`(?i)\s*(?:\b(?:issues?|epic|per|see|since)\s+)?` + issueRefExpr +
			`(?:\s+(?:stage\s+[0-9][0-9a-z-]*|pr(?:-?[0-9][-0-9a-z]*|-[a-z][-0-9a-z]*)|item\s+[0-9]+|box\s+[0-9]+|leaf\s+[0-9]+|phase\s+[0-9]+|schedule\s+leg))*`)

	// internalLabelPattern matches review and planning shorthand that has no
	// meaning outside the project's own issue threads.
	internalLabelPattern = regexp.MustCompile(`(?i)\s*\b(?:arbiter\s+ruling\s+[0-9]+|arbiter-ruled|F-[0-9]+)\b`)

	// parentheticalPattern matches one non-nested parenthetical and the
	// whitespace before it, so an emptied parenthetical leaves no gap behind.
	parentheticalPattern = regexp.MustCompile(`\s*\(([^()]*)\)`)

	leadingSeparatorPattern  = regexp.MustCompile(`^\s*(?:[,;]|/)\s*`)
	trailingSeparatorPattern = regexp.MustCompile(`\s*(?:[,;]|/)\s*$`)
	doubledSeparatorPattern  = regexp.MustCompile(`\s*([,;])\s*(?:[,;]|/)\s*`)
	spaceRunPattern          = regexp.MustCompile(` {2,}`)
)

// publicText rewrites a maintainer-facing description for the public
// reference: it removes raw tracker references and the planning labels that
// travel with them, drops a parenthetical that held nothing else, and tidies
// the separators and spacing the removal leaves behind. Text without a
// tracker reference or internal label is returned unchanged.
func publicText(description string) string {
	if !issuePhrasePattern.MatchString(description) && !internalLabelPattern.MatchString(description) {
		return description
	}
	out := parentheticalPattern.ReplaceAllStringFunc(description, func(match string) string {
		sub := parentheticalPattern.FindStringSubmatch(match)
		inner := sub[1]
		if !issuePhrasePattern.MatchString(inner) && !internalLabelPattern.MatchString(inner) {
			return match
		}
		cleaned := tidySeparators(stripInternalRefs(inner))
		if cleaned == "" {
			return ""
		}
		prefix := match[:strings.Index(match, "(")]
		return prefix + "(" + cleaned + ")"
	})
	return strings.TrimSpace(stripInternalRefs(out))
}

// stripInternalRefs removes every tracker phrase and internal label.
func stripInternalRefs(text string) string {
	text = issuePhrasePattern.ReplaceAllString(text, "")
	return internalLabelPattern.ReplaceAllString(text, "")
}

// tidySeparators drops the commas, semicolons, and slashes a removed
// reference leaves dangling at either end or doubled in the middle.
func tidySeparators(text string) string {
	text = doubledSeparatorPattern.ReplaceAllString(text, "$1 ")
	text = leadingSeparatorPattern.ReplaceAllString(text, "")
	text = trailingSeparatorPattern.ReplaceAllString(text, "")
	text = spaceRunPattern.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}
