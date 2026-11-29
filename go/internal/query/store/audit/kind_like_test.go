// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for a fact_kind LIKE or NOT LIKE row predicate (#11212 lane
// 0d). A pattern written as a conjunct that restricts rows resolves to the
// kinds of the closed fact-kind registry it selects, when its literal prefix
// (the characters before the first wildcard) alone decides which side of the
// reducer_ boundary each selected kind falls on. Any other pattern or position
// stays unresolved.

func TestPrefixLikeResolvesAgainstTheRegistry(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		sql  string
		want []string
	}{
		"NOT LIKE the reducer prefix": {
			sql:  `SELECT 1 FROM fact_records WHERE is_tombstone = FALSE AND fact_kind NOT LIKE 'reducer\_%'`,
			want: []string{audit.StoreFactRecordsCollector},
		},
		"LIKE the reducer prefix": {
			sql:  `SELECT 1 FROM fact_records f WHERE f.fact_kind LIKE 'reducer\_%' AND f.is_tombstone = FALSE`,
			want: []string{audit.StoreFactRecordsReducer},
		},
		"NOT LIKE a longer reducer prefix": {
			sql:  `SELECT 1 FROM fact_records WHERE fact_kind NOT LIKE 'reducer\_package%'`,
			want: []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer},
		},
		"LIKE with an inner wildcard": {
			sql:  `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'work_item.%link'`,
			want: []string{audit.StoreFactRecordsCollector},
		},
		"LIKE a collector family prefix": {
			sql:  `SELECT 1 FROM fact_records WHERE (fact_kind LIKE 'work_item.%') AND scope_id = $1`,
			want: []string{audit.StoreFactRecordsCollector},
		},
		"NOT LIKE a collector family prefix": {
			sql:  `SELECT 1 FROM fact_records WHERE fact_kind NOT LIKE 'work_item.%'`,
			want: []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer},
		},
	}
	for name, tc := range cases {
		used := audit.Classify(audit.Statement{SQL: tc.sql, Args: []any{"s"}})
		if got := storeSet(used); !slices.Equal(got, tc.want) || len(used.Unresolved) != 0 {
			t.Errorf("%s: stores = %v unresolved = %v, want only %v", name, got, used.Unresolved, tc.want)
		}
	}
}

func TestUnresolvableLikeStaysUnresolved(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"an arm of an OR":              `SELECT 1 FROM fact_records WHERE fact_kind = 'file' OR fact_kind LIKE 'reducer\_%'`,
		"the operand of NOT":           `SELECT 1 FROM fact_records WHERE NOT fact_kind LIKE 'reducer\_%'`,
		"a negated group":              `SELECT 1 FROM fact_records WHERE scope_id = $1 AND NOT (fact_kind LIKE 'reducer\_%')`,
		"a truth test of the result":   `SELECT 1 FROM fact_records WHERE (fact_kind LIKE 'reducer\_%') IS NOT TRUE`,
		"an ambiguous prefix":          `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'red%'`,
		"an unescaped underscore":      `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'reducer_%'`,
		"a leading wildcard":           `SELECT 1 FROM fact_records WHERE fact_kind LIKE '%_finding'`,
		"a wildcard inside the prefix": `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'r_ducer\_%'`,
		"an ESCAPE clause":             `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'reducer\_%' ESCAPE ''`,
		"a prefix no kind has":         `SELECT 1 FROM fact_records WHERE fact_kind LIKE 'zz_no_such_family.%'`,
		"a bind pattern":               `SELECT 1 FROM fact_records WHERE fact_kind LIKE $1`,
		"an escape-string literal":     `SELECT 1 FROM fact_records WHERE fact_kind LIKE E'reducer\\_%'`,
		"NOT LIKE leaving no kind":     `SELECT 1 FROM fact_records WHERE fact_kind NOT LIKE '%'`,
		"a NOT LIKE in an OR":          `SELECT 1 FROM fact_records WHERE fact_kind = 'file' OR fact_kind NOT LIKE 'reducer\_%'`,
		"a NOT LIKE in a CASE":         `SELECT 1 FROM fact_records WHERE fact_kind = 'file' AND CASE WHEN fact_kind NOT LIKE 'reducer\_%' THEN TRUE END`,
		"a NOT LIKE with an equality":  `SELECT 1 FROM fact_records WHERE fact_kind = 'file' AND fact_kind NOT LIKE 'reducer\_%' OR scope_id = $1`,
	}
	for name, sql := range cases {
		used := audit.Classify(audit.Statement{SQL: sql, Args: []any{"s"}})
		if !slices.ContainsFunc(used.Unresolved, func(reason string) bool { return strings.Contains(reason, "fact_kind") }) {
			t.Errorf("RED %s: an unresolvable LIKE passed: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
}
