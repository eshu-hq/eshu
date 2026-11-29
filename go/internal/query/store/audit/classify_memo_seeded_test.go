// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestClassifyCacheMatchesClassify is the seeded pair for the Classify cache
// (classify_memo_test.go). GREEN: on statements that differ only in what the
// classifier cannot see (a timestamp, a StringArray pointer) and in what it
// can (a kind bind), the cache returns exactly what audit.Classify returns,
// one statement or several at a time, and records no mismatch. RED: a cached
// result that a live Classify of a raw-different statement under the same
// key disagrees with is recorded, so a stale entry fails the run.
func TestClassifyCacheMatchesClassify(t *testing.T) {
	const bound = "SELECT payload FROM fact_records WHERE fact_kind = ANY($1) AND observed_at > $2"
	earlier, later := time.Unix(1, 0).UTC(), time.Unix(2, 0).UTC()
	reducer, collector := array.StringArray{"reducer_x"}, array.StringArray{"file"}
	statements := []audit.Statement{
		{SQL: bound, Args: []any{&reducer, earlier}},
		{SQL: bound, Args: []any{&array.StringArray{"reducer_x"}, later}},
		{SQL: bound, Args: []any{&collector, earlier}},
		{SQL: bound, Args: []any{[]string{"file"}, later}},
		{SQL: bound, Args: []any{(*array.StringArray)(nil), earlier}},
		{SQL: bound, Args: []any{&reducer}},
		{SQL: "SELECT 1 FROM content_files WHERE repo_id = $1", Args: []any{"r"}},
	}
	cache := &classifyCache{}
	for _, statement := range statements {
		if got, want := cache.classify(statement), audit.Classify(statement); !reflect.DeepEqual(got, want) {
			t.Errorf("GREEN: the cache classifies %v as %v, Classify as %v", statement.Args, got, want)
		}
	}
	if got, want := cache.classify(statements...), audit.Classify(statements...); !reflect.DeepEqual(got, want) {
		t.Errorf("GREEN: the cache classifies the batch as %v, Classify as %v", got, want)
	}
	if got := cache.problems(); len(got) != 0 {
		t.Errorf("GREEN: the cache recorded mismatches on agreeing statements: %v", got)
	}
	if a, b := cache.classify(statements[0]), cache.classify(statements[2]); reflect.DeepEqual(a, b) {
		t.Errorf("GREEN: a reducer kind bind and a collector kind bind share one cached result %v", a)
	}

	stale := &classifyCache{}
	stale.plant(statements[0], audit.Used{Stores: map[string]string{audit.StoreGraph: "planted"}})
	stale.classify(statements[1])
	if got := stale.problems(); len(got) != 1 {
		t.Errorf("RED: a stale cached result under the key of a raw-different statement recorded %d mismatches, want 1: %v", len(got), got)
	}
}

// TestClassifierArgsViewSeparatesWhatClassifyReads pins the cache key's view
// of the arguments: it keeps every difference factKinds can see at a kind bind
// (a value, an argument stringsOf cannot read such as a nil StringArray, a
// missing one) and drops every argument no kind bind names, in an equality
// bind and in an IN list.
func TestClassifierArgsViewSeparatesWhatClassifyReads(t *testing.T) {
	for _, sql := range []string{
		"SELECT payload FROM fact_records WHERE fact_kind = ANY($1) AND repo_id = $2 AND observed_at > $3",
		"SELECT payload FROM fact_records WHERE fact_kind IN ($1) AND repo_id = $2 AND observed_at > $3",
	} {
		values := array.StringArray{"a"}
		same := [][]any{
			{"a", "r", time.Unix(1, 0)},
			{[]string{"a"}, "other", time.Unix(2, 0)},
			{&values, 7, 7},
			{array.StringArray{"a"}, struct{}{}, nil},
		}
		for _, args := range same[1:] {
			if audit.ClassifierArgsView(sql, args) != audit.ClassifierArgsView(sql, same[0]) {
				t.Errorf("%s: %#v and %#v read alike but have different views", sql, args, same[0])
			}
		}
		different := [][]any{
			{"a"},
			{"b", "r", 1},
			{(*array.StringArray)(nil), "r", 1},
			{&array.StringArray{}, "r", 1},
			{[]string{"a", "b"}, "r", 1},
			{"a,b", "r", 1},
		}
		seen := map[string][]any{audit.ClassifierArgsView(sql, same[0]): same[0]}
		for _, args := range different {
			view := audit.ClassifierArgsView(sql, args)
			if prior, ok := seen[view]; ok {
				t.Errorf("%s: %#v and %#v read differently but share the view %q", sql, args, prior, view)
			}
			seen[view] = args
		}
	}
	const kindless = "SELECT 1 FROM content_files WHERE repo_id = $1"
	if audit.ClassifierArgsView(kindless, []any{"r"}) != audit.ClassifierArgsView(kindless, []any{"s"}) {
		t.Error("a statement with no kind bind keeps its repository argument in the view")
	}
}
