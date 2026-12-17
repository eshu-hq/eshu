// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
)

// refinalizeFakeDB returns a fake transaction-capable database primed with the
// eight result sets a refinalize reads: the materialized (scope_id,
// generation_id) set, the drain poll's zero live-lease count, the current
// lock_timeout, pass-1 and pass-2 ordered row-lock fence counts, the post-lock
// zero live-lease count, the scope ids the projector re-enqueue returns, and
// the unconditional pre-commit AssertRetirementFenced zero live-lease count.
//
// The generation read returns (scope_id, generation_id, skip_reason,
// is_delta). A two-column pair row is a covered full generation, so it gains
// the empty skip_reason and the false is_delta the production statement
// returns for one; a three-column row gains is_delta false so a test can seed
// a skipped scope; a four-column row is passed through untouched.
func refinalizeFakeDB(pairs [][]any, enqueued [][]any) *fakeBeginnerExecQueryer {
	generationRows := make([][]any, 0, len(pairs))
	for _, row := range pairs {
		row = append([]any{}, row...)
		if len(row) == 2 {
			row = append(row, "")
		}
		if len(row) == 3 {
			row = append(row, false)
		}
		generationRows = append(generationRows, row)
	}
	return &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: generationRows},
				{rows: [][]any{{0}}},
				{rows: [][]any{{"0"}}},
				{rows: [][]any{{int64(0)}}},
				{rows: [][]any{{int64(0)}}},
				{rows: [][]any{{0}}},
				{rows: enqueued},
				{rows: [][]any{{0}}},
			},
		},
	}
}

// TestRecoveryStoreRefinalizeScopeProjectionsAllScopes checks the SQL the
// disaster-recovery rebuild actually sends. The scope predicate has to come out
// of the statement, not be filled with an empty array: `scope_id = ANY('{}')`
// matches nothing, so an all-scopes rebuild would report zero enqueued and look
// like a clean no-op while the graph stayed empty.
func TestRecoveryStoreRefinalizeScopeProjectionsAllScopes(t *testing.T) {
	t.Parallel()

	db := refinalizeFakeDB(
		[][]any{{"scope-1", "gen-1"}, {"scope-2", "gen-2"}},
		[][]any{{"scope-1"}, {"scope-2"}},
	)

	store := NewRecoveryStore(db)
	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)
	result, err := store.RefinalizeScopeProjections(context.Background(), recovery.RefinalizeFilter{
		AllScopes: true,
	}, now)
	if err != nil {
		t.Fatalf("RefinalizeScopeProjections(AllScopes) error = %v, want nil", err)
	}
	if got, want := result.Enqueued, 2; got != want {
		t.Fatalf("result.Enqueued = %d, want %d", got, want)
	}

	if len(db.queries) != 8 {
		t.Fatalf("query count = %d, want 8 (generation read, drain poll, lock timeout read, pass-1 row-lock fence, pass-2 row-lock fence, post-lock recheck, enqueue, pre-commit assertion)", len(db.queries))
	}
	selectQuery := db.queries[0].query
	if strings.Contains(selectQuery, "scope.scope_id = ANY(") {
		t.Fatalf("all-scopes refinalize kept the scope predicate, which matches nothing on an empty array: %s", selectQuery)
	}
	// The selection still covers an active scope through its active generation,
	// and now also a failed scope through its newest failed generation (#7116).
	// Losing either arm silently shrinks the rebuild.
	for _, want := range []string{
		"scope.status = 'active' AND scope.active_generation_id IS NOT NULL",
		"scope.status = 'failed'",
		"g.status <> 'superseded'",
		"newest.status = 'failed'",
	} {
		if !strings.Contains(selectQuery, want) {
			t.Fatalf("all-scopes refinalize selection lost %q: %s", want, selectQuery)
		}
	}
	if got, want := len(db.queries[0].args), 0; got != want {
		t.Fatalf("all-scopes generation read arg count = %d, want %d", got, want)
	}

	assertRefinalizeBindsOneGenerationSet(t, db, []string{"scope-1", "scope-2"}, []string{"gen-1", "gen-2"})
	if !db.committed {
		t.Fatal("refinalize did not commit its transaction")
	}
}

// TestRecoveryStoreRefinalizeScopeProjectionsKeepsScopePredicateWhenScoped is
// the other half of the pair: the explicit-scope path must keep its predicate,
// so a caller naming three scopes never re-projects the whole deployment.
func TestRecoveryStoreRefinalizeScopeProjectionsKeepsScopePredicateWhenScoped(t *testing.T) {
	t.Parallel()

	db := refinalizeFakeDB([][]any{{"scope-1", "gen-1"}}, [][]any{{"scope-1"}})

	store := NewRecoveryStore(db)
	if _, err := store.RefinalizeScopeProjections(context.Background(), recovery.RefinalizeFilter{
		ScopeIDs: []string{"scope-1"},
	}, time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("RefinalizeScopeProjections() error = %v, want nil", err)
	}

	selectQuery := db.queries[0].query
	if !strings.Contains(selectQuery, "scope.scope_id = ANY($1)") {
		t.Fatalf("scoped refinalize lost its scope predicate and would re-project every scope: %s", selectQuery)
	}
	if got, want := len(db.queries[0].args), 1; got != want {
		t.Fatalf("scoped generation read arg count = %d, want %d (scope ids only)", got, want)
	}

	assertRefinalizeBindsOneGenerationSet(t, db, []string{"scope-1"}, []string{"gen-1"})
}

// TestRefinalizeReadsIngestionScopesExactlyOnce is the #4594 review finding: a
// refinalize used to re-derive its (scope_id, generation_id) set inside every
// statement. Postgres runs the transaction at READ COMMITTED, so each of those
// four subqueries got its own snapshot. An ingester activating a new generation
// mid-refinalize could therefore have the enqueue re-project G1 while a later
// reset deleted G2's dedup state -- G1 left deduplicated and never rebuilt, G2
// damaged and never replayed.
//
// The fix is one read at the top of the transaction whose rows every later
// statement binds. This asserts the shape that makes that true, because the
// interleaving itself only shows up against a live database under a concurrent
// activation (TestRefinalizeRebuildResetBindsTheGenerationSetItRead).
func TestRefinalizeReadsIngestionScopesExactlyOnce(t *testing.T) {
	t.Parallel()

	db := refinalizeFakeDB(
		[][]any{{"scope-1", "gen-1"}, {"scope-2", "gen-2"}},
		[][]any{{"scope-1"}, {"scope-2"}},
	)
	db.recordCallOrder = true

	store := NewRecoveryStore(db)
	if _, err := store.RefinalizeScopeProjections(context.Background(), recovery.RefinalizeFilter{
		AllScopes: true,
	}, time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("RefinalizeScopeProjections() error = %v, want nil", err)
	}

	var readers []string
	for _, statement := range refinalizeStatements(db) {
		if strings.Contains(statement, "ingestion_scopes") {
			readers = append(readers, statement)
		}
	}
	if len(readers) != 1 {
		t.Fatalf("%d of the refinalize's statements read ingestion_scopes, want exactly 1; "+
			"every extra read gets its own READ COMMITTED snapshot and can select a generation "+
			"the other statements never saw:\n%s", len(readers), strings.Join(readers, "\n---\n"))
	}
	if len(db.callOrder) == 0 || !strings.HasPrefix(db.callOrder[0], "query:") ||
		!strings.Contains(db.callOrder[0], "ingestion_scopes") {
		t.Fatalf("the ingestion_scopes read is not the first statement in the transaction: %v", db.callOrder)
	}
}

// refinalizeStatements returns captured queries followed by captured execs; it
// does not preserve their interleaved execution order. The six queries are
// generation read, drain poll, lock-timeout read, row-lock fence, post-lock
// recheck, and enqueue.
func refinalizeStatements(db *fakeBeginnerExecQueryer) []string {
	statements := make([]string, 0, len(db.queries)+len(db.execs))
	for _, query := range db.queries {
		statements = append(statements, query.query)
	}
	for _, exec := range db.execs {
		statements = append(statements, exec.query)
	}
	return statements
}

// assertRefinalizeBindsOneGenerationSet checks that both live-lease reads, the
// projector re-enqueue, and all five rebuild-reset statements bind exactly the
// generation set the first statement read.
//
// This replaces an earlier "do all four render the same predicate" assertion.
// Identical predicates were never enough: five statements can render the same
// SQL and still select five different row sets, one per snapshot. Identical
// bound arrays cannot. The drain poll is pinned the same way: a fence watching
// a different set than the retirement guards would be theater.
func assertRefinalizeBindsOneGenerationSet(
	t *testing.T,
	db *fakeBeginnerExecQueryer,
	wantScopeIDs, wantGenerationIDs []string,
) {
	t.Helper()

	if len(db.queries) != 8 {
		t.Fatalf("query count = %d, want 8 (generation read, drain poll, lock timeout read, pass-1 row-lock fence, pass-2 row-lock fence, post-lock recheck, enqueue, pre-commit assertion)", len(db.queries))
	}
	poll := db.queries[1]
	if !strings.Contains(poll.query, "fact_work_items") || !strings.Contains(poll.query, "claim_until > clock_timestamp()") {
		t.Fatalf("the drain poll is not the live-lease count, so the fence watches something "+
			"other than in-flight reducers: %s", poll.query)
	}
	if strings.Contains(poll.query, "ingestion_scopes") {
		t.Fatalf("the drain poll re-reads ingestion_scopes instead of binding the "+
			"generation set already read: %s", poll.query)
	}
	if len(poll.args) != 2 {
		t.Fatalf("drain poll arg count = %d, want 2 (scope ids, generation ids)", len(poll.args))
	}
	assertStringSliceArg(t, "drain poll scope ids", poll.args[0], wantScopeIDs)
	assertStringSliceArg(t, "drain poll generation ids", poll.args[1], wantGenerationIDs)
	for _, idx := range []int{3, 4} {
		rowLockFence := db.queries[idx]
		for _, want := range []string{
			"FROM fact_work_items AS w",
			"w.stage = 'reducer'",
			"w.status NOT IN ('succeeded', 'superseded')",
			`ORDER BY w.work_item_id COLLATE "C"`,
			"FOR NO KEY UPDATE",
		} {
			if !strings.Contains(rowLockFence.query, want) {
				t.Fatalf("row-lock fence query[%d] missing %q:\n%s", idx, want, rowLockFence.query)
			}
		}
		if len(rowLockFence.args) != 2 {
			t.Fatalf("row-lock fence query[%d] arg count = %d, want 2 (scope ids, generation ids)", idx, len(rowLockFence.args))
		}
		assertStringSliceArg(t, fmt.Sprintf("row-lock fence[%d] scope ids", idx), rowLockFence.args[0], wantScopeIDs)
		assertStringSliceArg(t, fmt.Sprintf("row-lock fence[%d] generation ids", idx), rowLockFence.args[1], wantGenerationIDs)
	}
	postLockRecheck := db.queries[5]
	if postLockRecheck.query != poll.query {
		t.Fatalf("post-lock live-lease recheck differs from the drain predicate:\n%s\n---\n%s", poll.query, postLockRecheck.query)
	}
	assertStringSliceArg(t, "post-lock recheck scope ids", postLockRecheck.args[0], wantScopeIDs)
	assertStringSliceArg(t, "post-lock recheck generation ids", postLockRecheck.args[1], wantGenerationIDs)
	enqueue := db.queries[6]
	if strings.Contains(enqueue.query, "ingestion_scopes") {
		t.Fatalf("the projector re-enqueue still reads ingestion_scopes instead of binding the "+
			"generation set already read: %s", enqueue.query)
	}
	if len(enqueue.args) != 3 {
		t.Fatalf("projector re-enqueue arg count = %d, want 3 (timestamp, scope ids, generation ids)", len(enqueue.args))
	}
	assertStringSliceArg(t, "projector re-enqueue scope ids", enqueue.args[1], wantScopeIDs)
	assertStringSliceArg(t, "projector re-enqueue generation ids", enqueue.args[2], wantGenerationIDs)
	preCommitAssert := db.queries[7]
	if preCommitAssert.query != poll.query {
		t.Fatalf("pre-commit live-lease assertion differs from the drain predicate:\n%s\n---\n%s", poll.query, preCommitAssert.query)
	}
	assertStringSliceArg(t, "pre-commit assertion scope ids", preCommitAssert.args[0], wantScopeIDs)
	assertStringSliceArg(t, "pre-commit assertion generation ids", preCommitAssert.args[1], wantGenerationIDs)

	if len(db.execs) != 9 {
		t.Fatalf("lock-timeout plus scope-advisory-lock plus pg_notify plus rebuild-reset statement count = %d, want 9", len(db.execs))
	}
	if !strings.Contains(db.execs[0].query, "set_config('lock_timeout'") {
		t.Fatalf("first post-drain exec does not set the bounded lock timeout: %s", db.execs[0].query)
	}
	if len(db.execs[0].args) != 1 {
		t.Fatalf("lock-timeout setup arg count = %d, want 1", len(db.execs[0].args))
	}
	if !strings.Contains(db.execs[1].query, "pg_advisory_xact_lock") || !strings.Contains(db.execs[1].query, "reducer_work_item_scope_fence") {
		t.Fatalf("second post-drain exec does not acquire per-scope advisory lock: %s", db.execs[1].query)
	}
	if !strings.Contains(db.execs[2].query, "set_config('lock_timeout'") {
		t.Fatalf("third post-drain exec does not restore lock_timeout: %s", db.execs[2].query)
	}
	if !strings.Contains(db.execs[3].query, "pg_notify") {
		t.Fatalf("fourth post-drain exec = %q, want pg_notify wake after projector re-enqueue", db.execs[3].query)
	}
	wantTargets := []string{
		"DELETE FROM fact_work_items",
		"UPDATE shared_projection_intents",
		"DELETE FROM graph_projection_phase_state",
		"DELETE FROM shared_projection_acceptance",
		"UPDATE relationship_generations",
	}
	for i, want := range wantTargets {
		exec := db.execs[i+4]
		if !strings.Contains(exec.query, want) {
			t.Fatalf("rebuild-reset statement %d does not target %q: %s", i, want, exec.query)
		}
		if len(exec.args) != 2 {
			t.Fatalf("rebuild-reset statement %d arg count = %d, want 2 (scope ids, generation ids)",
				i, len(exec.args))
		}
		assertStringSliceArg(t, fmt.Sprintf("rebuild-reset statement %d scope ids", i), exec.args[0], wantScopeIDs)
		assertStringSliceArg(t, fmt.Sprintf("rebuild-reset statement %d generation ids", i), exec.args[1], wantGenerationIDs)
	}
}

// assertStringSliceArg fails unless a bound statement argument is exactly the
// expected string slice.
func assertStringSliceArg(t *testing.T, what string, arg any, want []string) {
	t.Helper()

	got, ok := arg.([]string)
	if !ok {
		t.Fatalf("%s type = %T, want []string", what, arg)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s = %v, want %v; every statement in a refinalize must bind the same generation set", what, got, want)
	}
}
