// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

// BatchSize bounds how many fact rows are sent per unnest statement.
// The unversioned insert binds 17 columns per row, domain_family last at $17;
// the versioned one binds 18, interleaving schema_version at position 6 and
// carrying domain_family at $18. So 1000 rows consumes at most 18000 bind
// parameters, well under Postgres' 65535 parameter ceiling, while keeping each
// statement large enough to amortise round-trip cost. The bound also caps
// per-statement memory and lock footprint for a single scope.
const BatchSize = 1000

// DedupeRowsByFactID collapses rows sharing a fact_id to a single
// row carrying the LAST occurrence's value, reproducing the per-row loop's
// last-write-wins upsert semantics. A single `unnest` INSERT ... ON CONFLICT
// (fact_id) DO UPDATE statement rejects a batch that carries the same conflict
// key twice (Postgres: "ON CONFLICT DO UPDATE command cannot affect row a second
// time"), which would fail the writer and wedge the leased projection intent
// into an infinite retry (the #2809/#2855 failure class). The per-row loop this
// batching replaces issued one statement per row and upserted duplicates
// silently, last write winning; deduping to the last occurrence reproduces that
// exact final `fact_records` state without the poison-pill statement.
func DedupeRowsByFactID[T any](rows []T, factID func(T) string) []T {
	if len(rows) < 2 {
		return rows
	}
	lastIdx := make(map[string]int, len(rows))
	for i, row := range rows {
		lastIdx[factID(row)] = i
	}
	if len(lastIdx) == len(rows) {
		return rows
	}
	out := make([]T, 0, len(lastIdx))
	for i, row := range rows {
		if lastIdx[factID(row)] == i {
			out = append(out, row)
		}
	}
	return out
}
