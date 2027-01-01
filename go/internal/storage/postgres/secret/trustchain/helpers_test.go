// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"sort"
	"strings"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func newTestEvidenceLoader(database *fake.ExecQueryer) EvidenceLoader {
	return NewEvidenceLoader(database, factstore.NewFactStore(database))
}

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

func medianDuration(input []time.Duration) time.Duration {
	values := append([]time.Duration(nil), input...)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return values[len(values)/2]
}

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

func ddlIdentByte(b byte) bool {
	return b == '_' || b >= 0x80 || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
