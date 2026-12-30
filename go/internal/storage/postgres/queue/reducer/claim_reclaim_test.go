// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

func TestProjectorQueueClaimIncludesExpiredLeaseReclaimPredicates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		Adapt: func(destCount int, row []any) []any { return fixtures.PadQueueFakeRow(row, destCount) },
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"scope-123",
					"git",
					"repository",
					"",
					"",
					false,
					"git",
					"repo-123",
					"generation-456",
					1,
					0,
					0,
					0,
					time.Date(2026, time.April, 12, 10, 0, 0, 0, time.UTC),
					time.Date(2026, time.April, 12, 10, 5, 0, 0, time.UTC),
					"pending",
					"snapshot",
					"",
					[]byte(`{"repo_id":"repository:r_test"}`),
					"projector_scope-123_generation-456",
				}},
			},
		},
	}

	queue := projectorqueue.NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.Now = func() time.Time { return now }

	if _, ok, err := queue.Claim(context.Background()); err != nil {
		t.Fatalf("Claim() error = %v, want nil", err)
	} else if !ok {
		t.Fatal("Claim() ok = false, want true")
	}

	query := db.Queries[0].Query
	for _, want := range []string{
		"status IN ('pending', 'retrying', 'claimed', 'running')",
		"same.claim_until IS NULL OR same.claim_until <= $1",
		"same.visible_at IS NULL OR same.visible_at <= $1",
		"live_projector_leases AS MATERIALIZED (",
		"live.status IN ('claimed', 'running')",
		"live.claim_until > $1",
		"projector_source_inflight AS MATERIALIZED (",
		"projector_pool_work AS MATERIALIZED (",
		"projector_marked_hold_floor AS MATERIALIZED (",
		"projector_full_hold_floor AS MATERIALIZED (",
		"oldest_ready_projector_work AS MATERIALIZED (",
		"NOT EXISTS (",
		"FROM live_projector_leases AS inflight",
		"inflight.scope_id = work.scope_id",
		"reclaimed_stale_projector_duplicates AS (",
		"status = 'retrying'",
		"FROM live_projector_leases AS live",
		"live.scope_id = stale.scope_id",
		"superseded_stale_projector_generations AS (",
		"status = 'superseded'",
		"projector_superseded_by_newer_generation",
		"stale_generation.generation_id = stale.generation_id",
		"newer_generation.scope_id = stale.scope_id",
		"newer_generation.generation_id = newer.generation_id",
		"newer.scope_id = stale.scope_id",
		"newer.status IN ('pending', 'retrying', 'claimed', 'running', 'succeeded', 'failed', 'dead_letter', 'superseded')",
		"(newer_generation.ingested_at, newer_generation.generation_id) >",
		"RETURNING stale.work_item_id, stale.generation_id",
		"superseded_stale_scope_generations AS (",
		"FROM superseded_stale_projector_generations AS stale",
		"generation.status IN ('pending', 'failed')",
		"FROM supersedable_projector_generations AS supersedable",
		"supersedable.work_item_id = work.work_item_id",
		// #7108: every maintenance branch locks first without waiting.
		"JOIN locked_stale_scope_generations AS locked_generation",
		"FROM locked_stale_projector_generations AS locked",
		"FROM locked_stale_projector_duplicates AS locked",
		"FROM locked_claim_siblings AS locked",
		"FROM superseded_stale_projector_generations AS superseded_same",
		"superseded_same.work_item_id = same.work_item_id",
		"reclaimed_claim_siblings AS (",
		"FROM claimed",
		"stale.scope_id = claimed.scope_id",
		"stale.work_item_id <> claimed.work_item_id",
		"projector_stale_scope_reclaim",
		"SELECT DISTINCT ON (same.scope_id)",
		"same.status IN ('claimed', 'running') AND same.claim_until <= $1 THEN 0",
		"same.stage = 'projector'",
		"same.status IN ('pending', 'retrying', 'claimed', 'running')",
		"ORDER BY same.scope_id, same.reclaim_rank, same.updated_at ASC, same.work_item_id ASC",
		"FROM oldest_ready_projector_work AS work",
		"prior_generation.generation_id <> claimed.generation_id",
		"FOR UPDATE OF work SKIP LOCKED",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing %q:\n%s", want, query)
		}
	}
	// Count occurrences: a single substring hit must not satisfy all four lock
	// CTEs (#7108). Three lock CTEs lock rows "OF stale" (duplicates,
	// work rows, siblings) and one locks the generation row.
	for lock, min := range map[string]int{
		"FOR NO KEY UPDATE OF stale SKIP LOCKED":            3,
		"FOR NO KEY UPDATE OF stale_generation SKIP LOCKED": 1,
	} {
		if got := strings.Count(query, lock); got < min {
			t.Fatalf("claim query has %d x %q, want at least %d", got, lock, min)
		}
	}
}

// TestProjectorQueueClaimFencesTheScope pins the #7115 scope claim fence. The
// candidate pool stays MATERIALIZED for plan shape: without it the planner
// inlines the pool into one join tree. Correctness does not depend on it,
// since EvalPlanQual keeps unlocked pool columns at their snapshot values
// either way (the MATERIALIZED mutation passes every live test). The lock
// step must lock the work row and then the scope's
// projector_scope_claim_fences row, both SKIP
// LOCKED, and join on fence equality so a scope another claimer bumped after
// the snapshot drops out. LockRows takes row locks in locking-clause order,
// so FOR UPDATE OF work must come first: a busy work row then leaves the
// fence row unlocked (TestProjectorClaimLeavesFenceUnlockedWhenWorkRowBusy
// kills the swapped order). The lock step reads the pool through a subquery
// sorted on the claim-order keys, so the planner nested-loops the probes in
// order and stops at the first lockable row; measured at 2k and 20k scopes,
// it probes one pool row instead of all of them. The claim must bump the
// fence it locked.
func TestProjectorQueueClaimFencesTheScope(t *testing.T) {
	t.Parallel()

	query := projectorqueue.ClaimProjectorWorkQuery
	for _, want := range []string{
		"candidate_pool AS MATERIALIZED (",
		"JOIN projector_scope_claim_fences AS scoped_fence",
		"scoped_fence.fence AS snapshot_fence",
		"FROM (\n        SELECT *\n        FROM candidate_pool\n        ORDER BY\n          reclaim_rank,\n          projector_source_inflight_count ASC,\n          projector_source_fair_rank ASC,\n          updated_at ASC,\n          work_item_id ASC\n    ) AS pool",
		"JOIN projector_scope_claim_fences AS claim_fence",
		"claim_fence.scope_id = pool.scope_id",
		"AND claim_fence.fence = pool.snapshot_fence",
		"FOR UPDATE OF work SKIP LOCKED\n    FOR NO KEY UPDATE OF claim_fence SKIP LOCKED",
		"claimed_scope_fence AS (",
		"UPDATE projector_scope_claim_fences AS fenced_scope",
		"SET fence = fenced_scope.fence + 1",
		"fenced_scope.scope_id = claimed.scope_id",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing %q:\n%s", want, query)
		}
	}
	// The lock step repeats the row-self predicates on the locked work row so
	// its EvalPlanQual recheck drops a row claimed after the snapshot (#7108).
	lockStep := query[strings.Index(query, "candidate AS ("):strings.Index(query, "claimed AS (")]
	for _, want := range []string{
		"work.status IN ('pending', 'retrying', 'claimed', 'running')",
		"(work.visible_at IS NULL OR work.visible_at <= $1)",
		"(work.claim_until IS NULL OR work.claim_until <= $1)",
	} {
		if !strings.Contains(lockStep, want) {
			t.Fatalf("claim lock step missing row-self predicate %q:\n%s", want, lockStep)
		}
	}
	for _, order := range [][2]string{
		{"candidate_pool AS MATERIALIZED (", "candidate AS ("},
		{"claimed AS (", "claimed_scope_fence AS ("},
	} {
		if strings.Index(query, order[0]) > strings.Index(query, order[1]) {
			t.Fatalf("claim query has %q after %q", order[0], order[1])
		}
	}
}

// TestProjectorQueueClaimNeverLocksIngestionScopes is the #7115 anti-regression
// guard. A row lock on ingestion_scopes can wait even under SKIP LOCKED,
// because FK child inserts KEY SHARE that row and LockRows then walks its
// update chain with a blocking wait; that deadlocked the claim against Ack.
// Every locking clause must name its relation, and none may name an
// ingestion_scopes alias.
func TestProjectorQueueClaimNeverLocksIngestionScopes(t *testing.T) {
	t.Parallel()

	query := projectorqueue.ClaimProjectorWorkQuery
	for _, forbidden := range []string{"projector_claim_fence", "ingestion_scopes AS claim_scope"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("claim query contains forbidden %q:\n%s", forbidden, query)
		}
	}
	// Scan SQL only: comments may quote locking clauses.
	query = regexp.MustCompile(`--[^\n]*`).ReplaceAllString(query, "")
	scopeAliases := map[string]bool{"ingestion_scopes": true}
	for _, match := range regexp.MustCompile(`ingestion_scopes\s+AS\s+(\w+)`).FindAllStringSubmatch(query, -1) {
		scopeAliases[match[1]] = true
	}
	lockClause := regexp.MustCompile(`FOR\s+(UPDATE|NO\s+KEY\s+UPDATE|SHARE|KEY\s+SHARE)\b(\s+OF\s+(\w+))?`)
	clauses := lockClause.FindAllStringSubmatch(query, -1)
	if len(clauses) == 0 {
		t.Fatal("claim query has no locking clauses; the guard would be vacuous")
	}
	for _, clause := range clauses {
		if clause[3] == "" {
			t.Fatalf("locking clause %q names no relation, so it would lock every joined table", clause[0])
		}
		if scopeAliases[clause[3]] {
			t.Fatalf("locking clause %q locks ingestion_scopes (aliases %v)", clause[0], scopeAliases)
		}
	}
}

func TestProjectorQueueClaimScopesBySourceSystem(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 18, 23, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		Adapt: func(destCount int, row []any) []any { return fixtures.PadQueueFakeRow(row, destCount) },
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"scope-123",
					"git",
					"repository",
					"",
					"",
					false,
					"git",
					"repo-123",
					"generation-456",
					1,
					0,
					0,
					0,
					time.Date(2026, time.May, 18, 22, 0, 0, 0, time.UTC),
					time.Date(2026, time.May, 18, 22, 5, 0, 0, time.UTC),
					"pending",
					"snapshot",
					"",
					[]byte(`{"repo_id":"repository:r_test"}`),
					"projector_scope-123_generation-456",
				}},
			},
		},
	}

	queue := projectorqueue.NewProjectorQueue(db, "bootstrap-index", time.Minute).
		WithClaimSourceSystem("git")
	queue.Now = func() time.Time { return now }

	if _, ok, err := queue.Claim(context.Background()); err != nil {
		t.Fatalf("Claim() error = %v, want nil", err)
	} else if !ok {
		t.Fatal("Claim() ok = false, want true")
	}

	// #11015: Claim issues the claim statement plus the terminal-wait probe
	// for parked generation_active waits on superseded generations (zero
	// rows parked here).
	if got, want := len(db.Queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if got, want := db.Queries[1].Query, reducerqueue.TerminalGenerationActiveWaitKeysQuery; got != want {
		t.Fatalf("second query = %q, want the terminal generation wait probe", got)
	}
	query := db.Queries[0].Query
	for _, want := range []string{
		"$4 = ''",
		"JOIN ingestion_scopes AS candidate_scope",
		"source_system = $4",
		"candidate_scope.scope_id = work.scope_id",
		"SELECT DISTINCT ON (same.scope_id)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing source-system filter %q:\n%s", want, query)
		}
	}
	if got, want := db.Queries[0].Args[3], "git"; got != want {
		t.Fatalf("source_system arg = %q, want %q", got, want)
	}
}

func TestReducerQueueClaimIncludesExpiredLeaseReclaimPredicates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		Adapt: func(destCount int, row []any) []any { return fixtures.PadQueueFakeRow(row, destCount) },
		QueryResponses: []fake.Rows{
			{
				Data: [][]any{{
					"reducer_scope-123_generation-456_workload_identity_repo-123_fact-1_20260412110000.000000000_0",
					"scope-123",
					"generation-456",
					"workload_identity",
					1,
					int64(0),
					now,
					now,
					now,
					[]byte(`{"entity_key":"repo-123","reason":"shared follow-up","fact_id":"fact-1","source_system":"git"}`),
				}},
			},
		},
	}

	queue := reducerqueue.NewReducerQueue(db, "reducer-1", time.Minute)
	queue.Now = func() time.Time { return now }

	if _, ok, err := queue.Claim(context.Background()); err != nil {
		t.Fatalf("Claim() error = %v, want nil", err)
	} else if !ok {
		t.Fatal("Claim() ok = false, want true")
	}

	query := db.Queries[0].Query
	for _, want := range []string{
		"status IN ('pending', 'retrying', 'claimed', 'running')",
		"claim_until IS NULL OR claim_until <= $1",
		// #6828: visibility runs on the clock that stamped the row: the $1
		// arm covers app-stamped retry rows and simulated clocks, the
		// pending arm covers trigger-stamped reopened rows on the DB clock.
		"visible_at IS NULL OR visible_at <= $1 OR (status = 'pending' AND visible_at <= clock_timestamp())",
		"NOT EXISTS (",
		// Since #12918 Claim runs the batch statement: the conflict fence
		// reads the once-per-claim live_fence_keys set. It intentionally has
		// no live-only (claim_until > $1) scope: a pending sibling defers to
		// ANY claimed/running holder so an expired holder is reclaimed
		// rather than raced (#4137). Proven by
		// TestReducerClaimReclaimsExpiredHolderBeforeOlderPendingSibling.
		"lfk.conflict_domain = base.conflict_domain",
		"lfk.ckey = base.ckey",
		"lfk.holder_work_item_id = base.work_item_id",
		"AND status IN ('claimed', 'running')",
		"FOR UPDATE OF lock_target SKIP LOCKED",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("claim query missing %q:\n%s", want, query)
		}
	}
}

// claimSortedPoolBlock is the lock step's sorted read of candidate_pool, as
// shipped. The sort-then-probe differential swaps it for the whole-pool read
// the claim shipped with before, deriving that reference from the shipped
// constant so the two texts differ only in this block.
const claimSortedPoolBlock = `    FROM (
        SELECT *
        FROM candidate_pool
        ORDER BY
          reclaim_rank,
          projector_source_inflight_count ASC,
          projector_source_fair_rank ASC,
          updated_at ASC,
          work_item_id ASC
    ) AS pool
`

// sortedPoolRead matches the lock step's subquery read of candidate_pool,
// whatever its inner ORDER BY, so a mutation of that ORDER BY still derives a
// reference and is judged by the differential on its result.
var sortedPoolRead = regexp.MustCompile(`(?s)    FROM \(\n        SELECT \*\n        FROM candidate_pool\n.*?    \) AS pool\n`)

// wholePoolClaimQuery derives the pre-sort-then-probe claim from the shipped
// projectorqueue.ClaimProjectorWorkQuery by replacing only the lock step's pool read. ok is
// false when the shipped query does not read the pool through exactly one
// such subquery.
func wholePoolClaimQuery() (string, bool) {
	if len(sortedPoolRead.FindAllStringIndex(projectorqueue.ClaimProjectorWorkQuery, -1)) != 1 {
		return "", false
	}
	return sortedPoolRead.ReplaceAllString(projectorqueue.ClaimProjectorWorkQuery, "    FROM candidate_pool AS pool\n"), true
}

// TestWholePoolClaimQueryDerivedFromShippedQuery is the hermetic guard for the
// sort-then-probe differential: the reference text must come from the shipped
// constant and differ from it only by the lock step's pool read.
func TestWholePoolClaimQueryDerivedFromShippedQuery(t *testing.T) {
	t.Parallel()

	if strings.Count(projectorqueue.ClaimProjectorWorkQuery, claimSortedPoolBlock) != 1 {
		t.Fatalf("projectorqueue.ClaimProjectorWorkQuery no longer reads the pool through claimSortedPoolBlock:\n%s", projectorqueue.ClaimProjectorWorkQuery)
	}
	whole, ok := wholePoolClaimQuery()
	if !ok {
		t.Fatal("cannot derive the whole-pool reference from projectorqueue.ClaimProjectorWorkQuery; update the differential")
	}
	if whole == projectorqueue.ClaimProjectorWorkQuery {
		t.Fatal("derived whole-pool query equals the shipped query; the differential would compare a query with itself")
	}
	if got, want := len(projectorqueue.ClaimProjectorWorkQuery)-len(whole), len(claimSortedPoolBlock)-len("    FROM candidate_pool AS pool\n"); got != want {
		t.Fatalf("derived query differs from the shipped one by %d bytes, want %d", got, want)
	}
	if !strings.Contains(whole, "    FROM candidate_pool AS pool\n    JOIN fact_work_items AS work") {
		t.Fatalf("derived whole-pool query lost its lock-step join:\n%s", whole)
	}
}
