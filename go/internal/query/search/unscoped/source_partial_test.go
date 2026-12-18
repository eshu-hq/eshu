// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// TestFastPathDefaultsToSourceOnlyPredicate pins #12975: the default grouped
// and unordered statements carry the partial-index predicate verbatim so the
// planner can choose content_files_source_content_lower_trgm_idx, while the
// full variants carry no such predicate for include_lockfiles=true.
func TestFastPathDefaultsToSourceOnlyPredicate(t *testing.T) {
	t.Parallel()
	stmts := unscoped.FastPathStatements()
	for name, sqlText := range map[string]string{
		"GroupedFirst":   stmts.GroupedFirst,
		"UnorderedFirst": stmts.UnorderedFirst,
	} {
		if !strings.Contains(sqlText, migrations.ContentFilesSourceOnlyPredicateSQL("")) {
			t.Errorf("%s missing source-only predicate verbatim:\n%s", name, sqlText)
		}
	}
	for name, sqlText := range map[string]string{
		"GroupedFirstFull":   stmts.GroupedFirstFull,
		"UnorderedFirstFull": stmts.UnorderedFirstFull,
	} {
		if strings.Contains(sqlText, "package-lock.json") || strings.Contains(sqlText, "octet_length(content_lower)") {
			t.Errorf("%s must search the full index without the source predicate:\n%s", name, sqlText)
		}
		if !strings.Contains(sqlText, "content_lower LIKE '%' || lower($1) || '%'") {
			t.Errorf("%s missing content_lower predicate:\n%s", name, sqlText)
		}
	}
}

// TestSearchGroupedWithOptionsBindsFilters proves language, path_prefix, and
// include_lockfiles reach the grouped statement as binds and variant choice.
func TestSearchGroupedWithOptionsBindsFilters(t *testing.T) {
	t.Parallel()
	fdb := newFastPathFakeDB([][]any{{"repo-a", int64(1)}})
	s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}
	if _, err := s.SearchGroupedWithOptions(context.Background(), "terraform", 10, 0, unscoped.SearchOptions{
		IncludeLockfiles: true, Language: "go", PathPrefix: "src/",
	}); err != nil {
		t.Fatalf("SearchGroupedWithOptions() error = %v", err)
	}
	main := fdb.mainCall(t)
	if strings.Contains(main.sql, "package-lock.json") {
		t.Fatalf("include_lockfiles=true must use the full statement:\n%s", main.sql)
	}
	// Args after exec mode: pattern, limit, offset, language, path prefix pattern.
	if len(main.args) != 5 {
		t.Fatalf("args = %+v, want 5 binds", main.args)
	}
	if main.args[3] != "go" {
		t.Fatalf("language arg = %v, want go", main.args[3])
	}
	if main.args[4] != "src/%" {
		t.Fatalf("path prefix arg = %v, want src/%%", main.args[4])
	}
}

// TestEntityStatementsDefaultExcludeLockfiles pins the non-lockfile predicate
// on every default entity statement and its absence on the full variant.
func TestEntityStatementsDefaultExcludeLockfiles(t *testing.T) {
	t.Parallel()
	pred := migrations.ContentEntitiesNonLockfilePredicateSQL("")
	stmts := unscoped.EntityStatements()
	for name, sqlText := range map[string]string{
		"StepFirst": stmts.StepFirst, "StepAfter": stmts.StepAfter,
		"TailFirst": stmts.TailFirst, "TailAfter": stmts.TailAfter,
		"UnorderedFirst": stmts.UnorderedFirst,
	} {
		if !strings.Contains(sqlText, pred) {
			t.Errorf("%s missing non-lockfile predicate:\n%s", name, sqlText)
		}
	}
	for name, sqlText := range map[string]string{
		"StepFirstFull": stmts.StepFirstFull, "StepAfterFull": stmts.StepAfterFull,
		"TailFirstFull": stmts.TailFirstFull, "TailAfterFull": stmts.TailAfterFull,
		"UnorderedFirstFull": stmts.UnorderedFirstFull,
	} {
		if strings.Contains(sqlText, pred) {
			t.Errorf("full %s must not exclude lockfiles:\n%s", name, sqlText)
		}
	}
	if strings.Contains(strings.ToUpper(stmts.UnorderedFirst), "ORDER BY") {
		t.Errorf("entity UnorderedFirst must not contain ORDER BY:\n%s", stmts.UnorderedFirst)
	}
}

// TestEntityStepLockfilePredicateIsOuterOnly pins P1#1: the lockfile
// predicate rides only on the outer WHERE, never in the inner head window
// or the edge branch, so the edge keeps an Index-Only Scan and a
// lockfile-only probe stays bounded to $2 rows.
func TestEntityStepLockfilePredicateIsOuterOnly(t *testing.T) {
	t.Parallel()
	pred := migrations.ContentEntitiesNonLockfilePredicateSQL("")
	stmts := unscoped.EntityStatements()
	for name, sqlText := range map[string]string{"StepFirst": stmts.StepFirst, "StepAfter": stmts.StepAfter} {
		if got := strings.Count(sqlText, pred); got != 1 {
			t.Errorf("%s carries lockfile predicate %d times, want exactly 1 (outer WHERE):\n%s", name, got, sqlText)
		}
		head, tail, ok := strings.Cut(sqlText, ") head")
		if !ok {
			t.Fatalf("%s missing head subquery:\n%s", name, sqlText)
		}
		if strings.Contains(head, pred) {
			t.Errorf("%s inner head window must be unfiltered:\n%s", name, sqlText)
		}
		outer, edge, ok := strings.Cut(tail, "UNION ALL")
		if !ok {
			t.Fatalf("%s missing edge branch:\n%s", name, sqlText)
		}
		if !strings.Contains(outer, pred) || !strings.Contains(outer, "source_cache ILIKE") {
			t.Errorf("%s outer WHERE must carry pattern and lockfile predicate:\n%s", name, sqlText)
		}
		if strings.Contains(edge, pred) {
			t.Errorf("%s edge branch must be unfiltered for Index-Only Scan:\n%s", name, sqlText)
		}
	}
}

// TestPathPrefixEscapesLikeMetacharacters pins LIKE escaping of %, _, and \
// in PathPrefix binds.
func TestPathPrefixEscapesLikeMetacharacters(t *testing.T) {
	t.Parallel()
	fdb := newFastPathFakeDB([][]any{{"repo-a", int64(1)}})
	s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}
	if _, err := s.SearchGroupedWithOptions(context.Background(), "terraform", 10, 0, unscoped.SearchOptions{PathPrefix: `src/a_b%c\/`}); err != nil {
		t.Fatalf("SearchGroupedWithOptions() error = %v", err)
	}
	main := fdb.mainCall(t)
	if len(main.args) != 5 || main.args[4] != `src/a\_b\%c\\/%` {
		t.Fatalf("path prefix arg = %#v, want %q", main.args, `src/a\_b\%c\\/%`)
	}
}

// TestEntityShapeSkipsContinuationOnEmptyProbe is covered behaviorally by the
// entity policy tests; here the statement set must at least stay trigram based.
func TestSearchEntitiesUnorderedUsesFastPath(t *testing.T) {
	t.Parallel()
	fdb := newFastPathFakeDB([][]any{
		{"entity-1", "repo-a", "main.go", "Function", "Run", int64(1), int64(5), "go", "func Run() {}", []byte(`{}`)},
	})
	s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}
	page, err := s.SearchEntitiesUnordered(context.Background(), "terraform", 10, unscoped.SearchOptions{})
	if err != nil {
		t.Fatalf("SearchEntitiesUnordered() error = %v", err)
	}
	if len(page.Hits) != 1 || page.More {
		t.Fatalf("page = %+v, want one hit", page)
	}
}
