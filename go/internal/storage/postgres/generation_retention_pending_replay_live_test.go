// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

const pendingReplayProofSkip = "set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12049 pending-replay retention Postgres proof"

// targetedCandidateLockBlockingMirror derives, from the shipped
// TargetedCandidateLock constant, the exact same lock statement with SKIP
// LOCKED removed so a two-session test can deterministically force Postgres
// EvalPlanQual on a concurrent commit between snapshot and row lock.
var targetedCandidateLockBlockingMirror = strings.Replace(
	statements.TargetedCandidateLock,
	"FOR UPDATE OF generation, scope SKIP LOCKED",
	"FOR UPDATE OF generation, scope",
	1,
)

func init() {
	if targetedCandidateLockBlockingMirror == statements.TargetedCandidateLock {
		panic("targetedCandidateLockBlockingMirror: shipped TargetedCandidateLock text changed")
	}
}

// openPendingReplayProofDB opens an isolated disposable bootstrapped database
// through the postgres-scheduled-live readiness opt-in (ESHU_REDUCER_FAIRNESS_PROOF_DSN
// or ESHU_POSTGRES_DSN), so the proof runs in CI without skipping when
// ESHU_POSTGRES_DISPOSABLE is unset.
func openPendingReplayProofDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip(pendingReplayProofSkip)
	}
	database, _ := openReducerFairnessDBWithSchema(t, context.Background(), dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

// TestGenerationRetentionSparesReplayedPendingFailedGenerationLive proves #12049
// on live PostgreSQL 18:
//   - Replaying a dead-letter projector row on a never-activated failed
//     generation older than FailedMaxAge (168h) sets the work row to 'pending'
//     without modifying scope_generations.
//   - PruneSupersededGenerations with the default policy spares that failed
//     generation, its pending work row, its facts, and its search-index rows.
//   - A control never-activated failed generation with only a dead-letter row
//     IS pruned.
//   - Scope is the failed class only: an eligible superseded generation with a
//     stale pending work row IS still pruned.
//   - The search-index pre-delete mirror (indexretention.Drain) also refuses a
//     failed generation with pending work while draining an un-replayed control.
func TestGenerationRetentionSparesReplayedPendingFailedGenerationLive(t *testing.T) {
	database, ctx := openPendingReplayProofDB(t)
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)

	// 1. Failed generation whose dead-letter work row will be replayed to pending.
	const replayedScope, replayedGen, replayedWork = "replay-failed", "replay-failed-g1", "projector_replay-failed_replay-failed-g1"
	seedRetentionScopeRow(t, ctx, database, replayedScope, "repository", "git", "git", replayedScope+"-active")
	execSQL(t, ctx, database,
		`UPDATE scope_generations SET projection_write_started_at = $1, activated_at = $1 WHERE generation_id = $2`,
		now.Add(-15*24*time.Hour), replayedScope+"-active")
	seedFailedGenRow(t, ctx, database, replayedScope, replayedGen, old, nil)
	seedFailedProjectorWorkRow(t, ctx, database, replayedWork, replayedScope, replayedGen, "dead_letter", 3, old)
	seedPendingReplayFactAndSearchRows(t, ctx, database, replayedScope, replayedGen)

	// 2. Control failed generation (> 168h, dead_letter, NOT replayed): must be pruned.
	const controlScope, controlGen, controlWork = "replay-control", "replay-control-g1", "projector_replay-control_replay-control-g1"
	seedRetentionScopeRow(t, ctx, database, controlScope, "repository", "git", "git", controlScope+"-active")
	seedFailedGenRow(t, ctx, database, controlScope, controlGen, old, nil)
	seedFailedProjectorWorkRow(t, ctx, database, controlWork, controlScope, controlGen, "dead_letter", 3, old)
	seedPendingReplayFactAndSearchRows(t, ctx, database, controlScope, controlGen)

	// 3. Control superseded generation (deactivated > 24h) with a stale pending row:
	// scope of pending protection is the failed class only, so this MUST still prune.
	const supScope, supGen, supWork = "sup-stale-pending", "sup-stale-pending-g1", "projector_sup-stale-pending_sup-stale-pending-g1"
	seedRetentionScopeRow(t, ctx, database, supScope, "repository", "git", "git", "")
	seedSupersededGenRow(t, ctx, database, supScope, supGen, now.Add(-48*time.Hour))
	seedFailedProjectorWorkRow(t, ctx, database, supWork, supScope, supGen, "pending", 0, now.Add(-48*time.Hour))

	// Replay only the replayedScope dead-letter row through the shipped RecoveryStore.
	recoveryStore := NewRecoveryStore(SQLDB{DB: database})
	replayResult, err := recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
		Stage:    recovery.StageProjector,
		ScopeIDs: []string{replayedScope},
	}, now)
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v", err)
	}
	if replayResult.Replayed != 1 {
		t.Fatalf("ReplayFailedWorkItems().Replayed = %d, want 1", replayResult.Replayed)
	}

	// Replay must NOT write scope_generations: the generation stays failed/never-activated.
	var genStatus string
	var activatedAt sql.NullTime
	if err := database.QueryRowContext(ctx,
		`SELECT status, activated_at FROM scope_generations WHERE generation_id = $1`, replayedGen,
	).Scan(&genStatus, &activatedAt); err != nil {
		t.Fatalf("read replayed generation: %v", err)
	}
	if genStatus != "failed" || activatedAt.Valid {
		t.Fatalf("after replay scope_generations = (%q, activated=%v), want (failed, false)", genStatus, activatedAt.Valid)
	}
	assertPendingReplayWorkStatus(t, ctx, database, replayedWork, "pending")

	// Verify the search-index retention mirror directly on the replayed failed generation.
	budget := &indexretention.Budget{RowCap: 1000, Deadline: now.Add(time.Minute)}
	drainReport, err := indexretention.Drain(ctx, SQLDB{DB: database}, indexretention.Generation{
		ScopeID:      replayedScope,
		GenerationID: replayedGen,
	}, budget)
	if err != nil {
		t.Fatalf("indexretention.Drain(replayed) error = %v", err)
	}
	if drainReport.Outcome != indexretention.OutcomeIneligible || drainReport.Rows() != 0 {
		t.Fatalf("indexretention.Drain(replayed) = %+v, want OutcomeIneligible with 0 rows deleted", drainReport)
	}

	// Run PruneSupersededGenerations with the default policy.
	store := NewGenerationRetentionStore(SQLDB{DB: database})
	store.Now = func() time.Time { return now }
	result, err := store.PruneSupersededGenerations(ctx, DefaultGenerationRetentionPolicy())
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 2 {
		t.Fatalf("GenerationsPruned = %d, want 2 (control failed + superseded stale pending); by_class=%v skipped=%v",
			result.GenerationsPruned, result.GenerationsPrunedByClass, result.Skipped)
	}
	if got := result.GenerationsPrunedByClass[GenerationRetentionClassFailed]; got != 1 {
		t.Errorf("GenerationsPrunedByClass[failed] = %d, want 1 (control only)", got)
	}
	if got := result.GenerationsPrunedByClass[GenerationRetentionClassDeactivated]; got != 1 {
		t.Errorf("GenerationsPrunedByClass[deactivated] = %d, want 1 (superseded with stale pending)", got)
	}

	// Replayed failed generation, its pending work row, facts, and search index MUST survive.
	assertGenExists(t, ctx, database, replayedGen, true)
	assertPendingReplayWorkStatus(t, ctx, database, replayedWork, "pending")
	assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, replayedGen, 2)
	assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM eshu_search_index_documents WHERE generation_id = $1`, replayedGen, 1)
	assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM eshu_search_index_terms WHERE generation_id = $1`, replayedGen, 1)

	// Both controls MUST be pruned.
	assertGenExists(t, ctx, database, controlGen, false)
	assertGenExists(t, ctx, database, supGen, false)

	// A follow-up pass with only the replayed failed generation left prunes 0.
	second, err := store.PruneSupersededGenerations(ctx, DefaultGenerationRetentionPolicy())
	if err != nil {
		t.Fatalf("second PruneSupersededGenerations() error = %v", err)
	}
	if second.GenerationsPruned != 0 {
		t.Fatalf("second GenerationsPruned = %d, want 0", second.GenerationsPruned)
	}
	assertGenExists(t, ctx, database, replayedGen, true)
	assertPendingReplayWorkStatus(t, ctx, database, replayedWork, "pending")
}

// TestGenerationRetentionRelockConcurrentClaimAndWriteMarkerInterleavingLive
// proves the two-session PostgreSQL 18.6 interleaving required by #12049:
//  1. A concurrent claim + write-start marker committing between
//     TargetedCandidateLock's snapshot and its row lock on scope_generations
//     is caught by EvalPlanQual on the locked generation relation.
//  2. A concurrent dead-letter replay (to 'pending') or claim (to 'claimed')
//     committing while PruneSupersededGenerations holds scope_generations and
//     waits on fact_work_items is caught AFTER locking the work rows, sparing
//     the generation and its facts/work row while pruning an unaffected control.
//  3. The same post-work-lock recheck in predrainChunkBatch spares a failed
//     generation's facts when a replay/claim commits mid-drain.
func TestGenerationRetentionRelockConcurrentClaimAndWriteMarkerInterleavingLive(t *testing.T) {
	database, ctx := openPendingReplayProofDB(t)
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)

	t.Run("relock_epq_rechecks_write_marker_on_locked_generation", func(t *testing.T) {
		const scopeID, genID, workID = "epq-marker-scope", "epq-marker-g1", "projector_epq-marker-scope_epq-marker-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		execSQL(t, ctx, database,
			`UPDATE scope_generations SET projection_write_started_at = $1, activated_at = $1 WHERE generation_id = $2`,
			now.Add(-15*24*time.Hour), scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 1, old)

		// Session B holds the generation row lock while Session A takes its
		// TargetedCandidateLock snapshot (seeing projection_write_started_at IS NULL
		// and dead_letter) and blocks waiting for FOR UPDATE OF generation, scope.
		holder, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("holder begin: %v", err)
		}
		defer func() { _ = holder.Rollback() }()
		if _, err := holder.ExecContext(ctx,
			`SELECT generation_id FROM scope_generations WHERE generation_id = $1 FOR UPDATE`, genID); err != nil {
			t.Fatalf("holder lock generation: %v", err)
		}

		policy := DefaultGenerationRetentionPolicy()
		var (
			wg        sync.WaitGroup
			relockRes []generationRetentionCandidate
			relockErr error
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				relockErr = err
				return
			}
			defer func() { _ = tx.Rollback() }()
			rows, err := tx.QueryContext(ctx, targetedCandidateLockBlockingMirror,
				policy.targetedLockArgs(now, []string{}, []string{scopeID}, []string{genID})...)
			if err != nil {
				relockErr = err
				return
			}
			relockRes, relockErr = scanRetentionCandidates(rows)
		}()

		waitForPendingReplayLockWait(t, ctx, database, "retention: targeted candidate lock")

		// Session B commits: replay/claim on fact_work_items + write-start marker on scope_generations.
		if _, err := holder.ExecContext(ctx,
			`UPDATE fact_work_items SET status = 'claimed', lease_owner = 'projector', attempt_count = 2, updated_at = $2 WHERE work_item_id = $1`,
			workID, now); err != nil {
			t.Fatalf("holder claim work: %v", err)
		}
		if _, err := holder.ExecContext(ctx,
			`UPDATE scope_generations SET projection_write_started_at = $2 WHERE generation_id = $1`,
			genID, now); err != nil {
			t.Fatalf("holder set write marker: %v", err)
		}
		if err := holder.Commit(); err != nil {
			t.Fatalf("holder commit: %v", err)
		}

		wg.Wait()
		if relockErr != nil {
			t.Fatalf("targeted lock mirror: %v", relockErr)
		}
		for _, candidate := range relockRes {
			if candidate.generationID == genID && !candidate.uncovered && !candidate.deltaProtected {
				t.Fatalf("TargetedCandidateLock returned %s as prunable after concurrent write-start marker commit: %+v", genID, relockRes)
			}
		}
	})

	for _, tc := range []struct {
		name           string
		commitStatus   string
		setLeaseOwner  bool
		setWriteMarker bool
	}{
		{name: "concurrent_replay_to_pending_caught_after_work_lock", commitStatus: "pending"},
		{name: "concurrent_claim_caught_after_work_lock", commitStatus: "claimed", setLeaseOwner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scopeID := "race-" + tc.commitStatus + "-target"
			genID := scopeID + "-g1"
			workID := "projector_" + scopeID + "_" + genID
			okScopeID := "race-" + tc.commitStatus + "-control"
			okGenID := okScopeID + "-g1"
			okWorkID := "projector_" + okScopeID + "_" + okGenID

			seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
			seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
			seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)

			seedRetentionScopeRow(t, ctx, database, okScopeID, "repository", "git", "git", okScopeID+"-active")
			seedFailedGenRow(t, ctx, database, okScopeID, okGenID, old, nil)
			seedFailedProjectorWorkRow(t, ctx, database, okWorkID, okScopeID, okGenID, "dead_letter", 2, old)

			// Run PruneSupersededGenerations with beforeTargetedLock starting Session B:
			// Session B updates fact_work_items (without touching scope_generations!)
			// and holds its lock uncommitted so TargetedCandidateLock sees dead_letter
			// and locks scope_generations. Once retention blocks on fact_work_items,
			// Session B commits the replay/claim. Retention must recheck AFTER locking
			// the work row and spare genID while still pruning okGenID.
			var (
				raceWg  sync.WaitGroup
				raceErr error
				once    sync.Once
			)
			store := NewGenerationRetentionStore(SQLDB{DB: database})
			store.Now = func() time.Time { return now }
			store.beforeTargetedLock = func() {
				once.Do(func() {
					txB, err := database.BeginTx(ctx, nil)
					if err != nil {
						raceErr = fmt.Errorf("session B begin: %w", err)
						return
					}
					if tc.setLeaseOwner {
						_, err = txB.ExecContext(ctx,
							`UPDATE fact_work_items SET status = $2, lease_owner = 'projector', attempt_count = 3, updated_at = $3 WHERE work_item_id = $1`,
							workID, tc.commitStatus, now)
					} else {
						_, err = txB.ExecContext(ctx,
							`UPDATE fact_work_items SET status = $2, lease_owner = NULL, claim_until = NULL, updated_at = $3 WHERE work_item_id = $1`,
							workID, tc.commitStatus, now)
					}
					if err != nil {
						_ = txB.Rollback()
						raceErr = fmt.Errorf("session B update work: %w", err)
						return
					}
					raceWg.Add(1)
					go func() {
						defer raceWg.Done()
						defer func() { _ = txB.Rollback() }()
						waitForPendingReplayLockWait(t, ctx, database, "fact_work_items")
						if err := txB.Commit(); err != nil {
							raceErr = fmt.Errorf("session B commit: %w", err)
						}
					}()
				})
			}

			// Disable predrain fact-volume deletion by setting BatchRowLimit high enough
			// and seeding facts only after predrain, OR keep facts and let predrain skip
			// via the same work-lock guard: here we test the prune transaction relock
			// directly by running with 0 search/chunk work pre-seeded on okGenID and
			// using a clean policy where both reach relock.
			// Note: predrainChunkedGenerations runs BEFORE beforeTargetedLock and would
			// drain genID's facts if they exist before beforeTargetedLock; so verify
			// predrain safety in its own dedicated subtest below, and seed genID's
			// facts inside beforeTargetedLock (or keep 0 facts here) so relock itself
			// is exercised on an intact generation!
			result, err := store.PruneSupersededGenerations(ctx, DefaultGenerationRetentionPolicy())
			raceWg.Wait()
			if raceErr != nil {
				t.Fatalf("session B race error: %v", raceErr)
			}
			if err != nil {
				t.Fatalf("PruneSupersededGenerations() error = %v", err)
			}
			if result.GenerationsPruned != 1 {
				t.Fatalf("GenerationsPruned = %d, want 1 (control only; target %s must survive concurrent %s)",
					result.GenerationsPruned, genID, tc.commitStatus)
			}
			assertGenExists(t, ctx, database, genID, true)
			assertPendingReplayWorkStatus(t, ctx, database, workID, tc.commitStatus)
			assertGenExists(t, ctx, database, okGenID, false)
		})
	}

	t.Run("predrain_rechecks_work_status_after_work_lock", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-replay-scope", "predrain-replay-g1", "projector_predrain-replay-scope_predrain-replay-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		seedPendingReplayFactAndSearchRows(t, ctx, database, scopeID, genID)

		// Replay the work row to 'pending' before predrainChunkBatch runs, simulating
		// a replay that lands between readChunkPredrainCandidates and predrainChunkBatch.
		execSQL(t, ctx, database,
			`UPDATE fact_work_items SET status = 'pending', lease_owner = NULL, claim_until = NULL, updated_at = $2 WHERE work_item_id = $1`,
			workID, now)

		store := NewGenerationRetentionStore(SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		policy := DefaultGenerationRetentionPolicy()
		target := generationRetentionCandidate{
			scopeID:        scopeID,
			generationID:   genID,
			scopeKind:      "repository",
			supersededAt:   old,
			observedAt:     old,
			retentionClass: GenerationRetentionClassFailed,
		}
		batchRes, err := store.predrainChunkBatch(ctx, SQLDB{DB: database}, now, policy, target, 100)
		if err != nil {
			t.Fatalf("predrainChunkBatch() error = %v", err)
		}
		if batchRes.committed || batchRes.chunk.factsDeleted != 0 {
			t.Fatalf("predrainChunkBatch() = %+v, want uncommitted with 0 facts deleted", batchRes)
		}
		assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, genID, 2)
	})

	t.Run("predrain_concurrent_replay_caught_after_work_lock", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-race-scope", "predrain-race-g1", "projector_predrain-race-scope_predrain-race-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		seedPendingReplayFactAndSearchRows(t, ctx, database, scopeID, genID)

		// Hold an uncommitted replay on fact_work_items while predrainChunkBatch
		// takes its generation lock (seeing dead_letter), then commit once predrain
		// blocks on fact_work_items in generationRetentionChunkPredrainWorkLockQuery.
		txB, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("session B begin: %v", err)
		}
		defer func() { _ = txB.Rollback() }()
		if _, err := txB.ExecContext(ctx,
			`UPDATE fact_work_items SET status = 'pending', lease_owner = NULL, claim_until = NULL, updated_at = $2 WHERE work_item_id = $1`,
			workID, now); err != nil {
			t.Fatalf("session B update work: %v", err)
		}

		var (
			wg      sync.WaitGroup
			raceErr error
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			waitForPendingReplayLockWait(t, ctx, database, statements.LockAndRecheckCandidateWorkMarker)
			if err := txB.Commit(); err != nil {
				raceErr = err
			}
		}()

		store := NewGenerationRetentionStore(SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		policy := DefaultGenerationRetentionPolicy()
		target := generationRetentionCandidate{
			scopeID:        scopeID,
			generationID:   genID,
			scopeKind:      "repository",
			supersededAt:   old,
			observedAt:     old,
			retentionClass: GenerationRetentionClassFailed,
		}
		batchRes, err := store.predrainChunkBatch(ctx, SQLDB{DB: database}, now, policy, target, 100)
		wg.Wait()
		if raceErr != nil {
			t.Fatalf("session B commit: %v", raceErr)
		}
		if err != nil {
			t.Fatalf("predrainChunkBatch() error = %v", err)
		}
		if batchRes.committed || batchRes.chunk.factsDeleted != 0 {
			t.Fatalf("predrainChunkBatch() = %+v, want uncommitted with 0 facts deleted", batchRes)
		}
		assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, genID, 2)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "pending")
	})
}

// TestGenerationRetentionPendingReplayExplainCaptureLive optionally dumps
// EXPLAIN (ANALYZE, BUFFERS) for all four lockstep statements when
// ESHU_EXPLAIN_OUT_FILE is set, and asserts index/plan invariants on every run.
func TestGenerationRetentionPendingReplayExplainCaptureLive(t *testing.T) {
	database, ctx := openPendingReplayProofDB(t)
	now := time.Now().UTC()
	seedSmartRetentionPlanFixture(t, ctx, database)
	// Add realistic historical succeeded work rows plus pending work rows on 5
	// failed generations so Postgres chooses index plans over fact_work_items.
	execSQL(t, ctx, database, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
SELECT 'work-hist-' || s || '-' || g || '-' || n, 'repo-' || s, 'repo-' || s || '-g' || g, 'reducer', 'code_call', 'succeeded', now(), now()
FROM generate_series(1, 100) AS s, generate_series(1, 10) AS g, generate_series(1, 3) AS n`)
	execSQL(t, ctx, database, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
SELECT 'work-pending-' || n, 'repo-' || (n + 10), 'repo-' || (n + 10) || '-fail-old', 'projector', 'source_local', 'pending', now(), now()
FROM generate_series(1, 5) AS n`)
	execSQL(t, ctx, database, `
INSERT INTO eshu_search_index_documents (scope_id, generation_id, document_id, fact_id, repo_id, source_kind, content_hash, document, document_length, updated_at)
SELECT 'repo-20', 'repo-20-fail-old', 'doc-' || n, 'fact-' || n, 'repo-20', 'git', 'hash-' || n, '{}'::jsonb, 10, now()
FROM generate_series(1, 50) AS n`)
	execSQL(t, ctx, database, `
INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
SELECT 'repo-20', 'repo-20-fail-old', 'doc-' || ((n % 50) + 1), 'term-' || n, 'term-' || n, 1
FROM generate_series(1, 200) AS n`)
	execSQL(t, ctx, database, `ANALYZE ingestion_scopes, scope_generations, fact_work_items, eshu_search_index_documents, eshu_search_index_terms`)

	policy := DefaultGenerationRetentionPolicy()
	candidatePlan := explainTextLines(t, ctx, database, generationRetentionCandidateQuery, policy.candidateQueryArgs(now)...)
	relockArgs := policy.targetedLockArgs(now, []string{},
		[]string{"vuln-1", "deact-1", "repo-11", "repo-20"},
		[]string{"vuln-1-g1", "deact-1-g1", "repo-11-fail-old", "repo-20-fail-old"})
	relockPlan := explainTextLines(t, ctx, database, generationRetentionTargetedCandidateQuery, relockArgs...)
	predrainPlan := explainTextLines(t, ctx, database, generationRetentionChunkPredrainLockQuery,
		policy.targetedLockArgs(now, []string{}, []string{"repo-20"}, []string{"repo-20-fail-old"})...)
	workRecheckPlan := explainTextLines(t, ctx, database, statements.LockAndRecheckCandidateWork,
		[]string{"vuln-1-g1", "deact-1-g1", "repo-11-fail-old", "repo-20-fail-old"},
		[]string{"vuln-1", "deact-1", "repo-11", "repo-20"})

	// Search-index retention mirror EXPLAIN (same eligibleGenerationCTE shape).
	searchMirrorQuery := `-- retention: search index terms pre-delete batch (mirror EXPLAIN)
WITH eligible AS MATERIALIZED (
    SELECT 1 AS ok
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    WHERE generation.generation_id = $2
      AND generation.scope_id = $1
      AND (
          (generation.status = 'superseded' AND generation.superseded_at IS NOT NULL)
          OR (generation.status = 'failed' AND generation.activated_at IS NULL)
      )
      AND scope.active_generation_id IS DISTINCT FROM $2
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS work
          WHERE work.generation_id = $2
            AND (
                work.status IN ('claimed', 'running', 'retrying')
                OR (generation.status = 'failed' AND work.status = 'pending')
            )
      )
)
SELECT term.ctid, term.term_key, term.document_id
FROM eshu_search_index_terms AS term
WHERE term.scope_id = $1
  AND term.generation_id = $2
  AND (term.term_key, term.document_id) >= ($3::text, $4::text)
  AND EXISTS (SELECT 1 FROM eligible)
ORDER BY term.term_key, term.document_id
LIMIT $5`
	searchPlan := explainTextLines(t, ctx, database, searchMirrorQuery, "repo-20", "repo-20-fail-old", "", "", 100)

	if !strings.Contains(candidatePlan, "CTE live_work") {
		t.Fatalf("candidate plan missing CTE live_work:\n%s", candidatePlan)
	}
	if !strings.Contains(relockPlan, "LockRows") {
		t.Fatalf("relock plan missing LockRows:\n%s", relockPlan)
	}
	if !strings.Contains(predrainPlan, "LockRows") {
		t.Fatalf("predrain lock plan missing LockRows:\n%s", predrainPlan)
	}
	if !strings.Contains(workRecheckPlan, "LockRows") || !strings.Contains(workRecheckPlan, "fact_work_items_generation_idx") {
		t.Fatalf("work recheck plan missing LockRows or fact_work_items_generation_idx:\n%s", workRecheckPlan)
	}

	if outPath := strings.TrimSpace(os.Getenv("ESHU_EXPLAIN_OUT_FILE")); outPath != "" {
		report := fmt.Sprintf(
			"=== 1. CandidateQuery ===\n%s\n\n=== 2. TargetedCandidateLock ===\n%s\n\n=== 3. LockAndRecheckCandidateWork ===\n%s\n\n=== 4. ChunkPredrainLock ===\n%s\n\n=== 5. SearchIndexMirror ===\n%s\n",
			candidatePlan, relockPlan, workRecheckPlan, predrainPlan, searchPlan,
		)
		if err := os.WriteFile(outPath, []byte(report), 0o600); err != nil {
			t.Fatalf("write explain output %s: %v", outPath, err)
		}
	}
}

func seedFailedProjectorWorkRow(t *testing.T, ctx context.Context, database *sql.DB, workID, scopeID, genID, status string, attempts int, at time.Time) {
	t.Helper()
	var failureClass any
	if status == "dead_letter" {
		failureClass = "projection_transient"
	}
	execSQL(t, ctx, database, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_class, created_at, updated_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, $5, $6, $7, $7)`,
		workID, scopeID, genID, status, attempts, failureClass, at)
}

func seedPendingReplayFactAndSearchRows(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID string) {
	t.Helper()
	execSQL(t, ctx, database, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
) VALUES
    ($2 || '-f1', $1, $2, 'repository', 'repo-' || $2, 'git', 'src-1', now(), now(), FALSE, '{}'::jsonb),
    ($2 || '-f2', $1, $2, 'repository', 'repo2-' || $2, 'git', 'src-2', now(), now(), FALSE, '{}'::jsonb)`,
		scopeID, genID)
	execSQL(t, ctx, database, `
INSERT INTO eshu_search_index_documents (
    scope_id, generation_id, document_id, fact_id, repo_id, source_kind,
    content_hash, document, document_length, updated_at
) VALUES ($1, $2, $2 || '-doc1', $2 || '-f1', $1, 'git', 'h1', '{}'::jsonb, 4, now())`,
		scopeID, genID)
	execSQL(t, ctx, database, `
INSERT INTO eshu_search_index_terms (
    scope_id, generation_id, document_id, term_key, term, term_frequency
) VALUES ($1, $2, $2 || '-doc1', 'alpha', 'alpha', 1)`,
		scopeID, genID)
}

func assertPendingReplayWorkStatus(t *testing.T, ctx context.Context, database *sql.DB, workID, want string) {
	t.Helper()
	var got string
	if err := database.QueryRowContext(ctx,
		`SELECT status FROM fact_work_items WHERE work_item_id = $1`, workID,
	).Scan(&got); err != nil {
		t.Fatalf("read work item %s: %v", workID, err)
	}
	if got != want {
		t.Errorf("work item %s status = %q, want %q", workID, got, want)
	}
}

func assertPendingReplayRowCount(t *testing.T, ctx context.Context, database *sql.DB, query string, arg any, want int) {
	t.Helper()
	var got int
	if err := database.QueryRowContext(ctx, query, arg).Scan(&got); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	if got != want {
		t.Errorf("count(%q, %v) = %d, want %d", query, arg, got, want)
	}
}

func waitForPendingReplayLockWait(t *testing.T, ctx context.Context, database *sql.DB, queryFragment string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var blocked int
		if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_stat_activity
WHERE pid <> pg_backend_pid()
  AND datname = current_database()
  AND wait_event_type = 'Lock'
  AND query LIKE '%' || $1 || '%'`, queryFragment,
		).Scan(&blocked); err != nil {
			t.Fatalf("poll pg_stat_activity lock wait (%s): %v", queryFragment, err)
		}
		if blocked > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for backend lock wait on %q", queryFragment)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
