// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7334 disposable PostgreSQL 18 proof of unlocked planning (own-fact pre-screen skip, fact-index probe, targeted re-lock plan shape, EPQ raced-member drop) on the migrated schema, enrolled in the live-postgres-readiness runner; bridges the family ESHU_GENERATION_RETENTION_PROOF_DSN onto ESHU_POSTGRES_TEST_DSN as the hard-ceiling proof does. local run passed all 4 tests in 5.53s wall with the migrated-schema setup on postgres:18 on 2026-10-09
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// TestGenerationRetentionPrescreenChunksOverFactGenerationsLive is #7334 fix
// 2 through the real store, with the #10020 pre-lock drain: ps-over (150 own
// facts against a limit of 100) drains two bounded pages in committed
// batches before Begin, ps-under (50 own facts) drains one short page the
// same way, then both fit, so the same pass prunes both generations whole.
// The pre-screen SQL is also queried directly to pin its
// per-generation counts.
func TestGenerationRetentionPrescreenChunksOverFactGenerationsLive(t *testing.T) {
	// Bridge the live-postgres-readiness runner's family DSN onto the shared
	// helper's generic variable, as TestGenerationRetentionHardCeilingLive
	// does. Local runs keep using ESHU_POSTGRES_TEST_DSN directly.
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)

	seedPrescreenGeneration(t, ctx, database, "ps-over", old, 150)
	seedPrescreenGeneration(t, ctx, database, "ps-under", old, 50)

	got := map[string]int64{}
	rows, err := database.QueryContext(ctx, statements.PrescreenOwnRows,
		[]string{"ps-over-g0", "ps-under-g0", "ps-missing-g0"})
	if err != nil {
		t.Fatalf("pre-screen query: %v", err)
	}
	for rows.Next() {
		var generationID string
		var count int64
		if err := rows.Scan(&generationID, &count); err != nil {
			_ = rows.Close()
			t.Fatalf("pre-screen scan: %v", err)
		}
		got[generationID] = count
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("pre-screen query: %v", err)
	}
	if got["ps-over-g0"] != 150 || got["ps-under-g0"] != 50 {
		t.Fatalf("pre-screen counts = %v, want ps-over-g0 150 and ps-under-g0 50", got)
	}
	// ps-missing-g0 has no generation row: the LEFT JOIN shape must still
	// report it with a zero count rather than dropping it.
	if count, ok := got["ps-missing-g0"]; !ok || count != 0 {
		t.Fatalf("pre-screen counts = %v, want ps-missing-g0 present with 0", got)
	}

	store := generation.NewGenerationRetentionStore(testfixtures.DB{Database: database})
	store.Now = func() time.Time { return now }
	result, err := store.PruneSupersededGenerations(ctx, generation.GenerationRetentionPolicy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100,
		PolicyScope:              "global",
		PolicyRevision:           "10020-prescreen-predrain-live",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 2 {
		t.Fatalf("GenerationsPruned = %d, want 2 (both fit after the drain)", result.GenerationsPruned)
	}
	if len(result.Skipped) != 0 {
		t.Fatalf("Skipped = %v, want none (both drained generations fit and prune whole)", result.Skipped)
	}
	// All 200 facts predrained (150 over + 50 under); the recount sees
	// nothing left to count, so the in-txn delete finds an empty batch.
	if got := result.RowsPruned["fact_records"]; got != 200 {
		t.Fatalf("RowsPruned[fact_records] = %d, want 200 (all predrained)", got)
	}
	if result.ChunkPredeleteBatches != 3 {
		t.Fatalf("ChunkPredeleteBatches = %d, want 3 (over 100 + 50, under short 50)", result.ChunkPredeleteBatches)
	}
	if got := result.PredrainedOverLimitGenerations; got != 1 {
		t.Fatalf("PredrainedOverLimitGenerations = %d, want 1 (ps-over was over-limit at the predrain read; ps-under was not)", got)
	}
	if result.ScopeLockHold <= 0 {
		t.Fatal("ScopeLockHold <= 0, want the final prune's measured narrow hold")
	}
	remaining := remainingScopeGenerations(t, ctx, database, []string{"ps-over-g0", "ps-under-g0"})
	if len(remaining) != 0 {
		t.Fatalf("remaining generations = %v, want none pruned whole", remaining)
	}
	if facts := countScopeGenerationFacts(t, ctx, database, "ps-over", "ps-over-g0"); facts != 0 {
		t.Fatalf("ps-over facts = %d, want 0 (drained, then pruned whole)", facts)
	}
}

// seedPrescreenGeneration seeds scopeID with one superseded generation
// carrying facts own fact rows.
func seedPrescreenGeneration(t *testing.T, ctx context.Context, database *sql.DB, scopeID string, old time.Time, facts int) {
	t.Helper()
	testfixtures.SeedScope(t, ctx, database, scopeID)
	generationID := scopeID + "-g0"
	testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, generationID, old)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'prescreen/' || $1 || '/' || i, $1, $2, 'repository', 'k' || i, 'git', 'k' || i, now(), now(), '{}'::jsonb, fact_domain_family('repository')
FROM generate_series(1, $3) AS i`,
		scopeID, generationID, facts,
	); err != nil {
		t.Fatalf("seed facts: %v", err)
	}
}

// generationRetentionPrescreenSeededSeqScan is a guard-sensitivity fixture
// only, never shipped: it mechanically replaces the pre-screen's indexed
// (scope_id, generation_id) join with an unindexed payload filter, so the
// fact_records access must become a sequential scan. Derived from the shipped
// constant by one exact substring replacement, not hand-copied, so it tracks
// the production query's other text.
var generationRetentionPrescreenSeededSeqScan = mustSeedPrescreenSeqScan(statements.PrescreenOwnRows)

func mustSeedPrescreenSeqScan(shipped string) string {
	seeded := strings.Replace(shipped, `ON row.scope_id = generation.scope_id
 AND row.generation_id = candidate.generation_id`, `ON row.payload::text LIKE '%seeded-prescreen-violation%'`, 1)
	if seeded == shipped {
		panic("mustSeedPrescreenSeqScan: fact_records join text not found in the shipped query")
	}
	return seeded
}

// TestGenerationRetentionPrescreenProbesFactIndexLive pins the pre-screen's
// access path: every fact_records scan in its plan must be index-backed, so
// the pre-screen stays a cheap probe at any table size. The seeded
// payload-filter variant must make the same guard fail, proving the guard
// can see the sequential scan it exists to catch.
func TestGenerationRetentionPrescreenProbesFactIndexLive(t *testing.T) {
	// Bridge the live-postgres-readiness runner's family DSN onto the shared
	// helper's generic variable, as TestGenerationRetentionHardCeilingLive
	// does. Local runs keep using ESHU_POSTGRES_TEST_DSN directly.
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	database, ctx := openGenerationRetentionMigratedSchema(t)
	old := time.Now().UTC().Add(-10 * 24 * time.Hour)

	seedPrescreenGeneration(t, ctx, database, "ps-plan", old, 2000)
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	plan := retentionExplainJSON(t, ctx, database,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statements.PrescreenOwnRows, []string{"ps-plan-g0"})
	if violations := retentionFactRecordsSeqScanViolations(plan); len(violations) != 0 {
		t.Fatalf("pre-screen plan scans fact_records without an index: %v", violations)
	}

	seeded := retentionExplainJSON(t, ctx, database,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+generationRetentionPrescreenSeededSeqScan, []string{"ps-plan-g0"})
	if violations := retentionFactRecordsSeqScanViolations(seeded); len(violations) == 0 {
		t.Fatal("seeded payload-filter pre-screen shows no sequential scan; the guard cannot see the defect it exists to catch")
	}
}

// retentionFactRecordsRelationPattern matches fact_records and its eight
// domain_family LIST-partition leaves (#13647). A partitioned parent never
// appears as a scan node's "Relation Name"; the planner reports the leaf.
var retentionFactRecordsRelationPattern = regexp.MustCompile(
	`^fact_records(_(code|cloud_infra|documentation|identity_secrets|kubernetes_runtime|operations|reducer_derived|supply_chain))?$`)

// retentionFactRecordsSeqScanViolations walks plan and reports every scan
// node on fact_records, or on one of its partition leaves, that is not
// index-backed.
func retentionFactRecordsSeqScanViolations(plan map[string]any) []string {
	var violations []string
	walkRetentionPlanNodes(plan, func(node map[string]any) {
		relation, _ := node["Relation Name"].(string)
		if !retentionFactRecordsRelationPattern.MatchString(relation) {
			return
		}
		nodeType, _ := node["Node Type"].(string)
		// A scan of an analyzed, empty partition leaf costs 0.00: it reads no
		// pages, so it cannot regress with table size. Only a leaf that holds
		// data and is scanned without an index is a violation.
		if cost, _ := node["Total Cost"].(float64); !strings.Contains(nodeType, "Index") && cost > 0 {
			violations = append(violations, relation+" "+nodeType+", want an index-backed scan")
		}
	})
	return violations
}

// generationRetentionTargetedSeededUnordered is a guard-sensitivity fixture
// only, never shipped: it mechanically strips the targeted lock's ORDER BY,
// so the order-clause guard must flag it. Derived from the shipped constant
// by one exact substring replacement, not hand-copied.
var generationRetentionTargetedSeededUnordered = mustSeedTargetedUnordered(statements.TargetedCandidateLock)

func mustSeedTargetedUnordered(shipped string) string {
	seeded := strings.Replace(shipped, "ORDER BY generation.scope_id, generation.generation_id\n", "", 1)
	if seeded == shipped {
		panic("mustSeedTargetedUnordered: ORDER BY text not found in the shipped query")
	}
	return seeded
}

// generationRetentionTargetedSeededNoLock is a guard-sensitivity fixture
// only, never shipped: it mechanically strips the targeted lock's FOR
// UPDATE, so the plan must lose its LockRows node. Derived from the shipped
// constant by one exact substring replacement, not hand-copied.
var generationRetentionTargetedSeededNoLock = mustSeedTargetedNoLock(statements.TargetedCandidateLock)

func mustSeedTargetedNoLock(shipped string) string {
	seeded := strings.Replace(shipped, "FOR UPDATE OF generation, scope SKIP LOCKED\n", "", 1)
	if seeded == shipped {
		panic("mustSeedTargetedNoLock: FOR UPDATE text not found in the shipped query")
	}
	return seeded
}

// TestGenerationRetentionTargetedLockPlanShapeLive pins the re-lock's two
// lock-ordering clauses: ORDER BY (scope_id, generation_id), so two
// overlapping passes lock rows in the same sequence however the planner
// satisfies the order (today an ordered scan on
// scope_generations_scope_generation_idx, no Sort node), and FOR UPDATE ..
// SKIP LOCKED, which must surface as a LockRows plan node. Each seeded
// variant must make its own guard fail.
func TestGenerationRetentionTargetedLockPlanShapeLive(t *testing.T) {
	// Bridge the live-postgres-readiness runner's family DSN onto the shared
	// helper's generic variable, as TestGenerationRetentionHardCeilingLive
	// does. Local runs keep using ESHU_POSTGRES_TEST_DSN directly.
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)
	cutoff := now.Add(-7 * 24 * time.Hour)
	hardCutoff := now.Add(-90 * 24 * time.Hour)

	for i := 0; i < 3; i++ {
		scopeID := retentionSelectionScopeID("rlock", i)
		testfixtures.SeedScope(t, ctx, database, scopeID)
		testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, scopeID+"-g0", old)
	}
	args := []any{
		cutoff,
		0,
		[]string{},
		[]string{"rlock-00", "rlock-01", "rlock-02"},
		[]string{"rlock-00-g0", "rlock-01-g0", "rlock-02-g0"},
		hardCutoff,
		0,
		cutoff,
		cutoff,
	}

	if violations := targetedLockOrderViolations(statements.TargetedCandidateLock); len(violations) != 0 {
		t.Fatalf("targeted lock order clauses: %v", violations)
	}
	if violations := targetedLockOrderViolations(generationRetentionTargetedSeededUnordered); len(violations) == 0 {
		t.Fatal("seeded unordered targeted lock passes the order guard; the guard cannot see the defect it exists to catch")
	}

	plan := retentionExplainJSON(t, ctx, database,
		"EXPLAIN (FORMAT JSON) "+statements.TargetedCandidateLock, args...)
	if !retentionPlanHasNodeType(plan, "LockRows") {
		t.Fatal("targeted lock plan has no LockRows node; FOR UPDATE is gone")
	}
	seeded := retentionExplainJSON(t, ctx, database,
		"EXPLAIN (FORMAT JSON) "+generationRetentionTargetedSeededNoLock, args...)
	if retentionPlanHasNodeType(seeded, "LockRows") {
		t.Fatal("seeded unlocked targeted lock still plans a LockRows node; the guard cannot see the defect it exists to catch")
	}
}

// targetedLockOrderViolations reports the lock-ordering clauses missing from
// sql: the deterministic ORDER BY and the SKIP LOCKED lock clause.
func targetedLockOrderViolations(sql string) []string {
	var violations []string
	if !strings.Contains(sql, "ORDER BY generation.scope_id, generation.generation_id") {
		violations = append(violations, "no ORDER BY generation.scope_id, generation.generation_id; concurrent passes can lock rows in different orders")
	}
	if !strings.Contains(sql, "FOR UPDATE OF generation, scope SKIP LOCKED") {
		violations = append(violations, "no FOR UPDATE OF generation, scope SKIP LOCKED; the re-lock can block or miss its rows")
	}
	return violations
}

// retentionPlanHasNodeType reports whether plan contains a node of nodeType.
func retentionPlanHasNodeType(plan map[string]any, nodeType string) bool {
	found := false
	walkRetentionPlanNodes(plan, func(node map[string]any) {
		found = found || node["Node Type"] == nodeType
	})
	return found
}

// walkRetentionPlanNodes visits node and every descendant in an EXPLAIN
// (FORMAT JSON) plan tree.
func walkRetentionPlanNodes(node map[string]any, visit func(map[string]any)) {
	visit(node)
	children, _ := node["Plans"].([]any)
	for _, child := range children {
		if childNode, ok := child.(map[string]any); ok {
			walkRetentionPlanNodes(childNode, visit)
		}
	}
}

// retentionExplainJSON runs an EXPLAIN (FORMAT JSON) statement and decodes
// its plan tree.
func retentionExplainJSON(t *testing.T, ctx context.Context, database *sql.DB, statement string, args ...any) map[string]any {
	t.Helper()
	var raw []byte
	if err := database.QueryRowContext(ctx, statement, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var root []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &root); err != nil || len(root) != 1 {
		t.Fatalf("decode plan: %v", err)
	}
	return root[0].Plan
}

const evalPlanQualMirrorMarker = "/* evalplanqual-retention-mirror */"

// generationRetentionTargetedQueryBlockingLock derives, from the shipped
// constant, the targeted re-lock's exact lock clause with SKIP LOCKED
// removed, so the race case below forces the EvalPlanQual recheck
// deterministically (the same technique as
// statements.CandidateQueryBlockingLock in the P5 proof).
var generationRetentionTargetedQueryBlockingLock = evalPlanQualMirrorMarker + "\n" + strings.Replace(
	statements.TargetedCandidateLock,
	"FOR UPDATE OF generation, scope SKIP LOCKED",
	"FOR UPDATE OF generation, scope",
	1,
)

func init() {
	if strings.TrimPrefix(generationRetentionTargetedQueryBlockingLock, evalPlanQualMirrorMarker+"\n") == statements.TargetedCandidateLock {
		panic("generationRetentionTargetedQueryBlockingLock: shipped query text changed, the derived blocking-lock mirror no longer differs")
	}
}

// TestGenerationRetentionTargetedLockEvalPlanQualDropsRacedMembersLive is the
// multi-row targeted re-lock's EvalPlanQual coverage: a member that is
// deleted-and-committed, or reactivated-and-committed, by another session
// between the re-lock's snapshot and its row lock must be dropped, while an
// untouched bystander member of the same set is still locked.
func TestGenerationRetentionTargetedLockEvalPlanQualDropsRacedMembersLive(t *testing.T) {
	// Bridge the live-postgres-readiness runner's family DSN onto the shared
	// helper's generic variable, as TestGenerationRetentionHardCeilingLive
	// does. Local runs keep using ESHU_POSTGRES_TEST_DSN directly.
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()
	cutoff := now.Add(-7 * 24 * time.Hour)
	hardCutoff := now.Add(-90 * 24 * time.Hour)
	old := now.Add(-10 * 24 * time.Hour)

	t.Run("pruned-and-committed-by-another-session", func(t *testing.T) {
		scopeID, racedID, bystanderID := "epq-rlock-del", "epq-rlock-del-g0", "epq-rlock-del-g1"
		seedTargetedRaceSet(t, ctx, database, scopeID, racedID, bystanderID, old)

		locked := runTargetedLockRaceCase(t, ctx, database, scopeID, racedID, bystanderID, cutoff, hardCutoff, func(holder *sql.Tx) {
			if _, err := holder.ExecContext(context.Background(), `DELETE FROM scope_generations WHERE generation_id = $1`, racedID); err != nil {
				t.Fatalf("concurrent delete: %v", err)
			}
		})
		if len(locked) != 1 || locked[0] != bystanderID {
			t.Fatalf("locked rows = %v, want [%s]: the deleted member must be dropped by EvalPlanQual", locked, bystanderID)
		}
	})

	t.Run("reactivated-by-another-session", func(t *testing.T) {
		scopeID, racedID, bystanderID := "epq-rlock-react", "epq-rlock-react-g0", "epq-rlock-react-g1"
		seedTargetedRaceSet(t, ctx, database, scopeID, racedID, bystanderID, old)

		// 'pending', not 'active': scope_generations_active_scope_idx allows
		// only one 'active' row per scope (the P5 proof's own note).
		locked := runTargetedLockRaceCase(t, ctx, database, scopeID, racedID, bystanderID, cutoff, hardCutoff, func(holder *sql.Tx) {
			if _, err := holder.ExecContext(context.Background(), `UPDATE scope_generations SET status = 'pending' WHERE generation_id = $1`, racedID); err != nil {
				t.Fatalf("concurrent reactivate: %v", err)
			}
		})
		if len(locked) != 1 || locked[0] != bystanderID {
			t.Fatalf("locked rows = %v, want [%s]: the reactivated member must be dropped by EvalPlanQual", locked, bystanderID)
		}
	})
}

// seedTargetedRaceSet seeds scopeID with two old superseded generations: the
// raced member and an untouched bystander.
func seedTargetedRaceSet(t *testing.T, ctx context.Context, database *sql.DB, scopeID, racedID, bystanderID string, old time.Time) {
	t.Helper()
	testfixtures.SeedScope(t, ctx, database, scopeID)
	testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, racedID, old)
	testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, bystanderID, old.Add(-time.Hour))
}

// runTargetedLockRaceCase holds racedID's row FOR UPDATE from a second
// connection, starts the blocking-lock mirror of the targeted re-lock over
// the (raced, bystander) set (which must then block waiting for that row),
// lets it settle into the wait, applies race (the concurrent write) and
// commits the holder, then waits for the mirror query and returns the
// generation ids it ended up locking.
func runTargetedLockRaceCase(t *testing.T, ctx context.Context, database *sql.DB, scopeID, racedID, bystanderID string, cutoff, hardCutoff time.Time, race func(holder *sql.Tx)) []string {
	t.Helper()
	holder, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("holder begin: %v", err)
	}
	if _, err := holder.ExecContext(ctx, `SELECT generation_id FROM scope_generations WHERE generation_id = $1 FOR UPDATE`, racedID); err != nil {
		t.Fatalf("holder lock: %v", err)
	}

	var (
		wg      sync.WaitGroup
		locked  []string
		lockErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			lockErr = err
			return
		}
		defer func() { _ = tx.Rollback() }()
		rows, err := tx.QueryContext(ctx, generationRetentionTargetedQueryBlockingLock,
			cutoff, 0, []string{}, []string{scopeID}, []string{racedID, bystanderID}, hardCutoff, 0, cutoff, cutoff) // blocks on the holder
		if err != nil {
			lockErr = err
			return
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var scope, gotGenerationID, scopeKind, retentionClass string
			var supersededAt, observedAt time.Time
			var uncovered, isDelta, deltaProtected bool
			var sourceCommitSHA, freshnessHint string
			if err := rows.Scan(&scope, &gotGenerationID, &scopeKind, &supersededAt, &observedAt, &uncovered,
				&sourceCommitSHA, &isDelta, &freshnessHint, &deltaProtected, &retentionClass); err != nil {
				lockErr = err
				return
			}
			locked = append(locked, gotGenerationID)
		}
		lockErr = rows.Err()
	}()

	// Poll for the mirror's own backend actually waiting on the holder's row
	// lock: a fixed sleep could pass without the mirror ever reaching its
	// blocking lock, and the assertions would then pass without exercising
	// the EvalPlanQual recheck (the P5 proof's own note).
	waitForMirrorLockWait(t, ctx, database)
	race(holder)
	if err := holder.Commit(); err != nil {
		t.Fatalf("holder commit: %v", err)
	}

	wg.Wait()
	if lockErr != nil {
		t.Fatalf("mirror query: %v", lockErr)
	}
	return locked
}
