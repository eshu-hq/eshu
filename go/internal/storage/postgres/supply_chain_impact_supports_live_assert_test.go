// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
)

// Assertions on the supports table for the live proofs of #10880. Since PR-C2 the
// impact writer stores a finding only in supply_chain_impact_finding_supports and
// writes no finding fact, so "a support exists exactly for each live fact" holds
// only for supports the backfill built from frozen fact rows. The helpers here
// state the two invariants that replace it: what a support set built by the
// writer must equal, and what the backfill's mirror must equal when writer rows
// sit beside the frozen facts.

// supportsLiveRepositories returns the repository ids of the supports of the
// (scope, generation), sorted.
func supportsLiveRepositories(t *testing.T, ctx context.Context, db *sql.DB, scope, generation string) []string {
	t.Helper()
	return supportsLiveQuery(t, ctx, db, `
SELECT repository_id FROM supply_chain_impact_finding_supports
WHERE scope_id = $1 AND generation_id = $2 ORDER BY repository_id`, scope, generation)
}

// supportsLiveAssertWriterRepositories asserts the supports of the (scope,
// generation) name exactly wantRepositories, and that no finding fact exists
// for the pair: a writer pass keeps its findings in supports only, so a finding
// fact here would mean the write stop was bypassed.
func supportsLiveAssertWriterRepositories(t *testing.T, ctx context.Context, db *sql.DB, scope, generation, step string, wantRepositories ...string) {
	t.Helper()
	want := slices.Clone(wantRepositories)
	slices.Sort(want)
	if got := supportsLiveRepositories(t, ctx, db, scope, generation); !slices.Equal(got, want) {
		t.Fatalf("%s: support repositories = %v, want %v", step, got, want)
	}
	if facts := supportsLiveFactIDs(t, ctx, db, scope, generation); len(facts) != 0 {
		t.Fatalf("%s: finding facts = %v, want none: the writer keeps findings in supports only", step, facts)
	}
}

// supportsLiveAssertWriterSet asserts the supports of the (scope, generation)
// are exactly the set of the freshest racing writer: repositories prefix_0 ..
// prefix_(n-1), where n is the largest writer's set size. A replace-set pass
// makes the pair's support set equal to the set of the pass that holds the
// newest write token, and the test hands tokens out in worker order, so the
// survivor is always the largest writer. Any other set (a smaller writer's
// rows, one writer's rows beside another's, or a hole) is a lost update or a
// lock cycle's partial commit. A bare prefix check would not catch a smaller
// survivor, because every writer's set is itself a prefix.
func supportsLiveAssertWriterSet(t *testing.T, ctx context.Context, db *sql.DB, scope, generation, step, prefix string, n int) {
	t.Helper()
	got := supportsLiveRepositories(t, ctx, db, scope, generation)
	want := make([]string, 0, n)
	for j := 0; j < n; j++ {
		want = append(want, fmt.Sprintf("%s%d", prefix, j))
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: support repositories = %v, want the freshest writer's whole set %s0..%s%d", step, got, prefix, prefix, n-1)
	}
	if facts := supportsLiveFactIDs(t, ctx, db, scope, generation); len(facts) != 0 {
		t.Fatalf("%s: finding facts = %v, want none: the writer keeps findings in supports only", step, facts)
	}
}
