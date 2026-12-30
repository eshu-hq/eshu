// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "strings"

// SQL comment-stripping helpers shared by root-package tests. They are pure
// functions over SQL text; the ddl_migration parity guard carries its own
// copies under migrations/ since its move out of the root package (#13610).

// ddlQuotedEnd reports whether s[i] opens a quoted region (a single-quoted
// literal, a double-quoted identifier, or a dollar-quoted body). When one
// does, end is the index just past its closing delimiter, or len(s) when it
// is unterminated. A doubled single quote inside a literal closes one region
// and opens the next at once. It is the one quote scanner the comment
// stripper shares.
func ddlQuotedEnd(s string, i int) (end int, quoted bool) {
	delim := ""
	switch s[i] {
	case '\'', '"':
		delim = s[i : i+1]
	case '$':
		tag, ok := dollarQuoteTag(s, i)
		if !ok {
			return 0, false
		}
		delim = tag
	default:
		return 0, false
	}
	stop := strings.Index(s[i+len(delim):], delim)
	if stop < 0 {
		return len(s), true
	}
	return i + len(delim) + stop + len(delim), true
}

// stripSQLComments blanks "--" line comments and "/* */" block comments,
// keeping newlines so line numbers hold. Quoted regions (see ddlQuotedEnd)
// are skipped whole, so a comment marker or an apostrophe inside one is
// body text. An unterminated quote runs to the end of sql.
func stripSQLComments(sql string) string {
	out := []byte(sql)
	for i := 0; i < len(out); i++ {
		if end, quoted := ddlQuotedEnd(sql, i); quoted {
			i = end - 1
			continue
		}
		switch {
		case out[i] == '-' && i+1 < len(out) && out[i+1] == '-':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(string(out[i+2:]), "*/")
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		}
	}
	return string(out)
}

// dollarQuoteTag reports the dollar-quote tag that opens at s[i], which must
// be '$'. Per the PostgreSQL lexical rules a tag is "$", an optional
// identifier that does not start with a digit and holds no "$", and "$". A
// "$" that continues an identifier (a$$b) or starts a positional parameter
// ($1) opens no dollar quote.
func dollarQuoteTag(s string, i int) (string, bool) {
	if i > 0 && (ddlIdentByte(s[i-1]) || s[i-1] == '$') {
		return "", false
	}
	j := i + 1
	if j < len(s) && ddlIdentByte(s[j]) && (s[j] < '0' || s[j] > '9') {
		for j < len(s) && ddlIdentByte(s[j]) {
			j++
		}
	}
	if j >= len(s) || s[j] != '$' {
		return "", false
	}
	return s[i : j+1], true
}

// ddlIdentByte reports whether b can continue an unquoted identifier,
// apart from '$': a letter, a digit, an underscore, or a non-ASCII byte.
func ddlIdentByte(b byte) bool {
	return b == '_' || b >= 0x80 || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
