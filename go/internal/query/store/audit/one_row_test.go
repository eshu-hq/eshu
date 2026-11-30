// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestClassifyOneRowReadsTheOutermostBlock holds one seeded case per class and
// per rule that moves a statement out of a class: each statement is what an
// empty PostgreSQL database answers with one row, no row, or an answer the
// classifier will not guess.
func TestClassifyOneRowReadsTheOutermostBlock(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		want audit.OneRowClass
	}{
		// setConfig: the whole statement, a literal or a bind value.
		{`SELECT set_config('jit', 'off', true)`, audit.ClassSetConfig},
		{`SELECT set_config('statement_timeout', $1, true)`, audit.ClassSetConfig},
		{"  select SET_CONFIG ( 'lock_timeout' , $2 , false ) ;", audit.ClassSetConfig},
		// Two calls, or a set_config beside a FROM, is not the whole statement.
		{`SELECT set_config('a', $1, true), set_config('b', $2, true)`, audit.ClassNoFrom},
		{`SELECT set_config('a', $1, true) FROM t`, audit.ClassRows},
		// noFrom: EXISTS, a literal, a scalar subquery, IS DISTINCT FROM.
		{`SELECT EXISTS (SELECT 1 FROM fact_records WHERE fact_kind = 'x' LIMIT 1)`, audit.ClassNoFrom},
		{"SELECT 1", audit.ClassNoFrom},
		{"SELECT (SELECT count(*) FROM t GROUP BY a LIMIT 1) AS n", audit.ClassNoFrom},
		{"SELECT $1 IS DISTINCT FROM $2", audit.ClassNoFrom},
		{"SELECT to_regclass('x.y') IS NOT NULL -- FROM t\n", audit.ClassNoFrom},
		{"SELECT EXTRACT(EPOCH FROM now())", audit.ClassNoFrom},
		// A depth-zero WHERE, LIMIT, or a set-returning call can return no row.
		{"SELECT 1 WHERE false", audit.ClassUndecided},
		{"SELECT 1 LIMIT 0", audit.ClassUndecided},
		{"SELECT unnest($1::text[])", audit.ClassUndecided},
		{"SELECT 1 UNION ALL SELECT 2", audit.ClassUndecided},
		// ungroupedAggregate: an aggregate at the select list, also under a call.
		{"SELECT count(*) FROM fact_records WHERE fact_kind = $1", audit.ClassUngroupedAggregate},
		{"SELECT COALESCE(SUM(n), 0), max(at) FROM t JOIN u ON u.id = t.id", audit.ClassUngroupedAggregate},
		{"WITH x AS (SELECT a FROM t) SELECT count(*) FROM x", audit.ClassUngroupedAggregate},
		{"SELECT count(*) FILTER (WHERE a) FROM t", audit.ClassUngroupedAggregate},
		// Grouped, windowed, limited or offset aggregates are not one row.
		{"SELECT a, count(*) FROM t GROUP BY a", audit.ClassUndecided},
		{"SELECT count(*) OVER () FROM t", audit.ClassUndecided},
		{"SELECT count(*) FROM t HAVING count(*) > 1", audit.ClassUndecided},
		{"SELECT count(*) FROM t OFFSET 1", audit.ClassUndecided},
		{"SELECT count(*), unnest($1::text[]) FROM t", audit.ClassUndecided},
		// WITHIN GROUP is not a clause; a GROUP BY after it still is.
		{"SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY x) FROM t", audit.ClassUngroupedAggregate},
		{"SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY x) FROM t GROUP BY a", audit.ClassUndecided},
		// within is an unreserved keyword: as an alias or a column it is not a
		// WITHIN GROUP, so the GROUP BY after it still counts. A comment
		// between the argument list and WITHIN keeps a real WITHIN GROUP.
		{"SELECT count(*) FROM t within GROUP BY y", audit.ClassUndecided},
		{"SELECT count(*) FROM t AS within GROUP BY y", audit.ClassUndecided},
		{"SELECT count(*) FROM t WHERE a = within GROUP BY y", audit.ClassUndecided},
		// An alias named within after a ")" (a derived table, a FROM function)
		// is followed by GROUP BY, not the "(" a real WITHIN GROUP takes.
		{"SELECT count(*) FROM (SELECT 1 AS y) within GROUP BY y", audit.ClassUndecided},
		{"SELECT count(*) FROM (SELECT 1 AS y) /*c*/ within GROUP BY y", audit.ClassUndecided},
		{"SELECT count(*) FROM generate_series(1,3) within GROUP BY y", audit.ClassUndecided},
		{"SELECT mode()\n\tWITHIN\tGROUP\n (ORDER BY x) FROM t", audit.ClassUngroupedAggregate},
		{"SELECT mode() /* c */ WITHIN GROUP (ORDER BY x) FROM t", audit.ClassUngroupedAggregate},
		// An aggregate only inside a subquery does not make the block one row.
		{"SELECT a, (SELECT count(*) FROM u) FROM t", audit.ClassRows},
		// rows: plain relations, joins, schema-qualified, a CTE that reads rows.
		{"SELECT a FROM t WHERE b = $1 ORDER BY a LIMIT 1", audit.ClassRows},
		{"SELECT a FROM public.t AS x LEFT JOIN u ON u.id = x.id, v", audit.ClassRows},
		{"WITH x AS (SELECT a FROM t) SELECT a FROM x", audit.ClassRows},
		{"WITH RECURSIVE x(a) AS MATERIALIZED (SELECT a FROM t) SELECT a FROM x", audit.ClassRows},
		// A FROM item that can return rows of its own is undecided.
		{"WITH x AS (SELECT count(*) AS n FROM t) SELECT n FROM x", audit.ClassUndecided},
		{"SELECT a FROM (SELECT a FROM t) sub", audit.ClassUndecided},
		{"SELECT k FROM unnest($1::text[]) AS k", audit.ClassUndecided},
		{"SELECT a FROM t CROSS JOIN LATERAL jsonb_array_elements(t.j) e", audit.ClassUndecided},
		// Not a SELECT block, or text the scrubber cannot read.
		{"INSERT INTO t (a) VALUES (1) RETURNING a", audit.ClassUndecided},
		{"VALUES (1)", audit.ClassUndecided},
		{"SELECT 'unterminated", audit.ClassUndecided},
	} {
		if got := audit.ClassifyOneRow(tc.sql); got != tc.want {
			t.Errorf("ClassifyOneRow(%q) = %s, want %s", tc.sql, got, tc.want)
		}
	}
}

// TestOneRowClassesAnswerOneRow pins which classes an empty database answers
// with exactly one row.
func TestOneRowClassesAnswerOneRow(t *testing.T) {
	for class, want := range map[audit.OneRowClass]bool{
		audit.ClassUndecided: false, audit.ClassRows: false,
		audit.ClassSetConfig: true, audit.ClassNoFrom: true, audit.ClassUngroupedAggregate: true,
	} {
		if class.OneRow() != want {
			t.Errorf("%s.OneRow() = %v, want %v", class, class.OneRow(), want)
		}
	}
}
