// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lockstore

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type recordingScopeFenceExecutor struct {
	queries []string
	args    [][]any
	err     error
}

func (e *recordingScopeFenceExecutor) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	e.queries = append(e.queries, query)
	e.args = append(e.args, args)
	return nil, e.err
}

func TestSortedUniqueScopeIDsDeduplicatesDropsEmptyAndSortsCByteOrder(t *testing.T) {
	t.Parallel()

	got := SortedUniqueScopeIDs([]string{"scope-b", "", "scope-a", "scope-b", "scope-10", "scope-2"})
	want := []string{"scope-10", "scope-2", "scope-a", "scope-b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SortedUniqueScopeIDs() = %v, want %v", got, want)
	}
	if empty := SortedUniqueScopeIDs([]string{"", ""}); len(empty) != 0 {
		t.Fatalf("SortedUniqueScopeIDs(empty) = %v, want empty slice", empty)
	}
}

func TestAcquireReducerWorkItemScopeFenceExclusiveLocks(t *testing.T) {
	t.Parallel()

	exec := &recordingScopeFenceExecutor{}
	if err := AcquireReducerWorkItemScopeFenceExclusiveLocks(context.Background(), exec, []string{"", ""}); err != nil {
		t.Fatalf("AcquireReducerWorkItemScopeFenceExclusiveLocks(empty) error = %v", err)
	}
	if len(exec.queries) != 0 {
		t.Fatalf("empty scope list issued %d statements, want 0", len(exec.queries))
	}

	if err := AcquireReducerWorkItemScopeFenceExclusiveLocks(
		context.Background(), exec, []string{"scope-z", "scope-a", "scope-z", ""},
	); err != nil {
		t.Fatalf("AcquireReducerWorkItemScopeFenceExclusiveLocks() error = %v", err)
	}
	if len(exec.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(exec.queries))
	}
	for _, want := range []string{
		"ordered_scopes AS MATERIALIZED",
		"unnest($1::text[])",
		`ORDER BY s.scope_id COLLATE "C"`,
		"pg_advisory_xact_lock",
		ReducerWorkItemScopeFenceLockNamespace,
		"FROM ordered_scopes",
	} {
		if !strings.Contains(exec.queries[0], want) {
			t.Fatalf("lock query missing %q:\n%s", want, exec.queries[0])
		}
	}
	wantScopes := []string{"scope-a", "scope-z"}
	if !reflect.DeepEqual(exec.args[0][0], wantScopes) {
		t.Fatalf("locked scopes arg = %#v, want %#v", exec.args[0][0], wantScopes)
	}
}

func TestAcquireReducerWorkItemScopeFenceExclusiveLocksWrapsError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("lock_timeout")
	exec := &recordingScopeFenceExecutor{err: sentinel}
	err := AcquireReducerWorkItemScopeFenceExclusiveLocks(context.Background(), exec, []string{"scope-a"})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}
