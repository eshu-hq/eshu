// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"slices"
	"testing"
)

// postgresBuiltinAggregates is every built-in aggregate function the
// PostgreSQL 18 documentation lists in section 9.21, "Aggregate Functions"
// (https://www.postgresql.org/docs/18/functions-aggregate.html): Table 9.62
// General-Purpose Aggregate Functions, Table 9.63 Aggregate Functions for
// Statistics, Table 9.64 Ordered-Set Aggregate Functions and Table 9.65
// Hypothetical-Set Aggregate Functions. The repository pins postgres:18;
// the PostgreSQL 17 tables list the same 56 names. GROUPING (Table 9.66) is
// not an aggregate: it is valid only beside a GROUP BY, which is undecided.
var postgresBuiltinAggregates = map[string][]string{
	"general": {
		"any_value", "array_agg", "avg", "bit_and", "bit_or", "bit_xor", "bool_and", "bool_or",
		"count", "every", "json_agg", "json_agg_strict", "json_arrayagg", "json_object_agg",
		"json_object_agg_strict", "json_object_agg_unique", "json_object_agg_unique_strict", "json_objectagg",
		"jsonb_agg", "jsonb_agg_strict", "jsonb_object_agg", "jsonb_object_agg_strict",
		"jsonb_object_agg_unique", "jsonb_object_agg_unique_strict", "max", "min", "range_agg",
		"range_intersect_agg", "string_agg", "sum", "xmlagg",
	},
	"statistics": {
		"corr", "covar_pop", "covar_samp", "regr_avgx", "regr_avgy", "regr_count",
		"regr_intercept", "regr_r2", "regr_slope", "regr_sxx", "regr_sxy", "regr_syy", "stddev",
		"stddev_pop", "stddev_samp", "var_pop", "var_samp", "variance",
	},
	"ordered-set":      {"mode", "percentile_cont", "percentile_disc"},
	"hypothetical-set": {"cume_dist", "dense_rank", "percent_rank", "rank"},
}

// TestOneRowAggregatesAreThePostgresBuiltins fails when oneRowAggregates
// misses a built-in aggregate (a FROM statement calling it would read as rows
// and answer empty) or names a function the documentation does not list.
func TestOneRowAggregatesAreThePostgresBuiltins(t *testing.T) {
	var builtins []string
	for _, names := range postgresBuiltinAggregates {
		builtins = append(builtins, names...)
	}
	if len(builtins) != 56 {
		t.Fatalf("the committed list holds %d aggregates, want the 56 of PostgreSQL 18 section 9.21", len(builtins))
	}
	for _, name := range builtins {
		if !oneRowAggregates[name] {
			t.Errorf("oneRowAggregates misses the built-in aggregate %s", name)
		}
	}
	for name := range oneRowAggregates {
		if !slices.Contains(builtins, name) {
			t.Errorf("oneRowAggregates names %s, which section 9.21 does not list", name)
		}
	}
}

// TestEveryBuiltinAggregateAnswersOneRow is the seeded case per aggregate: an
// ungrouped call over a plain relation is one row, in the call form its table
// takes (WITHIN GROUP for the ordered-set and hypothetical-set aggregates),
// and the same call used as a window (OVER) is undecided.
func TestEveryBuiltinAggregateAnswersOneRow(t *testing.T) {
	for table, names := range postgresBuiltinAggregates {
		for _, name := range names {
			call := name + "(x)"
			if table == "ordered-set" || table == "hypothetical-set" {
				call = name + "(0.5) WITHIN GROUP (ORDER BY x)"
			}
			if got := ClassifyOneRow("SELECT " + call + " FROM t WHERE y = $1"); got != ClassUngroupedAggregate {
				t.Errorf("%s (%s): an ungrouped call is %s, want ungroupedAggregate", name, table, got)
			}
			if table == "ordered-set" {
				continue // an ordered-set aggregate has no window form
			}
			window := name + "(x) OVER (ORDER BY x)"
			if got := ClassifyOneRow("SELECT " + window + " FROM t"); got != ClassUndecided {
				t.Errorf("%s (%s): a window call is %s, want undecided", name, table, got)
			}
		}
	}
}
