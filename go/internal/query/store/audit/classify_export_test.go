// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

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
