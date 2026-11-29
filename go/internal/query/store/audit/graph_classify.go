// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

// writeClause matches a Cypher clause that writes the graph. The graph read
// port is read-only, so a statement holding one is not a read the audit can
// attribute to an answering store.
var writeClause = regexp.MustCompile(`(?i)\b(create|merge|set|delete|remove|foreach|load\s+csv)\b`)

// ClassifyGraph attributes every graph read to StoreGraph. Every statement sent
// through the graph read port reaches the graph backend, so the attribution
// itself is fixed; what can fail is the statement. It fails closed: a read with
// no Cypher text, a statement with an unterminated string literal, quoted
// identifier, or block comment, and a statement holding a write clause outside
// literals and comments (CREATE, MERGE, SET, DELETE, REMOVE, FOREACH, LOAD CSV)
// land in Unresolved, never dropped. A write word used as a property, a
// parameter, a label, or a map key is not a clause.
func ClassifyGraph(reads ...GraphRead) Used {
	used := Used{Stores: map[string]string{}}
	for _, read := range reads {
		evidence := firstLine(read.Cypher)
		if strings.TrimSpace(read.Cypher) == "" {
			used.Unresolved = append(used.Unresolved, "graph read with no Cypher text")
			continue
		}
		masked, err := maskCypher(read.Cypher)
		if err != nil {
			used.Unresolved = append(used.Unresolved, err.Error()+": "+evidence)
			continue
		}
		if clause := firstWriteClause(masked); clause != "" {
			used.Unresolved = append(used.Unresolved,
				"graph statement holds the write clause "+strings.ToUpper(clause)+", which the read-only graph port must not send: "+evidence)
			continue
		}
		add(&used, StoreGraph, evidence)
	}
	sort.Strings(used.Unresolved)
	return used
}

// firstWriteClause returns the first write clause in masked Cypher text, or "".
// A match preceded by ".", "$" or ":" is a property, parameter, or label, and a
// match followed by ":" is a map key; neither is a clause.
func firstWriteClause(masked string) string {
	for _, span := range writeClause.FindAllStringIndex(masked, -1) {
		if start := span[0]; start > 0 && strings.ContainsRune(".$:", rune(masked[start-1])) {
			continue
		}
		if rest := strings.TrimLeft(masked[span[1]:], " \t\r\n"); strings.HasPrefix(rest, ":") {
			continue
		}
		return masked[span[0]:span[1]]
	}
	return ""
}

// maskCypher blanks string literals, backtick-quoted identifiers, and comments
// with spaces, keeping every offset, so a clause scan reads only Cypher syntax.
// A string literal honors backslash escapes; a quoted identifier escapes a
// backtick by doubling it. An unterminated literal, identifier, or block comment
// is an error.
func maskCypher(text string) (string, error) {
	out := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			out[i] = ' '
		}
	}
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '\'' || c == '"':
			end := i + 1
			for ; end < len(text) && text[end] != c; end++ {
				if text[end] == '\\' {
					end++
				}
			}
			if end >= len(text) {
				return "", errors.New("unterminated Cypher string literal")
			}
			blank(i, end+1)
			i = end + 1
		case c == '`':
			end := i + 1
			for {
				idx := strings.IndexByte(text[end:], '`')
				if idx < 0 {
					return "", errors.New("unterminated Cypher quoted identifier")
				}
				end += idx
				if end+1 < len(text) && text[end+1] == '`' {
					end += 2
					continue
				}
				break
			}
			blank(i, end+1)
			i = end + 1
		case strings.HasPrefix(text[i:], "//"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				end = len(text)
			} else {
				end += i
			}
			blank(i, end)
			i = end
		case strings.HasPrefix(text[i:], "/*"):
			idx := strings.Index(text[i+2:], "*/")
			if idx < 0 {
				return "", errors.New("unterminated Cypher block comment")
			}
			end := i + 2 + idx + 2
			blank(i, end)
			i = end
		default:
			i++
		}
	}
	return string(out), nil
}
