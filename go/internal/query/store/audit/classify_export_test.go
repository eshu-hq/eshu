// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ClassifyCensusFragment classifies one SQL literal as the census does: a
// fragment that may be partial and whose binds it cannot see. pins, when
// given, are handed to the census scope, which must not use them.
func ClassifyCensusFragment(sql string, pins ...KindFreeRead) Used {
	scope := censusScope{census: true}
	for _, pin := range pins {
		scope.kindFree = append(scope.kindFree, pin.pin)
	}
	used := Used{Stores: map[string]string{}}
	classifyOne(Statement{SQL: sql}, scope, &used)
	return used
}

// KindFreeRead is a pinned kind-free read, for the seeded tests and the kind
// canary.
type KindFreeRead struct{ pin kindFreeRead }

// NewKindFreeRead builds a pin for a seeded test.
func NewKindFreeRead(statement, alias, reason string) KindFreeRead {
	return KindFreeRead{kindFreeRead{statement: statement, alias: alias, reason: reason}}
}

// KindFreeReads returns the package's pinned kind-free reads.
func KindFreeReads() []KindFreeRead {
	out := make([]KindFreeRead, 0, len(kindFreeReads))
	for _, pin := range kindFreeReads {
		out = append(out, KindFreeRead{pin})
	}
	return out
}

// Alias is the fact_records alias the pin accepts.
func (r KindFreeRead) Alias() string { return r.pin.alias }

// Statement is the pin's normalized statement fragment.
func (r KindFreeRead) Statement() string { return r.pin.statement }

// AppliedTo reports whether classifying statement with this pin alone reads
// every kind: the evidence of both fact_records tokens is exactly the
// statement's first line and the every-kind marker. A kind value or bind that
// merely ends with the marker text does not match.
// The kind canary accepts a pinned alias only where the pin really applied, so
// a statement whose sibling alias or subquery names a kind, which the
// classifier attributes to that kind alone, keeps its kindless alias flagged.
func (r KindFreeRead) AppliedTo(statement Statement) bool {
	used := ClassifyWithKindFreeReads([]KindFreeRead{r}, statement)
	want := firstLine(statement.SQL) + everyKindEvidence
	return used.Stores[StoreFactRecordsCollector] == want && used.Stores[StoreFactRecordsReducer] == want
}

// ClassifyWithKindFreeReads is Classify with pins in place of kindFreeReads.
func ClassifyWithKindFreeReads(pins []KindFreeRead, statements ...Statement) Used {
	scope := censusScope{}
	for _, pin := range pins {
		scope.kindFree = append(scope.kindFree, pin.pin)
	}
	used := Used{Stores: map[string]string{}}
	for _, statement := range statements {
		classifyOne(statement, scope, &used)
	}
	return used
}

// ClassifierArgsView renders args the way Classify reads them for sql: the
// argument count, then for each bind factKinds resolves against args (kindBinds)
// its index and the string values stringsOf extracts, or a marker when the
// argument is missing or stringsOf cannot read it. factKinds is the only reader
// of a statement's arguments, so two argument lists with one view classify sql
// alike whatever else differs between them (a timestamp, a page offset, a
// repository id). The test-side Classify cache (classify_memo_test.go) keys on
// it.
func ClassifierArgsView(sql string, args []any) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(len(args)))
	for _, index := range kindBinds(sql) {
		b.WriteString("|$" + strconv.Itoa(index))
		if index > len(args) {
			b.WriteString("=missing")
			continue
		}
		values, ok := stringsOf(args[index-1])
		if !ok {
			b.WriteString("=unreadable")
			continue
		}
		b.WriteString("=" + strconv.Itoa(len(values)))
		for _, value := range values {
			b.WriteString(":" + strconv.Quote(value))
		}
	}
	return b.String()
}

// kindBindMarker prefixes the marker argument kindBinds passes for each bind.
const kindBindMarker = "\x00kind bind $"

// kindBindsBySQL caches kindBinds by SQL text; the result depends only on it.
var kindBindsBySQL sync.Map // string -> []int

// kindBinds returns, sorted, the bind indexes factKinds resolves against the
// arguments of a recorded statement with this SQL text. It prepares the text
// as classifyOne does and runs factKinds itself over one marker argument per
// bind the text names, so the set follows factKinds when it changes. A text
// classifyOne fails before factKinds (scrub or deadSpans) reads no argument.
func kindBinds(sql string) []int {
	if cached, ok := kindBindsBySQL.Load(sql); ok {
		return cached.([]int)
	}
	var out []int
	if clean, masked, err := scrub(sql); err == nil {
		if dead, err := deadSpans(masked); err == nil {
			clean, masked = blankSpans(clean, dead), blankSpans(masked, dead)
			highest := 0
			for _, match := range bindItem.FindAllStringSubmatch(sql, -1) {
				if n, err := strconv.Atoi(match[1]); err == nil && n > highest {
					highest = min(n, 1<<16)
				}
			}
			markers := make([]any, highest)
			for i := range markers {
				markers[i] = kindBindMarker + strconv.Itoa(i+1)
			}
			kinds, _ := factKinds(clean, masked, markers, false)
			for _, kind := range kinds {
				if index, ok := strings.CutPrefix(kind, kindBindMarker); ok {
					if n, err := strconv.Atoi(index); err == nil {
						out = append(out, n)
					}
				}
			}
			sort.Ints(out)
		}
	}
	kindBindsBySQL.Store(sql, out)
	return out
}
