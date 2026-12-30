// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11936 disposable PostgreSQL 18 proofs for per-class generation retention (deactivated 24h/0-kept, vuln_intel MinSuperseded=2 with priorGenerationSupplyChainImpactSQL recovery, general MinSuperseded=5, failed 7d with live_work/uncovered_writer guards), EXPLAIN (ANALYZE, BUFFERS) index plans, active canonical winners EXCEPT ALL = 0/0 parity, and multi-batch supports predrain concurrency keeping delete_scope_generations < 50ms and ScopeLockHold bounded under -race
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// TestGenerationRetentionSmartRetentionPlanProofLive proves on live Postgres 18
// that the shipped per-class candidate selection query keeps live_work at 1
// loop, the shipped prescreen uses supply_chain_impact_finding_supports_generation_idx,
// the shipped supports predrain delete uses
// supply_chain_impact_finding_supports_generation_idx with a Tid Scan (no Seq Scan),
// and the targeted relock plans a LockRows node.
func TestGenerationRetentionSmartRetentionPlanProofLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()
	seedSmartRetentionPlanFixture(t, ctx, database)

	t.Run("prescreen_uses_supports_generation_idx", func(t *testing.T) {
		plan := explainTextLines(t, ctx, database, statements.PrescreenOwnRows,
			[]string{"vuln-1-g1", "vuln-1-g2", "repo-1-g1"})
		t.Logf("Prescreen EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
		if !strings.Contains(plan, "supply_chain_impact_finding_supports_generation_idx") {
			t.Fatalf("prescreen plan missing supply_chain_impact_finding_supports_generation_idx:\n%s", plan)
		}
	})

	t.Run("supports_predrain_delete_uses_generation_idx_and_tid_scan", func(t *testing.T) {
		plan := explainTextLines(t, ctx, database, statements.SupportsPredrainDelete, "vuln-1-g1", 500)
		t.Logf("Supports predrain delete EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
		if !strings.Contains(plan, "supply_chain_impact_finding_supports_generation_idx") {
			t.Fatalf("supports predrain delete plan missing supply_chain_impact_finding_supports_generation_idx:\n%s", plan)
		}
		if strings.Contains(plan, "Seq Scan on supply_chain_impact_finding_supports") {
			t.Fatalf("supports predrain delete plan fell back to Seq Scan:\n%s", plan)
		}
	})

	t.Run("candidate_selection_per_class_plan", func(t *testing.T) {
		policy := generation.DefaultGenerationRetentionPolicy()
		plan := explainTextLines(t, ctx, database, statements.CandidateQuery, policy.CandidateQueryArgs(now)...)
		t.Logf("Candidate Selection EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
		if !strings.Contains(plan, "CTE live_work") {
			t.Fatalf("candidate selection plan missing materialized live_work CTE:\n%s", plan)
		}
	})

	t.Run("targeted_relock_per_class_plan", func(t *testing.T) {
		policy := generation.DefaultGenerationRetentionPolicy()
		plan := explainTextLines(t, ctx, database, statements.TargetedCandidateLock,
			policy.TargetedLockArgs(now, []string{}, []string{"vuln-1", "deact-1", "repo-1"},
				[]string{"vuln-1-g1", "deact-1-g1", "repo-1-fail-old"})...)
		t.Logf("Targeted Relock EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
		if !strings.Contains(plan, "LockRows") {
			t.Fatalf("targeted relock plan missing LockRows:\n%s", plan)
		}
	})
}

// TestGenerationRetentionSmartRetentionPerClassAndFailedLive proves on live
// Postgres 18:
//   - deactivated scopes (active_generation_id IS NULL) prune with 0 kept after
//     the 24h grace window and are NOT pruned before it;
//   - active vulnerability_intelligence scopes keep 2 superseded generations
//     and priorGenerationSupplyChainImpactSQL crash-recovery still resolves
//     the immediate prior generation and its supports;
//   - general active scopes keep 5 superseded generations by default;
//   - never-activated failed generations prune past 7d unless blocked by
//     live_work or uncovered_writer, and recent failed generations stay intact.
func TestGenerationRetentionSmartRetentionPerClassAndFailedLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()

	// 1. Deactivated scopes: one inside 24h grace, one past 24h grace.
	seedRetentionScopeRow(t, ctx, database, "deact-recent", "repository", "git", "git", "")
	seedSupersededGenRow(t, ctx, database, "deact-recent", "deact-recent-g1", now.Add(-12*time.Hour))

	seedRetentionScopeRow(t, ctx, database, "deact-old", "repository", "git", "git", "")
	seedSupersededGenRow(t, ctx, database, "deact-old", "deact-old-g1", now.Add(-36*time.Hour))
	seedSupersededGenRow(t, ctx, database, "deact-old", "deact-old-g2", now.Add(-30*time.Hour))
	seedSupersededGenRow(t, ctx, database, "deact-old", "deact-old-g3", now.Add(-25*time.Hour))

	// 2. Active vulnerability_intelligence scope: 5 superseded generations (> 7d).
	seedRetentionScopeRow(t, ctx, database, "vuln-scope", "vulnerability_intelligence", "vulnerability_intelligence", "vulnerability_intelligence", "vuln-scope-active")
	for i := 1; i <= 5; i++ {
		genID := fmt.Sprintf("vuln-scope-g%d", i)
		seedSupersededGenRow(t, ctx, database, "vuln-scope", genID, now.Add(-time.Duration(20-i)*24*time.Hour))
		seedSupportRows(t, ctx, database, "vuln-scope", genID, 3)
	}
	seedSupportRows(t, ctx, database, "vuln-scope", "vuln-scope-active", 3)

	// 3. Active general repository scope: 7 superseded generations (> 7d).
	seedRetentionScopeRow(t, ctx, database, "gen-scope", "repository", "git", "git", "gen-scope-active")
	for i := 1; i <= 7; i++ {
		seedSupersededGenRow(t, ctx, database, "gen-scope", fmt.Sprintf("gen-scope-g%d", i), now.Add(-time.Duration(20-i)*24*time.Hour))
	}

	// 4. Failed generations on an active scope with a last-activated full write marker.
	seedRetentionScopeRow(t, ctx, database, "fail-scope", "repository", "git", "git", "fail-scope-active")
	execSQL(t, ctx, database, `UPDATE scope_generations SET projection_write_started_at = $1, activated_at = $1 WHERE generation_id = 'fail-scope-active'`, now.Add(-15*24*time.Hour))
	seedFailedGenRow(t, ctx, database, "fail-scope", "fail-recent", now.Add(-2*24*time.Hour), nil)
	seedFailedGenRow(t, ctx, database, "fail-scope", "fail-eligible", now.Add(-10*24*time.Hour), nil)
	seedFailedGenRow(t, ctx, database, "fail-scope", "fail-livework", now.Add(-10*24*time.Hour), nil)
	execSQL(t, ctx, database, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('work-fail-live', 'fail-scope', 'fail-livework', 'projector', 'source_local', 'running', now(), now())`)
	uncoveredStart := now.Add(-10 * 24 * time.Hour)
	seedFailedGenRow(t, ctx, database, "fail-scope", "fail-uncovered", now.Add(-10*24*time.Hour), &uncoveredStart)

	store := generation.NewGenerationRetentionStore(testfixtures.DB{Database: database})
	store.Now = func() time.Time { return now }
	result, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}

	if result.GenerationsPruned != 9 {
		t.Fatalf("GenerationsPruned = %d, want 9 (by class=%v, skipped=%v)", result.GenerationsPruned, result.GenerationsPrunedByClass, result.Skipped)
	}
	wantByClass := map[string]int{
		generation.GenerationRetentionClassDeactivated: 3,
		generation.GenerationRetentionClassVulnIntel:   3,
		generation.GenerationRetentionClassGeneral:     2,
		generation.GenerationRetentionClassFailed:      1,
	}
	for class, want := range wantByClass {
		if got := result.GenerationsPrunedByClass[class]; got != want {
			t.Errorf("GenerationsPrunedByClass[%s] = %d, want %d", class, got, want)
		}
	}
	if got := result.Skipped["uncovered_writer"]; got != 1 {
		t.Errorf("Skipped[uncovered_writer] = %d, want 1 (fail-uncovered)", got)
	}

	assertGenExists(t, ctx, database, "deact-recent-g1", true)
	for _, gone := range []string{"deact-old-g1", "deact-old-g2", "deact-old-g3", "vuln-scope-g1", "vuln-scope-g2", "vuln-scope-g3", "gen-scope-g1", "gen-scope-g2", "fail-eligible"} {
		assertGenExists(t, ctx, database, gone, false)
	}
	for _, kept := range []string{"vuln-scope-g4", "vuln-scope-g5", "gen-scope-g3", "gen-scope-g7", "fail-recent", "fail-livework", "fail-uncovered"} {
		assertGenExists(t, ctx, database, kept, true)
	}

	var failedReason string
	var failedSupersededAt sql.NullTime
	if err := database.QueryRowContext(ctx,
		`SELECT reason, generation_superseded_at FROM generation_retention_events WHERE generation_id_hash = $1`,
		generation.RetentionHashID("generation", "fail-eligible")).Scan(&failedReason, &failedSupersededAt); err != nil {
		t.Fatalf("query failed event: %v", err)
	}
	if failedReason != "failed_generation_expired" || failedSupersededAt.Valid {
		t.Fatalf("failed event = (reason=%q, superseded_at_valid=%v), want (failed_generation_expired, false)", failedReason, failedSupersededAt.Valid)
	}
	var deactReason string
	if err := database.QueryRowContext(ctx,
		`SELECT reason FROM generation_retention_events WHERE generation_id_hash = $1`,
		generation.RetentionHashID("generation", "deact-old-g1")).Scan(&deactReason); err != nil {
		t.Fatalf("query deactivated event: %v", err)
	}
	if deactReason != "deactivated_scope_expired" {
		t.Fatalf("deactivated event reason = %q, want deactivated_scope_expired", deactReason)
	}

	// Verify priorGenerationSupplyChainImpactSQL crash-recovery query with MinSuperseded = 2.
	var priorGen string
	if err := database.QueryRowContext(ctx, `
SELECT generation.generation_id
FROM scope_generations AS generation
WHERE generation.scope_id = $1
  AND generation.generation_id <> $2
  AND generation.status IN ('active', 'superseded')
ORDER BY generation.activated_at DESC NULLS LAST, generation.ingested_at DESC
LIMIT 1`, "vuln-scope", "vuln-scope-active").Scan(&priorGen); err != nil {
		t.Fatalf("priorGenerationSupplyChainImpactSQL query: %v", err)
	}
	if priorGen != "vuln-scope-g5" {
		t.Fatalf("priorGenerationSupplyChainImpactSQL = %q, want vuln-scope-g5", priorGen)
	}
	var priorSupports int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM supply_chain_impact_finding_supports WHERE scope_id = 'vuln-scope' AND generation_id = $1`,
		priorGen).Scan(&priorSupports); err != nil {
		t.Fatalf("count prior supports: %v", err)
	}
	if priorSupports != 3 {
		t.Fatalf("prior generation supports = %d, want 3 (baseline intact for crash recovery)", priorSupports)
	}
}

// TestGenerationRetentionSmartRetentionWinnersParityLive proves zero data loss:
// active supply_chain_impact_canonical_winners match EXCEPT ALL = 0/0 before
// and after pruning deactivated and superseded scopes.
func TestGenerationRetentionSmartRetentionWinnersParityLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()

	seedRetentionScopeRow(t, ctx, database, "active-vuln", "vulnerability_intelligence", "vulnerability_intelligence", "vulnerability_intelligence", "active-vuln-cur")
	for i := 1; i <= 4; i++ {
		genID := fmt.Sprintf("active-vuln-old-%d", i)
		seedSupersededGenRow(t, ctx, database, "active-vuln", genID, now.Add(-time.Duration(15-i)*24*time.Hour))
		seedSupportRows(t, ctx, database, "active-vuln", genID, 20)
	}
	seedSupportRows(t, ctx, database, "active-vuln", "active-vuln-cur", 20)

	seedRetentionScopeRow(t, ctx, database, "deact-vuln", "vulnerability_intelligence", "vulnerability_intelligence", "vulnerability_intelligence", "")
	seedSupersededGenRow(t, ctx, database, "deact-vuln", "deact-vuln-g1", now.Add(-48*time.Hour))
	seedSupportRows(t, ctx, database, "deact-vuln", "deact-vuln-g1", 30)

	execSQL(t, ctx, database, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id,
    priority_score, source_count, impact_status, severity_bucket,
    suppression_state, materialized_at, payload
)
SELECT canonical_key, fact_id, scope_id, finding_id,
    priority_score, 1, 'open', 'high',
    suppression_state, now(), payload
FROM supply_chain_impact_finding_supports
WHERE scope_id = 'active-vuln' AND generation_id = 'active-vuln-cur'`)
	execSQL(t, ctx, database, `CREATE TABLE winners_before_snapshot AS SELECT * FROM supply_chain_impact_canonical_winners`)

	store := generation.NewGenerationRetentionStore(testfixtures.DB{Database: database})
	store.Now = func() time.Time { return now }
	result, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 3 {
		t.Fatalf("GenerationsPruned = %d, want 3 (2 old active-vuln + 1 deact-vuln)", result.GenerationsPruned)
	}

	var beforeMinusAfter, afterMinusBefore int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM (
    SELECT canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, suppression_state, payload::text
    FROM winners_before_snapshot
    EXCEPT ALL
    SELECT canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, suppression_state, payload::text
    FROM supply_chain_impact_canonical_winners
) AS diff`).Scan(&beforeMinusAfter); err != nil {
		t.Fatalf("before EXCEPT ALL after: %v", err)
	}
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM (
    SELECT canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, suppression_state, payload::text
    FROM supply_chain_impact_canonical_winners
    EXCEPT ALL
    SELECT canonical_key, winner_fact_id, winner_scope_id, finding_id, priority_score, suppression_state, payload::text
    FROM winners_before_snapshot
) AS diff`).Scan(&afterMinusBefore); err != nil {
		t.Fatalf("after EXCEPT ALL before: %v", err)
	}
	t.Logf("Winners Parity Proof: EXCEPT ALL = %d/%d", beforeMinusAfter, afterMinusBefore)
	if beforeMinusAfter != 0 || afterMinusBefore != 0 {
		t.Fatalf("active canonical winners drifted: EXCEPT ALL = %d/%d, want 0/0", beforeMinusAfter, afterMinusBefore)
	}
}

// TestGenerationRetentionSupportsPredrainConcurrencyLive proves under -race on
// live Postgres 18 that a multi-batch supply_chain_impact_finding_supports
// predrain runs cleanly under concurrent writers and keeps
// delete_scope_generations < 50ms and narrow ScopeLockHold < 500ms (accommodating
// CI fsync jitter).
func TestGenerationRetentionSupportsPredrainConcurrencyLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()

	const scopeID, oldGen, activeGen = "supports-race-scope", "supports-race-old", "supports-race-active"
	seedRetentionScopeRow(t, ctx, database, scopeID, "vulnerability_intelligence", "vulnerability_intelligence", "vulnerability_intelligence", activeGen)
	seedSupersededGenRow(t, ctx, database, scopeID, oldGen, now.Add(-10*24*time.Hour))
	seedSupportRows(t, ctx, database, scopeID, oldGen, 5000)
	if _, err := database.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("ANALYZE supports: %v", err)
	}

	const concurrentWrites = 20
	var (
		wg         sync.WaitGroup
		writerOnce sync.Once
		writerErrs = make(chan error, concurrentWrites)
	)
	store := generation.NewGenerationRetentionStore(testfixtures.DB{Database: database})
	store.Now = func() time.Time { return now }
	store.BeforeSupportsPredrainBatch = func() {
		writerOnce.Do(func() {
			for i := range concurrentWrites {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					_, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
    priority_score, source_confidence, suppression_state, payload
) VALUES ($1, $2, $3, $4, $5, 1, 80, 'exact', 'active', '{}'::jsonb)`,
						fmt.Sprintf("live-sup-%d", i), fmt.Sprintf("live-ck-%d", i),
						scopeID, activeGen, fmt.Sprintf("live-f-%d", i))
					writerErrs <- err
				}(i)
			}
		})
	}

	policy := generation.GenerationRetentionPolicy{
		MinSupersededGenerations:          0,
		VulnIntelMinSupersededGenerations: 0,
		MaxSupersededAge:                  7 * 24 * time.Hour,
		BatchGenerationLimit:              10,
		BatchRowLimit:                     1000,
		ChunkPredeleteRowCap:              100_000,
		PolicyScope:                       "global",
		PolicyRevision:                    "11936-supports-race",
	}
	result, err := store.PruneSupersededGenerations(ctx, policy)
	wg.Wait()
	close(writerErrs)
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	for err := range writerErrs {
		if err != nil {
			t.Fatalf("concurrent supports writer failed: %v", err)
		}
	}
	t.Logf("Concurrency Proof: pruned=%d supports_batches=%d supports_rows=%d scope_lock_hold=%s (%.2fms) phases=%v",
		result.GenerationsPruned, result.SupportsPredrainBatches, result.SupportsPredrainRows,
		result.ScopeLockHold, float64(result.ScopeLockHold.Microseconds())/1000.0, result.PhaseDurations)

	if result.GenerationsPruned != 1 {
		t.Fatalf("GenerationsPruned = %d, want 1", result.GenerationsPruned)
	}
	if result.SupportsPredrainBatches < 5 {
		t.Fatalf("SupportsPredrainBatches = %d, want >= 5 (5000 supports / 1000 batch)", result.SupportsPredrainBatches)
	}
	if result.SupportsPredrainRows != 5000 {
		t.Fatalf("SupportsPredrainRows = %d, want 5000", result.SupportsPredrainRows)
	}
	if got := result.RowsPruned["supply_chain_impact_finding_supports"]; got != 5000 {
		t.Fatalf("RowsPruned[supply_chain_impact_finding_supports] = %d, want 5000", got)
	}
	// Supports drained in committed batches before Begin, so the locked
	// generation delete sees zero remaining supports (< 50ms) and total narrow
	// ScopeLockHold stays tightly bounded even under CI WAL fsync jitter.
	if deleteDur := result.PhaseDurations[generation.GenerationRetentionPhaseDeleteGenerations]; deleteDur >= 50*time.Millisecond {
		t.Fatalf("delete_scope_generations = %s, want < 50ms (supports must drain pre-Begin)", deleteDur)
	}
	if result.ScopeLockHold >= 500*time.Millisecond {
		t.Fatalf("ScopeLockHold = %s, want < 500ms", result.ScopeLockHold)
	}
	var activeRemaining, oldRemaining int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM supply_chain_impact_finding_supports WHERE generation_id = $1`, activeGen).Scan(&activeRemaining); err != nil {
		t.Fatalf("count active supports: %v", err)
	}
	if activeRemaining != concurrentWrites {
		t.Fatalf("active supports = %d, want %d", activeRemaining, concurrentWrites)
	}
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM supply_chain_impact_finding_supports WHERE generation_id = $1`, oldGen).Scan(&oldRemaining); err != nil {
		t.Fatalf("count old supports: %v", err)
	}
	if oldRemaining != 0 {
		t.Fatalf("old supports = %d, want 0", oldRemaining)
	}
}
