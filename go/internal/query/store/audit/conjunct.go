// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"strings"
)

// Conjunct position: whether a predicate restricts the rows of the relation
// whose WHERE or ON clause holds it. The kind canary and the LIKE kind
// resolution (kind_position.go) share these helpers.

// negatedPrefix matches a NOT, with an optional opening parenthesis, that ends
// the text before a predicate.
var negatedPrefix = regexp.MustCompile(`(?i)\bnot\s*\(?\s*$`)

// clauseEndWords end a WHERE or ON clause at its own depth.
var clauseEndWords = map[string]struct{}{
	"group": {}, "order": {}, "limit": {}, "offset": {}, "having": {}, "window": {}, "union": {}, "intersect": {},
	"except": {}, "join": {}, "left": {}, "right": {}, "inner": {}, "cross": {}, "full": {}, "natural": {},
	"where": {}, "on": {}, "returning": {}, "for": {}, "fetch": {}, "using": {},
}

// restrictsRows reports whether the predicate at text[start:end] is a depth-zero
// AND conjunct of the WHERE or ON clause that holds it, climbing out of boolean
// groups that are themselves conjuncts.
func restrictsRows(text string, start, end int) bool {
	for {
		// What follows the predicate, or the group that holds it, must not test or
		// transform its truth value.
		if next := skipSpaces(text, end); next < len(text) {
			rest := strings.ToLower(text[next:min(len(text), next+4)])
			if strings.HasPrefix(rest, "is ") || strings.HasPrefix(rest, "<>") || strings.HasPrefix(rest, "!=") ||
				strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, "::") || strings.HasPrefix(rest, "||") {
				return false
			}
		}
		left, openAt, ok := clauseStart(text, start)
		if !ok {
			return false
		}
		right, closeAt := clauseEnd(text, end)
		if hasDepthZeroOr(text, left, right) {
			return false
		}
		if openAt < 0 {
			return true
		}
		// The predicate sits in a parenthesized group: it must be a boolean group
		// (after AND, WHERE, ON, and the like) that is itself a conjunct.
		if !booleanContext(text, openAt) || closeAt < 0 {
			return false
		}
		if negatedPrefix.MatchString(text[:openAt]) {
			return false
		}
		start, end = openAt, closeAt+1
	}
}

// clauseStart scans left from start at the predicate's own depth. It returns the
// start of the clause text, the "(" that opens an enclosing group (or -1 when the
// clause keyword WHERE or ON was reached), and false when a word that is not a
// WHERE or ON clause (SELECT, FROM, WHEN, CASE, and the like) comes first.
func clauseStart(text string, start int) (left, open int, ok bool) {
	depth := 0
	for i := start - 1; i >= 0; i-- {
		switch text[i] {
		case ')':
			depth++
		case '(':
			if depth > 0 {
				depth--
				continue
			}
			return i + 1, i, true
		default:
			if depth != 0 || !isWordByte(text[i]) || (i > 0 && isWordByte(text[i-1])) {
				continue
			}
			word := strings.ToLower(wordAt(text, i, len(text)))
			switch word {
			case "where", "on":
				// An aggregate FILTER (WHERE ...) chooses the rows one
				// aggregate counts, not the rows the relation reads.
				if open := openingParen(text, i); open >= 0 {
					if before, _ := wordBefore(text, open); before == "filter" {
						return 0, -1, false
					}
				}
				return i + len(word), -1, true
			case "and", "or", "not":
			case "select", "from", "join", "when", "then", "else", "case", "having", "group", "order", "limit", "union", "with":
				return 0, -1, false
			}
		}
	}
	return 0, -1, false
}

// clauseEnd scans right from end at the predicate's own depth to the word that
// ends the clause, the ")" that closes the enclosing group, or the end of text.
func clauseEnd(text string, end int) (right, closeAt int) {
	depth := 0
	for i := end; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i, i
			}
			depth--
		default:
			if depth == 0 && isWordStart(text, i) {
				word := wordAt(text, i, len(text))
				if _, ends := clauseEndWords[strings.ToLower(word)]; ends {
					return i, -1
				}
				i += len(word) - 1
			}
		}
	}
	return len(text), -1
}

// hasDepthZeroOr reports an OR at depth zero of text[lo:hi].
func hasDepthZeroOr(text string, lo, hi int) bool {
	return len((&evaluator{text: text, dead: &[]span{}}).split(lo, hi, "or")) > 1
}

// openingParen returns the index of the innermost "(" before at that is still
// open at at, or -1.
func openingParen(text string, at int) int {
	depth := 0
	for i := at - 1; i >= 0; i-- {
		switch text[i] {
		case ')':
			depth++
		case '(':
			if depth > 0 {
				depth--
				continue
			}
			return i
		}
	}
	return -1
}
