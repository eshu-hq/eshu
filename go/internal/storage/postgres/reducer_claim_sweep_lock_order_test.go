// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// sweepLockStepStart and sweepLockStepEnd bound the lock step of
// supersedeInactiveReducerGenerationsCTE.
const (
	sweepLockStepStart = "superseded_stale_reducer_locked AS ("
	sweepLockStepEnd   = "FOR NO KEY UPDATE OF stale\n),"
)

// TestSupersedeSweepLocksStaleRowsInWorkItemOrder pins the #8205 shape of the
// reducer supersede sweep, derived from the shipped constant: a lock step
// that carries the whole sweep predicate (generation guard and readiness
// gate) plus the #10269 active-generation carrier arm in the same scan,
// sorts on stale.work_item_id COLLATE "C" and takes FOR NO KEY UPDATE OF
// stale, followed by an UPDATE restricted to the locked rows that rechecks
// stage, status, and generation. Since #10863 no claim statement embeds
// it: the standalone periodic sweep composes the bounded SKIP LOCKED form
// from the same builder, keeping the global lock order so concurrent
// sweepers and ordered replays cannot form a lock cycle.
func TestSupersedeSweepLocksStaleRowsInWorkItemOrder(t *testing.T) {
	t.Parallel()
	cte := supersedeInactiveReducerGenerationsCTE
	start, end := strings.Index(cte, sweepLockStepStart), strings.Index(cte, sweepLockStepEnd)
	if start < 0 || end < start {
		t.Fatalf("sweep has no lock step ending %q before its UPDATE:\n%s", sweepLockStepEnd, cte)
	}
	lockStep := cte[start : end+len("FOR NO KEY UPDATE OF stale")]
	if !strings.Contains(lockStep, "AND (("+supersedeInactiveReducerGenerationsPredicate+")") {
		t.Errorf("lock step must carry the whole sweep predicate:\n%s", lockStep)
	}
	for _, want := range []string{
		"stale.generation_id <> scope.active_generation_id",
		"scope.active_generation_id IS NULL",
		"stale_generation.status = 'superseded'",
		"stale.status IN ('pending', 'retrying', 'failed', 'dead_letter')",
	} {
		if !strings.Contains(lockStep, want) {
			t.Errorf("lock step lacks %q", want)
		}
	}
	orders := lockOrderPattern.FindAllStringSubmatch(lockStep, -1)
	if len(orders) != 1 || strings.TrimSpace(orders[0][1]) != `stale.work_item_id COLLATE "C"` {
		t.Errorf("sweep lock order = %q, want exactly stale.work_item_id COLLATE \"C\"", orders)
	}
	if strings.Contains(lockStep, "SKIP LOCKED") || strings.Contains(lockStep, "NOWAIT") {
		t.Errorf("sweep lock step must wait in order, not skip:\n%s", lockStep)
	}
	update := cte[end:]
	for _, want := range []string{
		"WHERE stale.work_item_id = ANY(ARRAY(SELECT work_item_id FROM superseded_stale_reducer_locked))",
		"AND " + supersedeInactiveReducerSweepableStatusSQL,
		"AND stale.generation_id IS DISTINCT FROM scope.active_generation_id",
		"FROM superseded_crossplane_newest_carrier AS carrier",
	} {
		if !strings.Contains(update, want) {
			t.Errorf("sweep UPDATE lacks %q:\n%s", want, update)
		}
	}
	if strings.Contains(cte, "fact_work_item_leases") {
		t.Errorf("sweep CTE still references fact_work_item_leases:\n%s", cte)
	}
	for name, query := range map[string]string{
		"reducerqueue.ClaimReducerWorkBatchQuery": reducerqueue.ClaimReducerWorkBatchQuery,
	} {
		if strings.Contains(query, cte) {
			t.Errorf("%s embeds the ordered supersede sweep again: #10863 keeps cleanup out of the claim", name)
		}
	}
	// The standalone sweep keeps the same ordered lock step and locked-set
	// UPDATE, bounded by LIMIT and multi-sweeper safe via SKIP LOCKED, with
	// the keyset cursor parenthesizing the whole lock-step disjunction so
	// it filters the stale predicate and the carrier arm alike.
	for _, want := range []string{
		"AND ((" + supersedeInactiveReducerGenerationsPredicate + ")",
		`stale.work_item_id COLLATE "C" > $4::text`,
		`ORDER BY stale.work_item_id COLLATE "C"`,
		"LIMIT $3",
		"FOR NO KEY UPDATE OF stale SKIP LOCKED",
		"WHERE stale.work_item_id = ANY(ARRAY(SELECT work_item_id FROM superseded_stale_reducer_locked))",
		"(SELECT count(*) FROM superseded_stale_reducer_locked)",
		`max(work_item_id COLLATE "C") FROM superseded_stale_reducer_locked`,
	} {
		if !strings.Contains(reducerqueue.SupersedeStaleReducerGenerationsQuery, want) {
			t.Errorf("standalone sweep query lacks %q", want)
		}
	}
}
