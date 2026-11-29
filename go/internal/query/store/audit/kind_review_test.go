// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded cases from the independent review of #11212 lane 0d. Each statement
// passed the classifier or the kind canary while hiding a kind the read
// selects; the base before 0d failed each closed.

// arraySubqueryShapes hide a kind predicate in the WHERE of a subquery that a
// function call (ARRAY) holds. The subquery's WHERE is a row predicate, not a
// projection of the outer SELECT.
var arraySubqueryShapes = map[string]string{
	"function in the subquery's WHERE": `SELECT ARRAY(SELECT g.payload FROM fact_records g
		WHERE g.fact_kind = 'file' OR starts_with(g.fact_kind, 'reducer_')) AS p`,
	"LIKE in an OR arm of the subquery's WHERE": `SELECT ARRAY(SELECT g.payload FROM fact_records g
		WHERE g.fact_kind = 'file' OR g.fact_kind LIKE 'reducer\_%') AS p`,
	"<> in the subquery's WHERE": `SELECT ARRAY(SELECT g.payload FROM fact_records g
		WHERE g.fact_kind = 'file' OR g.fact_kind <> 'file') AS p`,
	"NOT LIKE in the subquery's WHERE": `SELECT ARRAY(SELECT g.payload FROM fact_records g
		WHERE g.fact_kind = 'file' OR g.fact_kind NOT LIKE 'reducer\_%') AS p`,
}

func TestSubqueryInAFunctionCallIsNotAProjection(t *testing.T) {
	t.Parallel()
	for name, sql := range arraySubqueryShapes {
		used := audit.Classify(audit.Statement{SQL: sql})
		if !slices.ContainsFunc(used.Unresolved, func(reason string) bool { return strings.Contains(reason, "fact_kind") }) {
			t.Errorf("RED %s: a kind predicate in an ARRAY subquery's WHERE passed: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
	// The census has no kind canary behind it, so it must fail closed itself.
	census := audit.ClassifyCensusFragment(arraySubqueryShapes["function in the subquery's WHERE"])
	if !slices.ContainsFunc(census.Unresolved, func(reason string) bool { return strings.Contains(reason, "fact_kind") }) {
		t.Errorf("RED census: a function-argument kind in an ARRAY subquery's WHERE passed: stores %v unresolved %v", census.Stores, census.Unresolved)
	}
	// A restricting LIKE in the subquery's own WHERE resolves for that read.
	used := audit.Classify(audit.Statement{SQL: `SELECT ARRAY(SELECT g.payload FROM fact_records g WHERE g.fact_kind LIKE 'reducer\_%')
		FROM fact_records f WHERE f.fact_kind = 'file'`})
	want := []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer}
	if got := storeSet(used); !slices.Equal(got, want) || len(used.Unresolved) != 0 {
		t.Errorf("GREEN: stores = %v unresolved = %v, want only %v", got, used.Unresolved, want)
	}
}

// filterLikeShape counts a reducer kind in an aggregate FILTER beside a
// collector kind in another FILTER, with no row predicate on fact_kind: the
// read selects every kind, which neither FILTER restricts.
const filterLikeShape = `SELECT count(*) FILTER (WHERE fact_kind = 'file') AS a,
	count(*) FILTER (WHERE fact_kind LIKE 'reducer\_%') AS r
	FROM fact_records WHERE scope_id = $1`

func TestKindCanaryDoesNotReadAFilterWhereAsARowPredicate(t *testing.T) {
	t.Parallel()
	got, err := audit.KindlessFactRecordsAliases(filterLikeShape)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"fact_records"}) {
		t.Fatalf("RED: an aggregate FILTER's kind predicate was read as the ref's row predicate: kindless = %v", got)
	}
	// A FILTER beside a real row predicate keeps the row predicate's kind.
	got, err = audit.KindlessFactRecordsAliases(`SELECT count(*) FILTER (WHERE fact_kind = 'file')
		FROM fact_records WHERE fact_kind = 'file'`)
	if err != nil || len(got) != 0 {
		t.Fatalf("GREEN: a row kind predicate beside a FILTER: kindless = %v err = %v", got, err)
	}
}

// emptyMatchShapes are LIKE patterns that match no registry kind beside a
// sibling alias's kind literal. A pattern that matches nothing names no kind,
// and a %suffix pattern can still match an unregistered reducer_ kind.
var emptyMatchShapes = map[string]string{
	"an empty pattern": `SELECT 1 FROM fact_records a JOIN fact_records b ON TRUE
		WHERE b.fact_kind = 'file' AND a.fact_kind LIKE ''`,
	"a suffix no kind has": `SELECT 1 FROM fact_records a JOIN fact_records b ON TRUE
		WHERE b.fact_kind = 'file' AND a.fact_kind LIKE '%zz_no_such_suffix'`,
}

func TestLikeMatchingNoRegistryKindStaysUnresolved(t *testing.T) {
	t.Parallel()
	for name, sql := range emptyMatchShapes {
		used := audit.Classify(audit.Statement{SQL: sql})
		if !slices.ContainsFunc(used.Unresolved, func(reason string) bool { return strings.Contains(reason, "fact_kind") }) {
			t.Errorf("RED %s: a LIKE matching no registry kind passed: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
		got, err := audit.KindlessFactRecordsAliases(sql)
		if err != nil || !slices.Equal(got, []string{"a"}) {
			t.Errorf("RED %s: the canary accepted alias a: kindless = %v err = %v", name, got, err)
		}
	}
}
