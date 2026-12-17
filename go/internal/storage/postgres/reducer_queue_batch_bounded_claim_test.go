// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestClaimBatchQueryStaysBatchBounded is the #7596 item-3 regression guard.
//
// Item 3 flags fact_work_items bloat against the reducer claim's once-a-second
// per-worker poll. The drive shim measured the claim at ~2.3 ms idle and
// ~36 ms over a 4k backlog with fully disjoint SKIP LOCKED row sets: cost
// scales with the candidate set the statement scans before LIMIT. That bound
// only holds while the claim stays batch-bounded — dropping the LIMIT (or
// adding an unbounded one) turns every idle poll into a
// full-candidate scan. This test issues the production ClaimBatch path
// against the query fake and pins the batch bound to the caller's batch size
// ($5), so a future edit cannot silently unbind the poll cost from the batch.
//
// Since #10568 the bound is split across the two lock arms, so the live
// query carries exactly two LIMIT clauses: the reserved arm's constant
// LIMIT 1 (at most one priority-1 row) and the rest arm's
// LIMIT ($5 - reserved take) (the remainder of the batch, falling back to
// the full $5). Both are bounded — the statement still locks at most $5
// rows per poll — and both arms lock-probe the same candidate set the shim
// measured; the reserved arm additionally sorts at most the ready
// priority-1 subset. An unbounded LIMIT anywhere still fails this guard.
func TestClaimBatchQueryStaysBatchBounded(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 17, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: nil},
		},
	}
	q := ReducerQueue{
		database:      db,
		LeaseOwner:    "test",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}

	if _, err := q.ClaimBatch(context.Background(), 5); err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}

	query := db.queries[0].query
	// The query embeds -- explanations that name historical shapes (e.g.
	// "ORDER BY ... LIMIT 1"), so strip line comments before pinning: only
	// live clauses may satisfy or break the bound.
	uncommented := regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(query, "")
	for _, want := range []string{
		// Reserved arm: at most one priority-1 row per batch (#10865:
		// reclaim_rank leads so an expired search-doc hold takes it).
		"ORDER BY ordered_candidate.reclaim_rank ASC, ordered_candidate.updated_at ASC, ordered_candidate.work_item_id ASC\n    LIMIT 1",
		// Gate-boost winner (#12919 PR 3b): at most one boosted row per batch.
		"ORDER BY gate.gate_wait_since ASC NULLS LAST, candidate.updated_at ASC, candidate.work_item_id ASC\n    LIMIT 1",
		// Rest arm: the remainder of the caller's batch, full $5 when empty.
		"LIMIT ($5 - (SELECT COUNT(*) FROM locked_search_doc_reserved))",
	} {
		if !strings.Contains(uncommented, want) {
			t.Fatalf("batch claim query lost its split batch bound %q:\n%s", want, query)
		}
	}
	// The lock tail carries exactly three LIMIT clauses (reserved LIMIT 1 +
	// gate_boost_winner LIMIT 1 + rest LIMIT ($5 - reserved)).
	if limits := regexp.MustCompile(`(?i)\bLIMIT\b`).FindAllString(uncommented, -1); len(limits) != 3 {
		t.Fatalf("batch claim query has %d LIMIT clauses, want 3 (reserved LIMIT 1 + gate_boost_winner LIMIT 1 + rest LIMIT ($5 - reserved)):\n%s", len(limits), query)
	}
	_, lockTail, hasLockTail := strings.Cut(uncommented, "locked_search_doc_reserved AS")
	if !hasLockTail {
		t.Fatalf("batch claim query missing locked_search_doc_reserved:\n%s", query)
	}
	if tailLimits := regexp.MustCompile(`(?i)\bLIMIT\b`).FindAllString(lockTail, -1); len(tailLimits) != 3 {
		t.Fatalf("lock tail has %d LIMIT clauses, want exactly 3 (reserved LIMIT 1 + gate_boost_winner LIMIT 1 + rest LIMIT ($5 - reserved)):\n%s", len(tailLimits), lockTail)
	}
	if got, want := db.queries[0].args[4], 5; got != want {
		t.Fatalf("batch claim $5 = %v, want %v (the caller limit must reach the bound)", got, want)
	}
}

// TestClaimBatchDefaultsNonPositiveLimitToDefaultBatch is the #7596 item-3
// companion guard: the idle-poll cost the shim measured assumes the
// production batch bound, not an unbounded claim. A zero or negative limit
// must fall back to the default batch size (16) rather than reaching the
// query as-is.
func TestClaimBatchDefaultsNonPositiveLimitToDefaultBatch(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 17, 12, 0, 0, 0, time.UTC)
	for _, limit := range []int{0, -3} {
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: nil},
			},
		}
		q := ReducerQueue{
			database:      db,
			LeaseOwner:    "test",
			LeaseDuration: time.Minute,
			Now:           func() time.Time { return now },
		}

		if _, err := q.ClaimBatch(context.Background(), limit); err != nil {
			t.Fatalf("ClaimBatch(%d) error = %v", limit, err)
		}
		if got, want := db.queries[0].args[4], 16; got != want {
			t.Fatalf("ClaimBatch(%d) $5 = %v, want default %v", limit, got, want)
		}
	}
}
