// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Kind position (#11212 lane 0d). A fact_kind expression the classifier cannot
// name (a function argument, a LIKE or other operator) selects kinds only when
// it restricts rows. In a projection it shapes an output column and selects
// nothing, so it is not a failure. A LIKE or NOT LIKE row predicate whose
// pattern is a literal prefix resolves to the kinds of the closed fact-kind
// registry it selects. Every other position and pattern stays unresolved.

// projectionStopWords end the backward scan of inProjection with false: a
// clause or operator word that puts the expression in a row predicate, a FROM
// list, or a shape the scan does not read.
var projectionStopWords = map[string]struct{}{
	"where": {}, "on": {}, "having": {}, "and": {}, "or": {}, "not": {}, "join": {}, "from": {}, "using": {},
	"in": {}, "is": {}, "between": {}, "like": {}, "ilike": {}, "similar": {}, "any": {}, "some": {}, "all": {},
	"exists": {}, "values": {}, "set": {}, "returning": {}, "limit": {}, "offset": {}, "union": {},
	"intersect": {}, "except": {}, "lateral": {}, "with": {}, "into": {}, "window": {}, "for": {}, "fetch": {},
	"left": {}, "right": {}, "inner": {}, "outer": {}, "cross": {}, "full": {}, "natural": {},
}

// inProjection reports whether the expression at at sits in a SELECT list or an
// ORDER BY or GROUP BY list. It climbs out of the function calls, aggregate
// FILTER clauses and grouping parentheses that hold it, then scans back at that
// depth, past CASE expressions, for the clause word. A grouping parenthesis is
// one no function word or FILTER precedes, as in (f.fact_kind = 'x' AND ...)
// or a window OVER clause: the words outside it decide. A parenthesis whose
// content opens a subquery stops the climb, a function's argument too
// (ARRAY(SELECT ...)), and the scan runs inside it, so a subquery's own WHERE
// is a row predicate. Limit: scrub turns the quotes of a quoted identifier into
// spaces, so a parenthesis inside one reads as SQL; an unbalanced one fails
// closed, and a balanced pair spread over two quoted identifiers could mislead
// the climb.
func inProjection(text string, at int) bool {
	cur := at
	for {
		open := openingParen(text, cur)
		if open >= 0 && !opensSubquery(text, open) {
			word, start := wordBefore(text, open)
			if _, keyword := nonFunctionWords[word]; word == "filter" || (word != "" && !keyword) {
				cur = start
			} else {
				cur = open
			}
			continue
		}
		return projectionClause(text, open+1, cur)
	}
}

// opensSubquery reports whether the parenthesis at open holds a SELECT, FROM,
// WITH, or VALUES at its own depth, which makes it a subquery.
func opensSubquery(text string, open int) bool {
	closeAt := closeOf(text, open)
	if closeAt < 0 {
		closeAt = len(text)
	}
	return hasTopLevelClause(text, open+1, closeAt)
}

// projectionClause scans the words of text[lo:at] backward at depth zero and
// reports whether SELECT or BY comes first. It skips balanced groups, a whole
// CASE ... END before the expression, and the CASE that holds the expression.
func projectionClause(text string, lo, at int) bool {
	depth, pendingCase := 0, 0
	for i := at - 1; i >= lo; i-- {
		switch c := text[i]; {
		case c == ')':
			depth++
		case c == '(':
			if depth == 0 {
				return false
			}
			depth--
		case depth == 0 && isWordByte(c) && (i == 0 || !isWordByte(text[i-1])):
			word := strings.ToLower(wordAt(text, i, len(text)))
			if pendingCase > 0 {
				switch word {
				case "end":
					pendingCase++
				case "case":
					pendingCase--
				}
				continue
			}
			switch word {
			case "select", "by":
				return true
			case "end", "when", "then", "else":
				pendingCase = 1
				continue
			}
			if _, stop := projectionStopWords[word]; stop {
				return false
			}
		}
	}
	return false
}

// wordBefore returns the lower-case word that ends just before the "(" at
// open, with its start, or "" when a non-word byte precedes the parenthesis.
func wordBefore(text string, open int) (string, int) {
	end := lastNonSpace(text, open) + 1
	start := end
	for start > 0 && isWordByte(text[start-1]) {
		start--
	}
	return strings.ToLower(text[start:end]), start
}

// kindColumnStart returns the start of the fact_kind reference at at, moved
// back over an alias qualifier (f.fact_kind).
func kindColumnStart(text string, at int) int {
	start := at
	if dot := lastNonSpace(text, start); dot >= 0 && text[dot] == '.' {
		start = dot
		for start > 0 && isWordByte(text[start-1]) {
			start--
		}
	}
	return start
}

// kindLike matches fact_kind compared with LIKE or NOT LIKE against a plain
// string literal. Group 1 is NOT; the match ends after the opening quote.
var kindLike = regexp.MustCompile(`(?i)\bfact_kind\s+(not\s+)?like\s+'`)

// kindPattern is one fact_kind LIKE or NOT LIKE predicate resolved against the
// registry: the span of the predicate, the alias that qualifies its column (""
// for a bare fact_kind), and the kinds it selects.
type kindPattern struct {
	start, end int
	qualifier  string
	kinds      []string
}

// resolveKindPatterns returns the fact_kind LIKE and NOT LIKE predicates of a
// statement that restrict rows and whose pattern resolves against the
// registry, and a problem for each such row predicate it cannot resolve. clean
// and masked are the scrubbed views of one statement. A LIKE outside a row
// predicate (a projection, an OR arm, a NOT operand) is left to the callers.
func resolveKindPatterns(clean, masked string) (resolved []kindPattern, problems []string) {
	for _, loc := range kindLike.FindAllStringSubmatchIndex(masked, -1) {
		start := kindColumnStart(masked, loc[0])
		quote := loc[1] - 1
		closeAt := strings.IndexByte(clean[quote+1:], '\'')
		if closeAt < 0 {
			continue
		}
		end := quote + 1 + closeAt + 1
		if inProjection(masked, start) || negatedPrefix.MatchString(masked[:start]) || !restrictsRows(masked, start, end) {
			continue
		}
		pattern, negated := clean[quote+1:end-1], loc[2] >= 0
		kinds, ok := patternKinds(pattern, negated, masked[end:])
		if !ok {
			problems = append(problems, "fact_kind LIKE '"+pattern+"' does not resolve to registry kinds on one side of the reducer_ boundary")
			continue
		}
		qualifier := ""
		if start < loc[0] {
			qualifier = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(masked[start:loc[0]]), ".")))
		}
		resolved = append(resolved, kindPattern{start: start, end: end, qualifier: qualifier, kinds: kinds})
	}
	return resolved, problems
}

// patternKinds returns the registry kinds a LIKE (or, when negated, NOT LIKE)
// pattern selects, or false when it carries an ESCAPE clause or its kinds do
// not match what its literal prefix (the characters before the first wildcard)
// decides. The prefix decides each side of the reducer_ boundary: a prefix that
// starts with reducer_ selects only reducer kinds, one that diverges from it
// selects none, and one that is a prefix of reducer_ (red%) decides neither, so
// it can select no kind and still match. The registry must then hold a kind on
// exactly the sides the prefix decides, so a kind missing from the registry
// cannot change the store token.
func patternKinds(pattern string, negated bool, rest string) ([]string, bool) {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rest)), "escape") {
		return nil, false
	}
	matcher, prefix, tail, ok := likeMatcher(pattern)
	if !ok {
		return nil, false
	}
	allReducer := strings.HasPrefix(prefix, reducerKindPrefix)
	noReducer := !allReducer && !strings.HasPrefix(reducerKindPrefix, prefix)
	wantReducer, wantCollector := allReducer, noReducer
	if negated {
		// The complement may hold a collector kind on either side. It holds
		// every reducer kind when the prefix diverges, and some reducer kind
		// unless the pattern is exactly the reducer_ prefix and one %.
		wantReducer, wantCollector = noReducer || prefix != reducerKindPrefix || tail != "%", true
	}
	var kinds []string
	gotReducer, gotCollector := false, false
	for _, kind := range registryKinds() {
		if matcher.MatchString(kind) == negated {
			continue
		}
		kinds = append(kinds, kind)
		if strings.HasPrefix(kind, reducerKindPrefix) {
			gotReducer = true
		} else {
			gotCollector = true
		}
	}
	// A pattern that matches no registry kind names no kind; a %suffix
	// pattern could still match an unregistered reducer_ kind.
	if len(kinds) == 0 || gotReducer != wantReducer || gotCollector != wantCollector {
		return nil, false
	}
	return kinds, true
}

// likeMatcher compiles a LIKE pattern, with the default backslash escape, to an
// anchored regular expression. It also returns the literal prefix before the
// first unescaped % or _, and the pattern text from that wildcard on. A
// trailing lone backslash is not a pattern.
func likeMatcher(pattern string) (*regexp.Regexp, string, string, bool) {
	var expr, prefix strings.Builder
	tail, inPrefix := "", true
	expr.WriteString(`^`)
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '\\':
			if i+1 >= len(pattern) {
				return nil, "", "", false
			}
			i++
			expr.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			if inPrefix {
				prefix.WriteByte(pattern[i])
			}
		case '%', '_':
			if inPrefix {
				inPrefix, tail = false, pattern[i:]
			}
			if c == '%' {
				expr.WriteString(`(?s:.*)`)
			} else {
				expr.WriteString(`(?s:.)`)
			}
		default:
			expr.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			if inPrefix {
				prefix.WriteByte(c)
			}
		}
	}
	expr.WriteString(`$`)
	matcher, err := regexp.Compile(expr.String())
	if err != nil {
		return nil, "", "", false
	}
	return matcher, prefix.String(), tail, true
}

// registryKinds returns the fact kinds of the generated registry, sorted.
var registryKinds = sync.OnceValue(func() []string {
	entries := facts.FactKindRegistry()
	kinds := make([]string, 0, len(entries))
	for _, entry := range entries {
		kinds = append(kinds, entry.Kind)
	}
	sort.Strings(kinds)
	return kinds
})

// coveredBy reports whether the predicate starting at at is one of resolved.
func coveredBy(resolved []kindPattern, at int) bool {
	for _, pattern := range resolved {
		if at >= pattern.start && at < pattern.end {
			return true
		}
	}
	return false
}

// kindOperatorUnattributed reports a kindOperator comparison that the registry
// did not resolve (patterns) and that sits outside a projection.
func kindOperatorUnattributed(masked string, patterns []kindPattern) bool {
	for _, loc := range kindOperator.FindAllStringIndex(masked, -1) {
		if at := kindColumnStart(masked, loc[0]); !coveredBy(patterns, at) && !inProjection(masked, at) {
			return true
		}
	}
	return false
}

// withPatternKinds adds the kinds the resolved LIKE patterns select to kinds,
// sorted and without duplicates.
func withPatternKinds(kinds []string, patterns []kindPattern) []string {
	if len(patterns) == 0 {
		return kinds
	}
	seen := map[string]struct{}{}
	for _, kind := range kinds {
		seen[kind] = struct{}{}
	}
	for _, pattern := range patterns {
		for _, kind := range pattern.kinds {
			if _, ok := seen[kind]; !ok {
				seen[kind] = struct{}{}
				kinds = append(kinds, kind)
			}
		}
	}
	sort.Strings(kinds)
	return kinds
}
