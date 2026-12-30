// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"regexp"
	"strings"
	"testing"
)

var markGuardCommentPattern = regexp.MustCompile(`--[^\n]*`)

// markGuardBranch1Gate is the #7469 branch-1 marker gate: a generation that
// started writing is never supersedable, so its retry can run.
const markGuardBranch1Gate = `      AND stale_generation.status IN ('pending', 'failed')
      AND stale_generation.projection_write_started_at IS NULL
`

// markGuardLockFlag is the #7469 lock-step marker_spared flag: each locked
// generation row carries its lock-time marker truth forward, so the work lock
// step and the oldest-ready subquery agree with what the locks saw.
const markGuardLockFlag = `    SELECT supersedable.work_item_id,
           stale_generation.generation_id AS generation_id,
           stale_generation.scope_id AS scope_id,
           stale_generation.ingested_at AS ingested_at,
           stale_generation.status AS generation_status,
           (stale_generation.status IN ('pending', 'failed')
               AND stale_generation.projection_write_started_at IS NOT NULL
           ) AS marker_spared
`

// markGuardWorkExclusion is the #7469 work-lock exclusion of rows the sweep
// spared at lock time. It spans the JOIN so the anchor is unique: the
// duplicate-reclaim CTE opens with the same bare WHERE.
const markGuardWorkExclusion = `    JOIN locked_stale_scope_generations AS locked_generation
      ON locked_generation.work_item_id = stale.work_item_id
    WHERE NOT locked_generation.marker_spared
      AND stale.stage = 'projector'
`

// markGuardPoolColumn carries projection_write_started_at IS NOT NULL through
// the hoisted projector_pool_work scan for the #7469 marked hold floor.
const markGuardPoolColumn = `,
           (held_generation.projection_write_started_at IS NOT NULL) AS generation_is_marked`

// markGuardHoldFloorCTE is the #7469 hoisted per-scope minimum (ingested_at,
// generation_id) across snapshot waiting marked generations and lock-time
// marker_spared generations.
const markGuardHoldFloorCTE = `projector_marked_hold_floor AS MATERIALIZED (
    SELECT DISTINCT ON (scope_id)
           scope_id,
           ingested_at,
           generation_id
    FROM (
        SELECT waiting.scope_id,
               waiting.generation_ingested_at AS ingested_at,
               waiting.generation_id
        FROM projector_pool_work AS waiting
        WHERE waiting.status IN ('pending', 'retrying')
          AND waiting.generation_status IN ('pending', 'failed')
          AND waiting.generation_is_marked
        UNION ALL
        SELECT spared.scope_id,
               spared.ingested_at,
               spared.generation_id
        FROM locked_stale_scope_generations AS spared
        WHERE spared.marker_spared
    ) AS marked_holders
    ORDER BY scope_id, ingested_at ASC, generation_id ASC
),
`

// markGuardHoldJoin joins the #7469 marked hold floor into oldest_ready_projector_work.
const markGuardHoldJoin = `    LEFT JOIN projector_marked_hold_floor AS marked_hold
      ON marked_hold.scope_id = same.scope_id
`

// markGuardHoldPredicate is the #7469 oldest-ready hold predicate: a row held
// behind an older same-scope marked or marker_spared generation is skipped
// before DISTINCT ON (scope_id), so the holder becomes oldest.
const markGuardHoldPredicate = `      AND (
          marked_hold.generation_id IS NULL
          OR NOT (
              (marked_hold.ingested_at, marked_hold.generation_id) <
              (same.generation_ingested_at, same.generation_id)
          )
      )
`

// markGuardAckGate is the #7469 Ack obsolete-generation marker gate.
const markGuardAckGate = `      AND stale_generation.status IN ('pending', 'failed')
      AND stale_generation.projection_write_started_at IS NULL
`

// markGuardClaimBeforeText derives the pre-#7469 claim statement from the
// shipped constant by reversing each addition, so the plan-shape and
// contention proofs can never drift from what ships. It returns the before
// text and how many sites each addition rewrote.
func markGuardClaimBeforeText(shipped string) (string, map[string]int) {
	counts := map[string]int{}
	before := shipped
	reversals := []struct {
		name   string
		after  string
		before string
	}{
		{"branch_gate", markGuardBranch1Gate, "      AND stale_generation.status IN ('pending', 'failed')\n"},
		{"lock_flag", markGuardLockFlag, `    SELECT supersedable.work_item_id,
           stale_generation.status AS generation_status
`},
		{"work_exclusion", markGuardWorkExclusion, `    JOIN locked_stale_scope_generations AS locked_generation
      ON locked_generation.work_item_id = stale.work_item_id
    WHERE stale.stage = 'projector'
`},
		{"pool_column", markGuardPoolColumn, ""},
		{"hold_floor_cte", markGuardHoldFloorCTE, ""},
		{"hold_join", markGuardHoldJoin, ""},
		{"hold_predicate", markGuardHoldPredicate, ""},
	}
	for _, reversal := range reversals {
		counts[reversal.name] = strings.Count(before, reversal.after)
		before = strings.ReplaceAll(before, reversal.after, reversal.before)
	}
	return before, counts
}

// TestProjectorClaimMarkedGuardQueryShape pins the #7469 additions to the
// claim and Ack statements: the branch-1 and Ack marker gates, the lock-step
// marker_spared flag and its work-lock exclusion, and the hoisted oldest-ready
// marked hold floor. The hold must apply inside oldest_ready_projector_work
// before DISTINCT ON: a copy in candidate_pool's outer WHERE alone would stall
// instead of surfacing the holder.
func TestProjectorClaimMarkedGuardQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		markGuardBranch1Gate,
		markGuardLockFlag,
		markGuardWorkExclusion,
		markGuardPoolColumn,
		markGuardHoldFloorCTE,
		markGuardHoldJoin,
		markGuardHoldPredicate,
		"marked_hold.scope_id = same.scope_id",
	} {
		if !strings.Contains(ClaimProjectorWorkQuery, want) {
			t.Fatalf("claim query missing #7469 addition %q", want)
		}
	}
	for _, forbidden := range []string{
		"waiting.scope_id = work.scope_id",
		"spared_generation.scope_id = work.scope_id",
		"marked_hold.scope_id = work.scope_id",
	} {
		if strings.Contains(ClaimProjectorWorkQuery, forbidden) {
			t.Fatalf("claim query contains outer-WHERE guard copy %q, which stalls", forbidden)
		}
	}
	if !strings.Contains(SupersedeProjectorObsoleteGenerationsQuery, markGuardAckGate) {
		t.Fatalf("Ack obsolete query missing #7469 gate %q", markGuardAckGate)
	}
}

// TestMarkedGuardBeforeTextReversesTheChange keeps the before-text derivation
// honest without a database: each addition must reverse exactly once, the
// before text must carry no #7469 marker, and re-applying the additions must
// reproduce the shipped constant byte for byte.
func TestMarkedGuardBeforeTextReversesTheChange(t *testing.T) {
	t.Parallel()

	before, counts := markGuardClaimBeforeText(ClaimProjectorWorkQuery)
	for _, name := range []string{
		"branch_gate", "lock_flag", "work_exclusion",
		"pool_column", "hold_floor_cte", "hold_join", "hold_predicate",
	} {
		if counts[name] != 1 {
			t.Fatalf("%s reversed %d sites, want exactly 1", name, counts[name])
		}
	}
	code := markGuardCommentPattern.ReplaceAllString(before, "")
	for _, gone := range []string{"marker_spared", "projection_write_started_at", "projector_marked_hold_floor"} {
		if strings.Contains(code, gone) {
			t.Fatalf("before text still contains %q outside comments", gone)
		}
	}
	roundTrip := before
	roundTrip = strings.Replace(roundTrip,
		"      AND stale_generation.status IN ('pending', 'failed')\n", markGuardBranch1Gate, 1)
	roundTrip = strings.Replace(roundTrip, `    SELECT supersedable.work_item_id,
           stale_generation.status AS generation_status
`, markGuardLockFlag, 1)
	roundTrip = strings.Replace(roundTrip, `    JOIN locked_stale_scope_generations AS locked_generation
      ON locked_generation.work_item_id = stale.work_item_id
    WHERE stale.stage = 'projector'
`, markGuardWorkExclusion, 1)
	roundTrip = strings.Replace(roundTrip,
		"           held_generation.is_delta AS generation_is_delta",
		"           held_generation.is_delta AS generation_is_delta"+markGuardPoolColumn, 1)
	floorAnchor := `-- generation heals through the graph_dirty full snapshot.
`
	if strings.Count(roundTrip, floorAnchor) != 1 {
		t.Fatalf("hold floor anchor occurs %d times, want 1", strings.Count(roundTrip, floorAnchor))
	}
	roundTrip = strings.Replace(roundTrip, floorAnchor, floorAnchor+markGuardHoldFloorCTE, 1)
	joinAnchor := "    FROM projector_pool_work AS same\n"
	if strings.Count(roundTrip, joinAnchor) != 1 {
		t.Fatalf("hold join anchor occurs %d times, want 1", strings.Count(roundTrip, joinAnchor))
	}
	roundTrip = strings.Replace(roundTrip, joinAnchor, joinAnchor+markGuardHoldJoin, 1)
	holdsAnchor := `      AND NOT EXISTS (
          SELECT 1
          FROM superseded_stale_projector_generations AS superseded_same
          WHERE superseded_same.work_item_id = same.work_item_id
      )
`
	if strings.Count(roundTrip, holdsAnchor) != 1 {
		t.Fatalf("holds anchor occurs %d times, want 1", strings.Count(roundTrip, holdsAnchor))
	}
	roundTrip = strings.Replace(roundTrip, holdsAnchor, holdsAnchor+markGuardHoldPredicate, 1)
	if roundTrip != ClaimProjectorWorkQuery {
		t.Fatal("re-applying the #7469 additions to the before text does not reproduce the shipped query")
	}
}

// TestProjectorClaimMarkedGuardAddsNoLockClauses pins the #7469 lock-set
// contract: the additions lock no rows, so the before and after texts carry
// identical locking clauses.
func TestProjectorClaimMarkedGuardAddsNoLockClauses(t *testing.T) {
	t.Parallel()

	before, _ := markGuardClaimBeforeText(ClaimProjectorWorkQuery)
	for _, clause := range []string{"SKIP LOCKED", "FOR UPDATE", "FOR NO KEY UPDATE"} {
		if got, want := strings.Count(ClaimProjectorWorkQuery, clause), strings.Count(before, clause); got != want {
			t.Fatalf("%q occurs %d times after, %d before; want identical", clause, got, want)
		}
	}
	for _, fragment := range []string{
		markGuardBranch1Gate, markGuardLockFlag, markGuardWorkExclusion,
		markGuardPoolColumn, markGuardHoldFloorCTE, markGuardHoldJoin,
		markGuardHoldPredicate, markGuardAckGate,
	} {
		if strings.Contains(fragment, "LOCKED") || strings.Contains(fragment, "FOR UPDATE") {
			t.Fatalf("a #7469 fragment locks rows: %q", fragment)
		}
	}
}

// TestAckObsoleteSupersedeLocksStaleGenerations pins the #7820
// lock-then-update shape of Ack's obsolete-generation supersede: a lock step
// takes each stale generation row non-blocking in generation order (so a
// marker committed after the snapshot is caught by the lock's EvalPlanQual
// recheck and an in-flight marker is skipped without waiting), and the work
// UPDATE retires only rows whose generation the lock step holds,
// re-applying the marker gate for the recheck.
func TestAckObsoleteSupersedeLocksStaleGenerations(t *testing.T) {
	t.Parallel()
	q := SupersedeProjectorObsoleteGenerationsQuery
	for _, want := range []string{
		"WITH locked_obsolete_stale_generations AS (",
		"ORDER BY stale_generation.generation_id",
		"FOR NO KEY UPDATE OF stale_generation SKIP LOCKED",
		"FROM locked_obsolete_stale_generations AS locked,",
		"AND stale.generation_id = locked.generation_id",
		"AND stale_generation.generation_id = locked.generation_id",
		"projector_scope_claim_fences AS obsolete_fence",
		"obsolete_fence.scope_id = $2",
		"FOR NO KEY UPDATE OF obsolete_fence SKIP LOCKED",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("Ack obsolete query lacks %q", want)
		}
	}
	// #7187: the fence lock precedes the generation lock, so a fenced-busy
	// scope is skipped before any generation row is touched.
	if fence, generation := strings.Index(q, "FOR NO KEY UPDATE OF obsolete_fence SKIP LOCKED"),
		strings.Index(q, "FOR NO KEY UPDATE OF stale_generation SKIP LOCKED"); fence < 0 || generation < 0 || fence > generation {
		t.Errorf("Ack obsolete query must lock the fence before the generation row")
	}
	if got := strings.Count(q, markGuardAckGate); got != 2 {
		t.Errorf("Ack obsolete query carries the marker gate %d times, want 2 (lock step plus re-applied UPDATE predicate)", got)
	}
	if strings.Contains(q, "FOR UPDATE OF stale") || strings.Contains(q, "FOR NO KEY UPDATE OF stale ") {
		t.Error("Ack obsolete query must not add a work-row locking clause; the UPDATE's own row locks suffice")
	}
}

// TestProjectorClaimSweepLocksSweepFenceFirst pins the #7187 sweep guard:
// the stale-generation lock step joins each scope's claim fence and locks
// the fence before the generation row, both SKIP LOCKED, so a fenced-busy
// scope is skipped without walking an update chain. The guard adds no
// work-row lock and keeps the #7469 lock-step text intact.
func TestProjectorClaimSweepLocksSweepFenceFirst(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"JOIN projector_scope_claim_fences AS sweep_fence",
		"ON sweep_fence.scope_id = stale_generation.scope_id",
		"FOR NO KEY UPDATE OF sweep_fence SKIP LOCKED",
		markGuardLockFlag,
		markGuardWorkExclusion,
	} {
		if !strings.Contains(ClaimProjectorWorkQuery, want) {
			t.Errorf("claim query lacks #7187/#7469 sweep guard %q", want)
		}
	}
	if fence, generation := strings.Index(ClaimProjectorWorkQuery, "FOR NO KEY UPDATE OF sweep_fence SKIP LOCKED"),
		strings.Index(ClaimProjectorWorkQuery, "FOR NO KEY UPDATE OF stale_generation SKIP LOCKED"); fence < 0 || generation < 0 || fence > generation {
		t.Errorf("claim query must lock the sweep fence before the stale generation row")
	}
}
