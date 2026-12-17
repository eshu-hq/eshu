// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"strings"
	"testing"
)

type sqlStatement struct {
	text      string
	startLine int
}

// stripSQLComments removes SQL line comments (-- ...) and nested block
// comments (/* ... */) outside single-quoted string literals. Newlines are
// preserved so byte offsets map back to exact 1-based line numbers, and
// stripped comment characters are replaced with spaces so neighboring tokens
// never merge.
func stripSQLComments(sql string) string {
	if !strings.Contains(sql, "--") && !strings.Contains(sql, "/*") {
		return sql
	}
	out := make([]byte, len(sql))
	inSingleQuote := false
	blockDepth := 0
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if blockDepth > 0 {
			if c == '/' && i+1 < len(sql) && sql[i+1] == '*' {
				blockDepth++
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
			if c == '*' && i+1 < len(sql) && sql[i+1] == '/' {
				blockDepth--
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
			if c == '\n' {
				out[i] = '\n'
			} else {
				out[i] = ' '
			}
			continue
		}
		if inSingleQuote {
			out[i] = c
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					out[i+1] = '\''
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if c == '\'' {
			inSingleQuote = true
			out[i] = c
			continue
		}
		if c == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			out[i] = ' '
			out[i+1] = ' '
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				out[i] = ' '
				i++
			}
			if i < len(sql) {
				out[i] = '\n'
			}
			continue
		}
		if c == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			blockDepth = 1
			out[i] = ' '
			out[i+1] = ' '
			i++
			continue
		}
		out[i] = c
	}
	return string(out)
}

// stripSQLSingleQuotedBodies replaces the interior of single-quoted SQL string
// literals with spaces (preserving newlines and quote delimiters). It expects
// comments to have been stripped first via stripSQLComments.
func stripSQLSingleQuotedBodies(sql string) string {
	out := make([]byte, len(sql))
	inSingleQuote := false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inSingleQuote {
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					out[i] = ' '
					out[i+1] = ' '
					i++
					continue
				}
				inSingleQuote = false
				out[i] = '\''
				continue
			}
			if c == '\n' {
				out[i] = '\n'
			} else {
				out[i] = ' '
			}
			continue
		}
		if c == '\'' {
			inSingleQuote = true
		}
		out[i] = c
	}
	return string(out)
}

// splitSQLStatements splits comment-stripped SQL on semicolons outside
// single-quoted literals, recording each non-empty statement's 1-based start
// line (first non-whitespace character).
func splitSQLStatements(sql string) []sqlStatement {
	var stmts []sqlStatement
	inSingleQuote := false
	start := 0
	flush := func(end int) {
		raw := sql[start:end]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		firstNonWS := start
		for firstNonWS < end && (sql[firstNonWS] == ' ' || sql[firstNonWS] == '\t' || sql[firstNonWS] == '\r' || sql[firstNonWS] == '\n') {
			firstNonWS++
		}
		line := 1 + strings.Count(sql[:firstNonWS], "\n")
		stmts = append(stmts, sqlStatement{
			text:      trimmed,
			startLine: line,
		})
	}
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inSingleQuote {
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if c == '\'' {
			inSingleQuote = true
			continue
		}
		if c == ';' {
			flush(i)
			start = i + 1
		}
	}
	flush(len(sql))
	return stmts
}

func TestStripSQLCommentsPreservesLinesAndStrings(t *testing.T) {
	t.Parallel()
	in := "-- don't break on apostrophe\n" +
		"SELECT '-- keep inside string', '/* also keep */', 'it''s -- fine'\n" +
		"/* outer /* nested comment */ still comment\n" +
		"   LOCK TABLE fact_work_items IN EXCLUSIVE MODE */\n" +
		"FROM fact_records;\n"
	got := stripSQLComments(in)
	if strings.Count(got, "\n") != strings.Count(in, "\n") {
		t.Fatalf("newline count changed: got %d, want %d", strings.Count(got, "\n"), strings.Count(in, "\n"))
	}
	if strings.Contains(got, "LOCK TABLE") {
		t.Fatalf("block comment leaked LOCK TABLE: %q", got)
	}
	if strings.Contains(got, "apostrophe") {
		t.Fatalf("line comment leaked text: %q", got)
	}
	if !strings.Contains(got, "'-- keep inside string'") || !strings.Contains(got, "'/* also keep */'") {
		t.Fatalf("single-quoted strings were mangled: %q", got)
	}
	if !strings.Contains(got, "FROM fact_records;") {
		t.Fatalf("trailing SQL lost: %q", got)
	}
}
