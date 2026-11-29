// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"strings"
)

// relationRef is one table, view, or set-returning function a FROM or JOIN
// clause names.
type relationRef struct {
	name       string
	isFunction bool
	// pos is the index of the name in the statement, so a CTE binds only the
	// references inside the span that defines it.
	pos int
}

var (
	fromOrJoin = regexp.MustCompile(`(?i)\b(from|join)\b`)
	identifier = regexp.MustCompile(`^(?i:[a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)`)
	// notFromClause matches a FROM that is not a table list: IS DISTINCT FROM
	// and EXTRACT(field FROM expr).
	notFromClause = regexp.MustCompile(`(?i)\bis\s+(?:not\s+)?distinct\s+from\b|\bextract\s*\(\s*[a-z_]+\s+from\b`)
	// stringFunction opens a TRIM, SUBSTRING, or OVERLAY call, whose argument
	// list may hold a FROM keyword at its own top level.
	stringFunction = regexp.MustCompile(`(?i)\b(?:trim|substring|overlay)\s*\(`)
)

// fromListEnd holds the words that end a FROM list at depth zero. Join words
// (JOIN, ON, USING, LEFT, CROSS, and the like) do not: a comma after a join
// item starts the next item of the same FROM list.
var fromListEnd = map[string]struct{}{
	"where": {}, "group": {}, "order": {}, "limit": {}, "offset": {}, "having": {}, "union": {},
	"intersect": {}, "except": {}, "window": {}, "for": {}, "returning": {}, "set": {}, "values": {},
	"fetch": {},
}

// relationsOf returns the relations a masked statement reads, including every
// item of a comma-separated FROM list, and a problem for each FROM or JOIN item
// it cannot parse. The caller treats a problem as a failure.
func relationsOf(masked string) (refs []relationRef, problems []string) {
	text := blankNonClauseFrom(masked)
	for _, loc := range fromOrJoin.FindAllStringIndex(text, -1) {
		isFrom := strings.EqualFold(text[loc[0]:loc[1]], "from")
		got, problem := parseItems(text, loc[1], isFrom)
		refs = append(refs, got...)
		if problem != "" {
			problems = append(problems, problem)
		}
	}
	return refs, problems
}

// parseItems reads the item at pos and, for a FROM list, every comma-separated
// item after it, past any join items between them.
func parseItems(text string, pos int, list bool) ([]relationRef, string) {
	var refs []relationRef
	for {
		got, end, problem := parseRelationItem(text, pos)
		if problem != "" {
			return refs, problem
		}
		refs = append(refs, got...)
		if !list {
			return refs, ""
		}
		next, ok := nextFromItem(text, end)
		if !ok {
			return refs, ""
		}
		pos = next
	}
}

// parseRelationItem reads one FROM or JOIN item starting at pos and returns the
// relations it names, the index after the item, and a problem when the item is
// neither a name, a function, a parenthesized subquery, nor a parenthesized
// join tree. A parenthesized item that holds no SELECT, VALUES, or WITH is a
// join tree and is read as a nested FROM list.
func parseRelationItem(text string, pos int) ([]relationRef, int, string) {
	i := skipSpaces(text, pos)
	for _, word := range []string{"only", "lateral"} {
		if hasWordAt(text, i, word) {
			i = skipSpaces(text, i+len(word))
		}
	}
	if i >= len(text) {
		return nil, i, "FROM or JOIN with no item"
	}
	if text[i] == '(' {
		closeAt := closeOf(text, i)
		if closeAt < 0 {
			return nil, i, "unbalanced parentheses in a FROM item"
		}
		if hasTopLevelClause(text, i+1, closeAt) {
			return nil, closeAt + 1, ""
		}
		inner, problem := parseItems(text[:closeAt], i+1, true)
		return inner, closeAt + 1, problem
	}
	name := identifier.FindString(text[i:])
	if name == "" {
		return nil, i, "unparseable FROM or JOIN item: " + firstLine(text[i:])
	}
	end := i + len(name)
	isFunction := skipSpaces(text, end) < len(text) && text[skipSpaces(text, end)] == '('
	return []relationRef{{name: strings.ToLower(name), isFunction: isFunction, pos: i}}, end, ""
}

// nextFromItem scans forward from end, past any alias, to the comma that starts
// the next item of the same FROM list. It returns false at the first
// depth-zero word or closing parenthesis that ends the list.
func nextFromItem(text string, end int) (int, bool) {
	depth := 0
	for i := end; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return 0, false
			}
			depth--
		case ';':
			if depth == 0 {
				return 0, false
			}
		case ',':
			if depth == 0 {
				return i + 1, true
			}
		default:
			if depth == 0 && isWordStart(text, i) {
				word := wordAt(text, i, len(text))
				if _, ok := fromListEnd[strings.ToLower(word)]; ok {
					return 0, false
				}
				i += len(word) - 1
			}
		}
	}
	return 0, false
}

func skipSpaces(text string, i int) int {
	for i < len(text) && isSpace(text[i]) {
		i++
	}
	return i
}

func hasWordAt(text string, i int, word string) bool {
	return i+len(word) <= len(text) && strings.EqualFold(text[i:i+len(word)], word) &&
		(i+len(word) == len(text) || !isWordByte(text[i+len(word)]))
}

// blankNonClauseFrom blanks the FROM keyword of IS DISTINCT FROM, EXTRACT, TRIM,
// SUBSTRING, and OVERLAY forms and keeps everything else, parentheses included,
// so depth counting stays right. For TRIM, SUBSTRING, and OVERLAY it blanks only
// the first FROM at the depth of the call's own argument list, so a FROM inside a
// nested subquery stays a real clause. A call whose own list holds a SELECT is
// left alone, which the parser then reports instead of guessing.
func blankNonClauseFrom(masked string) string {
	out := []byte(notFromClause.ReplaceAllStringFunc(masked, func(match string) string {
		at := strings.LastIndex(strings.ToLower(match), "from")
		if at < 0 {
			return match
		}
		return match[:at] + "    " + match[at+4:]
	}))
	for _, loc := range stringFunction.FindAllIndex(out, -1) {
		if at, ok := ownFromKeyword(string(out), loc[1]-1); ok {
			copy(out[at:at+4], "    ")
		}
	}
	return string(out)
}

// ownFromKeyword returns the index of the first FROM word at depth one of the
// parenthesized argument list that opens at open, or false when the list ends
// first or holds a SELECT of its own at that depth.
func ownFromKeyword(text string, open int) (int, bool) {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return 0, false
			}
		default:
			if depth != 1 || !isWordStart(text, i) {
				continue
			}
			word := wordAt(text, i, len(text))
			switch strings.ToLower(word) {
			case "from":
				return i, true
			case "select", "with", "values":
				return 0, false
			}
			i += len(word) - 1
		}
	}
	return 0, false
}

// cteName matches the name a WITH list binds, with or without a column list
// (WITH keys(relative_path, key_order) AS (...), #11805). The column list may
// span lines. The match ends at the parenthesis that opens the CTE body.
var cteName = regexp.MustCompile(`(?i)(?:\bwith\s+(?:recursive\s+)?|,\s*)([a-z_][a-z0-9_]*)` +
	`(?:\s*\(\s*[a-z_][a-z0-9_]*(?:\s*,\s*[a-z_][a-z0-9_]*)*\s*\)\s*|\s+)` +
	`as\s+(?:not\s+)?(?:materialized\s*)?\(`)

// cteScopes returns, per CTE name, the spans in which the name binds the CTE
// and not a relation, and the names that shadow a store. The spans follow
// PostgreSQL visibility. A WITH list binds inside the innermost parenthesized
// span that holds it, or the whole statement for a top-level WITH, so a
// relation of the same name read outside that span is a real read. Without
// RECURSIVE a CTE binds only after its own body closes: its own body and an
// earlier sibling read the real relation of that name. With RECURSIVE every
// CTE of that list binds across the whole list, its own body included.
// RECURSIVE belongs to one WITH list, so a nested list keeps its own rule.
func cteScopes(masked string) (map[string][]span, []string) {
	ctes := map[string][]span{}
	var shadowing []string
	type withList struct {
		scope     span
		start     int
		recursive bool
	}
	var lists []withList
	for _, match := range cteName.FindAllStringSubmatchIndex(masked, -1) {
		name := strings.ToLower(masked[match[2]:match[3]])
		if shadowsStore(name) {
			shadowing = append(shadowing, name)
		}
		scope := enclosingSpan(masked, match[0])
		var list withList
		if masked[match[0]] == ',' {
			// A continuation CTE belongs to the latest WITH list in the same
			// span. A census fragment may hold one with no WITH at all; it is
			// read as non-recursive.
			list = withList{scope: scope, start: match[0]}
			for i := len(lists) - 1; i >= 0; i-- {
				if lists[i].scope == scope {
					list = lists[i]
					break
				}
			}
		} else {
			list = withList{
				scope:     scope,
				start:     match[0],
				recursive: recursiveWith.MatchString(masked[match[0]:match[2]]),
			}
			lists = append(lists, list)
		}
		from := list.start
		if !list.recursive {
			if closeAt := closeOf(masked, match[1]-1); closeAt >= 0 {
				from = closeAt + 1
			}
		}
		ctes[name] = append(ctes[name], span{from, scope.end})
	}
	return ctes, shadowing
}

// enclosingSpan returns the innermost parenthesized span that holds at, or the
// whole text when at is at depth zero. A span whose parenthesis never closes,
// as in a partial census fragment, runs to the end of the text.
func enclosingSpan(text string, at int) span {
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
			if closeAt := closeOf(text, i); closeAt >= 0 {
				return span{i, closeAt + 1}
			}
			return span{i, len(text)}
		}
	}
	return span{0, len(text)}
}

// inScope reports whether pos falls inside one of spans.
func inScope(spans []span, pos int) bool {
	for _, s := range spans {
		if pos >= s.start && pos < s.end {
			return true
		}
	}
	return false
}

var recursiveWith = regexp.MustCompile(`(?i)^with\s+recursive\b`)

// contentStoreRelations are the content tables the schema creates. A CTE whose
// name is one of them shadows the content store; a CTE whose name only starts
// with content_ (the code-topic statement's content_pool) is a local binding.
// TestContentStoreRelationsMatchTheSchema keeps the list equal to the content_
// relations under storage/postgres, so a new content table cannot go unlisted.
var contentStoreRelations = map[string]struct{}{
	"content_entities":                {},
	"content_file_ref_delta_bases":    {},
	"content_file_ref_deltas":         {},
	"content_file_references":         {},
	"content_file_secret_lines":       {},
	"content_file_secret_lines_state": {},
	"content_files":                   {},
	"content_substring_index_state":   {},
}

// shadowsStore reports a CTE name that a reader could take for a store.
func shadowsStore(name string) bool {
	if name == factRecordsTable || isSystemCatalog(name) || strings.HasPrefix(name, "eshu_search_") {
		return true
	}
	if _, ok := contentStoreRelations[name]; ok {
		return true
	}
	if _, ok := relationAliases[name]; ok {
		return true
	}
	_, ok := structuralTables[name]
	return ok
}
