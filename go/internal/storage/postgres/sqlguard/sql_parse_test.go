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

// isEscapeStringStart reports whether the single quote at sql[i] begins a
// PostgreSQL escape string literal (E'...' or e'...'), where backslash escapes
// the next character (for example \' or \\).
func isEscapeStringStart(sql string, i int) bool {
	if i == 0 || (sql[i-1] != 'E' && sql[i-1] != 'e') {
		return false
	}
	if i == 1 {
		return true
	}
	prev := sql[i-2]
	isIdent := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '$'
	return !isIdent
}

// stripSQLComments removes SQL line comments (-- ...) and nested block
// comments (/* ... */) outside single-quoted string literals (including
// PostgreSQL E'...' escape strings). Newlines are preserved so byte offsets
// map back to exact 1-based line numbers, and stripped comment characters are
// replaced with spaces so neighboring tokens never merge.
func stripSQLComments(sql string) string {
	if !strings.Contains(sql, "--") && !strings.Contains(sql, "/*") {
		return sql
	}
	out := make([]byte, len(sql))
	inSingleQuote := false
	inEscapeString := false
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
			if inEscapeString && c == '\\' && i+1 < len(sql) {
				out[i+1] = sql[i+1]
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					out[i+1] = '\''
					i++
					continue
				}
				inSingleQuote = false
				inEscapeString = false
			}
			continue
		}
		if c == '\'' {
			inSingleQuote = true
			inEscapeString = isEscapeStringStart(sql, i)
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
// literals (including PostgreSQL E'...' escape strings) with spaces (preserving
// newlines and quote delimiters). It expects comments to have been stripped
// first via stripSQLComments.
func stripSQLSingleQuotedBodies(sql string) string {
	out := make([]byte, len(sql))
	inSingleQuote := false
	inEscapeString := false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inSingleQuote {
			if inEscapeString && c == '\\' && i+1 < len(sql) {
				out[i] = ' '
				if sql[i+1] == '\n' {
					out[i+1] = '\n'
				} else {
					out[i+1] = ' '
				}
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					out[i] = ' '
					out[i+1] = ' '
					i++
					continue
				}
				inSingleQuote = false
				inEscapeString = false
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
			inEscapeString = isEscapeStringStart(sql, i)
		}
		out[i] = c
	}
	return string(out)
}

// extractSQLSingleQuotedStrings returns the unescaped interior of every
// single-quoted string literal in comment-stripped SQL along with its 1-based
// starting line. Used to inspect dynamic DDL inside EXECUTE '...' and
// EXECUTE format('...', ...) statements.
func extractSQLSingleQuotedStrings(sql string) []sqlStatement {
	var out []sqlStatement
	for i := 0; i < len(sql); i++ {
		if sql[i] != '\'' {
			continue
		}
		escape := isEscapeStringStart(sql, i)
		startLine := 1 + strings.Count(sql[:i], "\n")
		var buf strings.Builder
		i++
		for i < len(sql) {
			c := sql[i]
			if escape && c == '\\' && i+1 < len(sql) {
				buf.WriteByte(sql[i+1])
				i += 2
				continue
			}
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					buf.WriteByte('\'')
					i += 2
					continue
				}
				break
			}
			buf.WriteByte(c)
			i++
		}
		if buf.Len() > 0 {
			out = append(out, sqlStatement{
				text:      buf.String(),
				startLine: startLine,
			})
		}
	}
	return out
}

// splitSQLStatements splits comment-stripped SQL on semicolons outside
// single-quoted literals (including E'...' escape strings), recording each
// non-empty statement's 1-based start line (first non-whitespace character).
func splitSQLStatements(sql string) []sqlStatement {
	var stmts []sqlStatement
	inSingleQuote := false
	inEscapeString := false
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
			if inEscapeString && c == '\\' && i+1 < len(sql) {
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
				inEscapeString = false
			}
			continue
		}
		if c == '\'' {
			inSingleQuote = true
			inEscapeString = isEscapeStringStart(sql, i)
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
		"SELECT '-- keep inside string', '/* also keep */', 'it''s -- fine', E'it\\'s -- still fine'\n" +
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
	if !strings.Contains(got, "'-- keep inside string'") || !strings.Contains(got, "'/* also keep */'") || !strings.Contains(got, `E'it\'s -- still fine'`) {
		t.Fatalf("single-quoted strings were mangled: %q", got)
	}
	if !strings.Contains(got, "FROM fact_records;") {
		t.Fatalf("trailing SQL lost: %q", got)
	}
}

func TestSplitAndExtractSQLHandlesEscapeStrings(t *testing.T) {
	t.Parallel()
	sql := `SELECT E'it\'s; trick'; CREATE INDEX idx ON fact_records ((payload->>'x'));`
	stmts := splitSQLStatements(stripSQLComments(sql))
	if len(stmts) != 2 {
		t.Fatalf("splitSQLStatements count = %d (%v), want 2", len(stmts), stmts)
	}
	if !strings.HasPrefix(stmts[1].text, "CREATE INDEX") {
		t.Fatalf("second statement = %q, want CREATE INDEX", stmts[1].text)
	}
	extracted := extractSQLSingleQuotedStrings(`EXECUTE format('CREATE INDEX ON %I.fact_records ((payload->>''x''))', current_schema());`)
	if len(extracted) != 1 || !strings.Contains(extracted[0].text, `payload->>'x'`) {
		t.Fatalf("extractSQLSingleQuotedStrings = %v, want unescaped CREATE INDEX body", extracted)
	}
}
