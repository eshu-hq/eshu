// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	sourceFilterDuplicatesAfter = `locked_stale_projector_duplicates AS (
    SELECT stale.work_item_id
    FROM fact_work_items AS stale
    WHERE stale.stage = 'projector'
      AND stale.status IN ('claimed', 'running')
      AND stale.claim_until <= $1
      AND (
          $4 = ''
          OR EXISTS (
              SELECT 1
              FROM ingestion_scopes AS candidate_scope
              WHERE candidate_scope.scope_id = stale.scope_id
                AND candidate_scope.source_system = $4
          )
      )
`
	sourceFilterDuplicatesBefore = `source_scoped_projector_work AS (
    SELECT work.work_item_id,
           candidate_scope.source_system
    FROM fact_work_items AS work
    JOIN ingestion_scopes AS candidate_scope
      ON candidate_scope.scope_id = work.scope_id
    WHERE work.stage = 'projector'
      AND (
          $4 = ''
          OR candidate_scope.source_system = $4
      )
),
locked_stale_projector_duplicates AS (
    SELECT stale.work_item_id
    FROM fact_work_items AS stale
    JOIN source_scoped_projector_work AS scoped
      ON scoped.work_item_id = stale.work_item_id
    WHERE stale.stage = 'projector'
      AND stale.status IN ('claimed', 'running')
      AND stale.claim_until <= $1
`
	sourceFilterSupersedableJoinAfter = `supersedable_projector_generations AS (
    SELECT stale.work_item_id,
           stale_generation.generation_id
    FROM fact_work_items AS stale
    JOIN scope_generations AS stale_generation
      ON stale_generation.generation_id = stale.generation_id
`
	sourceFilterSupersedableJoinBefore = `supersedable_projector_generations AS (
    SELECT stale.work_item_id,
           stale_generation.generation_id
    FROM fact_work_items AS stale
    JOIN source_scoped_projector_work AS scoped
      ON scoped.work_item_id = stale.work_item_id
    JOIN scope_generations AS stale_generation
      ON stale_generation.generation_id = stale.generation_id
`
	sourceFilterSupersedablePredicateAfter = `      AND (
          $4 = ''
          OR EXISTS (
              SELECT 1
              FROM ingestion_scopes AS candidate_scope
              WHERE candidate_scope.scope_id = stale.scope_id
                AND candidate_scope.source_system = $4
          )
      )
    UNION ALL
`
	sourceFilterSupersedablePredicateBefore = `    UNION ALL
`
	sourceFilterPoolJoinAfter = `    FROM fact_work_items AS work
    JOIN ingestion_scopes AS candidate_scope
      ON candidate_scope.scope_id = work.scope_id
    JOIN projector_scope_claim_fences AS scoped_fence
      ON scoped_fence.scope_id = work.scope_id
    LEFT JOIN projector_source_inflight AS source_inflight
      ON source_inflight.source_system = candidate_scope.source_system
    WHERE work.stage = 'projector'
      AND work.status IN ('pending', 'retrying', 'claimed', 'running')
      AND (work.visible_at IS NULL OR work.visible_at <= $1)
      AND (work.claim_until IS NULL OR work.claim_until <= $1)
      AND (
          $4 = ''
          OR candidate_scope.source_system = $4
      )
`
	sourceFilterPoolJoinBefore = `    FROM fact_work_items AS work
    JOIN source_scoped_projector_work AS scoped
      ON scoped.work_item_id = work.work_item_id
    JOIN projector_scope_claim_fences AS scoped_fence
      ON scoped_fence.scope_id = work.scope_id
    LEFT JOIN projector_source_inflight AS source_inflight
      ON source_inflight.source_system = scoped.source_system
    WHERE work.stage = 'projector'
      AND work.status IN ('pending', 'retrying', 'claimed', 'running')
      AND (work.visible_at IS NULL OR work.visible_at <= $1)
      AND (work.claim_until IS NULL OR work.claim_until <= $1)
`
)

const (
	sourceFilterDuplicatesBoundary   = ",\nreclaimed_stale_projector_duplicates AS ("
	sourceFilterSupersedableStart    = "supersedable_projector_generations AS ("
	sourceFilterSupersedableBoundary = ",\n-- The generation lock step re-reads"
	sourceFilterPoolBoundary         = ",\n-- The lock step visits pool rows"
)

type sourceFilterReversal struct {
	name   string
	after  string
	before string
}

var sourceFilterReversals = []sourceFilterReversal{
	{"duplicates", sourceFilterDuplicatesAfter, sourceFilterDuplicatesBefore},
	{"supersedable_join", sourceFilterSupersedableJoinAfter, sourceFilterSupersedableJoinBefore},
	{"supersedable_predicate", sourceFilterSupersedablePredicateAfter, sourceFilterSupersedablePredicateBefore},
	{"pool_join", sourceFilterPoolJoinAfter, sourceFilterPoolJoinBefore},
}

// dropSourceCTEBeforeText derives the legacy source_scoped_projector_work claim
// query from the shipped claimProjectorWorkQuery by reversing the #11991 edit
// at its four anchor sites, so differential and plan proofs never drift.
func dropSourceCTEBeforeText(shipped string) (string, map[string]int) {
	counts := map[string]int{}
	before := shipped
	for _, r := range sourceFilterReversals {
		counts[r.name] = strings.Count(before, r.after)
		before = strings.ReplaceAll(before, r.after, r.before)
	}
	return before, counts
}

// applySourceCTEDropForward reapplies the #11991 edit to a legacy
// source_scoped_projector_work claim query in reverse site order, proving the
// five-site before/after anchor mapping is an exact bijection.
func applySourceCTEDropForward(legacy string) (string, map[string]int) {
	counts := map[string]int{}
	after := legacy
	for i := len(sourceFilterReversals) - 1; i >= 0; i-- {
		r := sourceFilterReversals[i]
		counts[r.name] = strings.Count(after, r.before)
		after = strings.ReplaceAll(after, r.before, r.after)
	}
	return after, counts
}

// extractLockedStaleDuplicatesReadOnlySQL derives a read-only query returning
// locked_stale_projector_duplicates from a claim query prefix by stripping only
// the FOR NO KEY UPDATE SKIP LOCKED clause.
func extractLockedStaleDuplicatesReadOnlySQL(query string) (prefix, derived string, ok bool) {
	cut := strings.Index(query, sourceFilterDuplicatesBoundary)
	if cut < 0 {
		return "", "", false
	}
	prefix = query[:cut]
	const lockClause = "\n    FOR NO KEY UPDATE OF stale SKIP LOCKED"
	if strings.Count(prefix, lockClause) != 1 {
		return "", "", false
	}
	body := strings.Replace(prefix, lockClause, "", 1)
	return prefix, body + "\nSELECT work_item_id FROM locked_stale_projector_duplicates WHERE $2::text IS NOT NULL AND $3::timestamptz IS NOT NULL", true
}

// extractSupersedableGenerationsReadOnlySQL derives a read-only query returning
// supersedable_projector_generations from either the shipped or legacy query.
func extractSupersedableGenerationsReadOnlySQL(query string) (body, derived string, ok bool) {
	start := strings.Index(query, sourceFilterSupersedableStart)
	end := strings.Index(query, sourceFilterSupersedableBoundary)
	if start < 0 || end <= start {
		return "", "", false
	}
	body = query[start:end]
	const tail = "\nSELECT work_item_id, generation_id FROM supersedable_projector_generations WHERE $2::text IS NOT NULL AND $3::timestamptz IS NOT NULL"
	const legacyCTE = "source_scoped_projector_work AS ("
	if legacyStart := strings.Index(query, legacyCTE); legacyStart >= 0 {
		legacyEnd := strings.Index(query[legacyStart:], "),\n")
		if legacyEnd < 0 {
			return "", "", false
		}
		header := query[legacyStart : legacyStart+legacyEnd+len("),\n")]
		return body, "WITH " + header + body + tail, true
	}
	return body, "WITH " + body + tail, true
}

// extractCandidatePoolQuery derives a query returning all columns of
// candidate_pool by truncating the claim query at the lock-step CTE boundary.
func extractCandidatePoolQuery(query string) (prefix, derived string, ok bool) {
	cut := strings.Index(query, sourceFilterPoolBoundary)
	if cut < 0 {
		return "", "", false
	}
	prefix = query[:cut]
	return prefix, prefix + `
SELECT work_item_id,
       scope_id,
       snapshot_fence,
       updated_at,
       reclaim_rank,
       projector_source_inflight_count,
       projector_source_fair_rank
FROM candidate_pool
WHERE $2::text IS NOT NULL AND $3::timestamptz IS NOT NULL`, true
}

// TestProjectorQueueClaimPushesSourceFilterWithoutCTE pins the #11991 SQL shape:
// source_scoped_projector_work is gone, both sweep CTEs push the optional $4
// filter via EXISTS against ingestion_scopes, candidate_pool joins
// ingestion_scopes directly, and every locking clause is preserved byte for byte.
func TestProjectorQueueClaimPushesSourceFilterWithoutCTE(t *testing.T) {
	t.Parallel()

	if strings.Contains(claimProjectorWorkQuery, "source_scoped_projector_work") {
		t.Fatalf("claimProjectorWorkQuery still defines or references source_scoped_projector_work:\n%s", claimProjectorWorkQuery)
	}
	for _, want := range []string{
		sourceFilterDuplicatesAfter,
		sourceFilterSupersedableJoinAfter,
		sourceFilterSupersedablePredicateAfter,
		sourceFilterPoolJoinAfter,
	} {
		if !strings.Contains(claimProjectorWorkQuery, want) {
			t.Fatalf("claimProjectorWorkQuery missing #11991 fragment:\n%s", want)
		}
	}
	// Both sweep CTEs use EXISTS (SELECT 1 FROM ingestion_scopes AS candidate_scope ...).
	if got := strings.Count(claimProjectorWorkQuery, "EXISTS (\n              SELECT 1\n              FROM ingestion_scopes AS candidate_scope"); got != 2 {
		t.Fatalf("sweep EXISTS count against ingestion_scopes = %d, want 2", got)
	}
	// Reversing back to the legacy CTE query must touch every site once,
	// round-trip forward byte-identically, and preserve the exact locking-clause multiset.
	legacy, counts := dropSourceCTEBeforeText(claimProjectorWorkQuery)
	for _, r := range sourceFilterReversals {
		if counts[r.name] != 1 {
			t.Fatalf("%s reversed %d times, want 1", r.name, counts[r.name])
		}
	}
	roundTrip, fwdCounts := applySourceCTEDropForward(legacy)
	for _, r := range sourceFilterReversals {
		if fwdCounts[r.name] != 1 {
			t.Fatalf("%s reapplied %d times, want 1", r.name, fwdCounts[r.name])
		}
	}
	if roundTrip != claimProjectorWorkQuery {
		t.Fatalf("forward round-trip did not reproduce claimProjectorWorkQuery byte-for-byte")
	}
	if strings.Count(legacy, "source_scoped_projector_work") != 4 {
		t.Fatalf("derived legacy query references source_scoped_projector_work %d times, want 4 (1 def + 3 joins)",
			strings.Count(legacy, "source_scoped_projector_work"))
	}
	wantLocks := []struct {
		clause string
		want   int
	}{
		{"FOR NO KEY UPDATE OF stale SKIP LOCKED", 3},
		{"FOR NO KEY UPDATE OF sweep_fence SKIP LOCKED", 1},
		{"FOR NO KEY UPDATE OF stale_generation SKIP LOCKED", 1},
		{"FOR UPDATE OF work SKIP LOCKED", 1},
		{"FOR NO KEY UPDATE OF claim_fence SKIP LOCKED", 1},
	}
	for _, lock := range wantLocks {
		if got := strings.Count(claimProjectorWorkQuery, lock.clause); got != lock.want {
			t.Fatalf("shipped lock clause %q count = %d, want %d", lock.clause, got, lock.want)
		}
		if got := strings.Count(legacy, lock.clause); got != lock.want {
			t.Fatalf("legacy lock clause %q count = %d, want %d", lock.clause, got, lock.want)
		}
	}
	var skipLockedSQL int
	for _, line := range strings.Split(claimProjectorWorkQuery, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.Contains(trimmed, "SKIP LOCKED") {
			skipLockedSQL++
		}
	}
	if skipLockedSQL != 7 {
		t.Fatalf("shipped non-comment SKIP LOCKED lines = %d, want 7", skipLockedSQL)
	}
}

// TestProjectorClaimSourceFilterDifferentialDerivedFromShippedQuery is the
// hermetic byte-prefix guard for the live differential CTE extractors.
func TestProjectorClaimSourceFilterDifferentialDerivedFromShippedQuery(t *testing.T) {
	t.Parallel()

	legacy, _ := dropSourceCTEBeforeText(claimProjectorWorkQuery)
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"shipped", claimProjectorWorkQuery},
		{"legacy", legacy},
	} {
		dupPrefix, dupSQL, ok := extractLockedStaleDuplicatesReadOnlySQL(tc.query)
		if !ok || !strings.HasPrefix(tc.query, dupPrefix) || !strings.Contains(dupSQL, "SELECT work_item_id FROM locked_stale_projector_duplicates") {
			t.Fatalf("%s: failed to derive locked_stale_projector_duplicates read-only prefix", tc.name)
		}
		supBody, supSQL, ok := extractSupersedableGenerationsReadOnlySQL(tc.query)
		if !ok || !strings.Contains(tc.query, supBody) || !strings.Contains(supSQL, "SELECT work_item_id, generation_id FROM supersedable_projector_generations") {
			t.Fatalf("%s: failed to derive supersedable_projector_generations read-only query", tc.name)
		}
		poolPrefix, poolSQL, ok := extractCandidatePoolQuery(tc.query)
		if !ok || !strings.HasPrefix(tc.query, poolPrefix) || !strings.Contains(poolSQL, "FROM candidate_pool") {
			t.Fatalf("%s: failed to derive candidate_pool prefix", tc.name)
		}
	}
}

func ptrTime(v time.Time) *time.Time { return &v }

func insertProjectorFairnessWorkWithLease(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, status string,
	updatedAt time.Time,
	claimUntil *time.Time,
) {
	t.Helper()
	var owner any
	if claimUntil != nil {
		owner = "other-worker"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, payload, created_at, updated_at, visible_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4,
          0, $5, $6, '{}'::jsonb, $7, $7, $7)`,
		projectorWorkItemID(scopeID, generationID), scopeID, generationID, status, owner, claimUntil, updatedAt); err != nil {
		t.Fatalf("insert projector fairness work %q/%q: %v", scopeID, generationID, err)
	}
}

func seedHoistedProjectorInflightFixture(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) {
	t.Helper()
	past := ptrTime(at.Add(-5 * time.Minute))
	future := ptrTime(at.Add(time.Hour))

	// 0 live leases on terraform: 1 pending, 1 expired lease (must NOT count as live).
	seedProjectorSourceFairnessScope(t, ctx, db, "tf-pending-0", "tf-pending-g0", "terraform", at)
	insertProjectorFairnessWorkWithLease(t, ctx, db, "tf-pending-0", "tf-pending-g0", "pending", at.Add(-time.Hour), nil)
	seedProjectorSourceFairnessScope(t, ctx, db, "tf-expired-0", "tf-expired-g0", "terraform", at)
	insertProjectorFairnessWorkWithLease(t, ctx, db, "tf-expired-0", "tf-expired-g0", "claimed", at.Add(-2*time.Hour), past)

	// 1 live lease on aws + 1 expired lease (NOT counted) + 1 live reducer lease (NOT counted) + 1 pending.
	seedProjectorSourceFairnessScope(t, ctx, db, "aws-live-0", "aws-live-g0", "aws", at)
	insertProjectorFairnessWorkWithLease(t, ctx, db, "aws-live-0", "aws-live-g0", "running", at.Add(-time.Hour), future)
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('aws-live-exp', 'aws-live-0', 'snapshot', $1, $1, 'pending')`, at.Add(-2*time.Hour)); err != nil {
		t.Fatalf("insert aws expired dup gen: %v", err)
	}
	insertProjectorFairnessWorkWithLease(t, ctx, db, "aws-live-0", "aws-live-exp", "claimed", at.Add(-2*time.Hour), past)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, payload, created_at, updated_at, visible_at
) VALUES ('reducer_aws-live-0_noise', 'aws-live-0', 'aws-live-g0', 'reducer', 'workload_identity', 'running',
          1, 'red-worker', $1, '{"source_system":"aws"}'::jsonb, $2, $2, $2)`, future, at); err != nil {
		t.Fatalf("insert reducer noise: %v", err)
	}
	seedProjectorSourceFairnessScope(t, ctx, db, "aws-pending-0", "aws-pending-g0", "aws", at)
	insertProjectorFairnessWorkWithLease(t, ctx, db, "aws-pending-0", "aws-pending-g0", "pending", at.Add(-time.Hour), nil)

	// 3 live leases on git (2 running + 1 claimed) + 1 pending scope.
	for i := 0; i < 3; i++ {
		sid := fmt.Sprintf("git-live-%d", i)
		gid := fmt.Sprintf("git-live-g%d", i)
		st := "running"
		if i == 2 {
			st = "claimed"
		}
		seedProjectorSourceFairnessScope(t, ctx, db, sid, gid, "git", at)
		insertProjectorFairnessWorkWithLease(t, ctx, db, sid, gid, st, at.Add(-time.Hour), future)
	}
	seedProjectorSourceFairnessScope(t, ctx, db, "git-pending-0", "git-pending-g0", "git", at)
	insertProjectorFairnessWorkWithLease(t, ctx, db, "git-pending-0", "git-pending-g0", "pending", at.Add(-time.Hour), nil)
}

func explainProjectorClaimJSON(t *testing.T, ctx context.Context, db *sql.DB, planMode string, at time.Time) sourceFilterPlanNode {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+claimProjectorWorkQuery,
		at, "explain-worker", at.Add(time.Minute), "").Scan(&raw); err != nil {
		t.Fatalf("explain (%s): %v", planMode, err)
	}
	var parsed []struct {
		Plan sourceFilterPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed) != 1 {
		t.Fatalf("decode explain (%s): %v", planMode, err)
	}
	return parsed[0].Plan
}
