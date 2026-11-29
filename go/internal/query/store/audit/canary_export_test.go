// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The kind canary (#10880 PR-B0, the disposition of the per-relation attribution
// gap). The classifier attributes fact kinds per statement and recognizes a kind
// predicate only as =, IN, or = ANY($n). A fact_records alias whose own kind
// predicate takes any other form (a cast, a COLLATE, ||, position(), ANY(ARRAY),
// IN (SELECT ..), NOT (=), IS DISTINCT FROM, a row compare, a range) is read under
// the kinds of a sibling literal, so a reducer-kind read can hide. The canary
// closes the class for every probed statement: after the classifier's own scrub
// and dead-branch blanking, each live fact_records alias must carry a recognized
// positive kind predicate of its own, or be one of a pinned list of fact_id
// join-backs.

var (
	// factRecordsRef finds a fact_records FROM item, JOIN item, comma-list item, or
	// parenthesized join-tree item, and its optional alias. Group 1 is the name, so
	// a qualified column such as fact_records.fact_kind can be told from a relation.
	factRecordsRef = regexp.MustCompile(`(?i)(?:\bfrom|\bjoin|,|\()\s*(?:only\s+)?(?:public\.)?(fact_records)\b(?:\s+as\b)?\s*([a-z_][a-z0-9_]*)?`)

	// aliasStopWords are words that follow a relation and are not its alias.
	aliasStopWords = map[string]struct{}{
		"where": {}, "join": {}, "on": {}, "left": {}, "right": {}, "inner": {}, "cross": {}, "full": {}, "natural": {},
		"using": {}, "group": {}, "order": {}, "limit": {}, "offset": {}, "union": {}, "intersect": {}, "except": {},
		"window": {}, "having": {}, "for": {}, "lateral": {}, "returning": {}, "set": {}, "fetch": {},
	}

	kindValue = `(?:'[^']+'|\$\d+)`
)

// kindPredicate returns the recognized positive kind predicates of one alias:
// = literal, = $n, = ANY($n), and IN (literals and binds). An empty qualifier
// matches the bare column name.
func kindPredicate(qualifier string) *regexp.Regexp {
	column := `(?:^|[^.\w])fact_kind`
	if qualifier != "" {
		column = `\b` + regexp.QuoteMeta(qualifier) + `\.fact_kind`
	}
	return regexp.MustCompile(`(?i)` + column + `\s*(?:=\s*` + kindValue + `|=\s*any\s*\(\s*\$\d+(?:\s*::\s*[a-z_]+(?:\[\])?)?\s*\)|in\s*\(\s*` + kindValue + `(?:\s*,\s*` + kindValue + `)*\s*\))`)
}

// hasPositiveKindPredicate reports a recognized kind predicate in text that is a
// conjunct of a WHERE or ON clause: not the operand of a NOT, not an arm of an OR,
// not inside a function call or a CASE, and not the operand of IS, <>, a cast or a
// concatenation. The predicate then restricts the relation's rows, rather than
// only appearing in the statement.
func hasPositiveKindPredicate(qualifier, text string) bool {
	for _, loc := range kindPredicate(qualifier).FindAllStringIndex(text, -1) {
		if !negatedPrefix.MatchString(text[:loc[0]]) && restrictsRows(text, loc[0], loc[1]) {
			return true
		}
	}
	return false
}

// KindlessFactRecordsAliases returns the live fact_records aliases of sql that
// carry no recognized positive kind predicate of their own. The predicate is
// searched in the ref's own scope: the innermost parenthesized subquery that holds
// it (a parenthesized join tree is skipped, since its WHERE sits outside), cut to
// the set-operator arm that holds the ref. A reused alias name elsewhere in the
// statement therefore satisfies nothing. A statement the scrub or the dead-branch
// pass cannot read returns an error.
func KindlessFactRecordsAliases(sql string) ([]string, error) {
	clean, masked, err := scrub(sql)
	if err != nil {
		return nil, err
	}
	dead, err := deadSpans(masked)
	if err != nil {
		return nil, err
	}
	clean, masked = blankSpans(clean, dead), blankSpans(masked, dead)
	patterns, _ := resolveKindPatterns(clean, masked)
	var kindless []string
	for _, loc := range factRecordsRef.FindAllStringSubmatchIndex(masked, -1) {
		if loc[3] < len(masked) && masked[loc[3]] == '.' {
			continue // a qualified column, not a relation
		}
		alias := ""
		if loc[4] >= 0 {
			alias = strings.ToLower(masked[loc[4]:loc[5]])
		}
		if _, stop := aliasStopWords[alias]; stop {
			alias = ""
		}
		lo, hi := scopeArm(masked, loc[0])
		qualifier := alias
		if qualifier == "" {
			qualifier = "fact_records"
		}
		if hasPositiveKindPredicate(qualifier, clean[lo:hi]) {
			continue
		}
		// An unaliased ref may also carry a bare fact_kind in its scope.
		if alias == "" && hasPositiveKindPredicate("", clean[lo:hi]) {
			continue
		}
		// A LIKE the classifier resolved against the registry is the ref's own
		// kind predicate when it qualifies the ref and lies in its scope.
		if slices.ContainsFunc(patterns, func(p kindPattern) bool {
			return p.start >= lo && p.end <= hi && (p.qualifier == qualifier || (alias == "" && p.qualifier == ""))
		}) {
			continue
		}
		kindless = append(kindless, qualifier)
	}
	sort.Strings(kindless)
	return kindless, nil
}

// scopeArm returns the span a ref at pos is judged in: the innermost
// parenthesized subquery around it (or the whole text), narrowed to the arm
// between depth-zero UNION, INTERSECT, and EXCEPT words that holds pos.
func scopeArm(text string, pos int) (int, int) {
	lo, hi := 0, len(text)
	for at := pos; ; {
		open := openingParen(text, at)
		if open < 0 {
			break
		}
		end := closeOf(text, open)
		if end < 0 {
			end = len(text)
		}
		if hasTopLevelClause(text, open+1, end) {
			lo, hi = open+1, end
			break
		}
		at = open // a join tree: look outward for the subquery that holds it
	}
	arms, _ := splitSetOperators(text, lo, hi)
	for _, arm := range arms {
		if pos >= arm.start && pos <= arm.end {
			return arm.start, arm.end
		}
	}
	return lo, hi
}
