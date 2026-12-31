// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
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
	recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: database})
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
	drainReport, err := indexretention.Drain(ctx, postgres.SQLDB{DB: database}, indexretention.Generation{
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
	store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
	store.Now = func() time.Time { return now }
	result, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 2 {
		t.Fatalf("GenerationsPruned = %d, want 2 (control failed + superseded stale pending); by_class=%v skipped=%v",
			result.GenerationsPruned, result.GenerationsPrunedByClass, result.Skipped)
	}
	if got := result.GenerationsPrunedByClass[generation.GenerationRetentionClassFailed]; got != 1 {
		t.Errorf("GenerationsPrunedByClass[failed] = %d, want 1 (control only)", got)
	}
	if got := result.GenerationsPrunedByClass[generation.GenerationRetentionClassDeactivated]; got != 1 {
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
	second, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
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

		policy := generation.DefaultGenerationRetentionPolicy()
		var (
			wg        sync.WaitGroup
			relockRes []generation.Candidate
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
				policy.TargetedLockArgs(now, []string{}, []string{scopeID}, []string{genID})...)
			if err != nil {
				relockErr = err
				return
			}
			relockRes, relockErr = generation.ScanCandidates(rows)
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
			if candidate.GenerationID == genID && !candidate.Uncovered && !candidate.DeltaProtected {
				t.Fatalf("TargetedCandidateLock returned %s as prunable after concurrent write-start marker commit: %+v", genID, relockRes)
			}
		}
	})

	for _, tc := range []struct {
		name          string
		commitStatus  string
		setLeaseOwner bool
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

			// Run PruneSupersededGenerations with beforeWorkLockRecheck committing
			// Session B's replay/claim on fact_work_items AFTER TargetedCandidateLock
			// locked scope_generations (having seen dead_letter) and BEFORE
			// lockAndRecheckCandidateWork runs FOR UPDATE NOWAIT. Retention must
			// recheck AFTER locking the work row and spare genID while still pruning okGenID.
			var (
				raceErr error
				once    sync.Once
			)
			store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
			store.Now = func() time.Time { return now }
			store.BeforeWorkLockRecheck = func() {
				once.Do(func() {
					if tc.setLeaseOwner {
						_, raceErr = database.ExecContext(ctx,
							`UPDATE fact_work_items SET status = $2, lease_owner = 'projector', attempt_count = 3, updated_at = $3 WHERE work_item_id = $1`,
							workID, tc.commitStatus, now)
					} else {
						_, raceErr = database.ExecContext(ctx,
							`UPDATE fact_work_items SET status = $2, lease_owner = NULL, claim_until = NULL, updated_at = $3 WHERE work_item_id = $1`,
							workID, tc.commitStatus, now)
					}
				})
			}

			result, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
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

	t.Run("relock_nowait_drops_busy_work_target_and_prunes_control", func(t *testing.T) {
		const (
			scopeID   = "race-nowait-target"
			genID     = scopeID + "-g1"
			workID    = "projector_" + scopeID + "_" + genID
			okScopeID = "race-nowait-control"
			okGenID   = okScopeID + "-g1"
			okWorkID  = "projector_" + okScopeID + "_" + okGenID
		)
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)

		seedRetentionScopeRow(t, ctx, database, okScopeID, "repository", "git", "git", okScopeID+"-active")
		seedFailedGenRow(t, ctx, database, okScopeID, okGenID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, okWorkID, okScopeID, okGenID, "dead_letter", 2, old)

		// Session B holds an uncommitted replay lock on target's fact_work_items row
		// across the entire prune pass: batch NOWAIT hits 55P03, rolls back to
		// savepoint, falls back per-candidate, drops genID without waiting, and
		// still prunes okGenID cleanly.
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

		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		result, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
		if err != nil {
			t.Fatalf("PruneSupersededGenerations() error = %v", err)
		}
		if err := txB.Commit(); err != nil {
			t.Fatalf("session B commit: %v", err)
		}
		if result.GenerationsPruned != 1 {
			t.Fatalf("GenerationsPruned = %d, want 1 (control only; busy target %s dropped via NOWAIT savepoint)", result.GenerationsPruned, genID)
		}
		// #13068: the real 55P03 deferral is tallied, not silent.
		if got := result.Skipped["work_lock_busy"]; got != 1 {
			t.Fatalf(`Skipped["work_lock_busy"] = %d, want 1 (the busy target %s)`, got, genID)
		}
		assertGenExists(t, ctx, database, genID, true)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "pending")
		assertGenExists(t, ctx, database, okGenID, false)

		// Uncontended follow-up: with the holder committed, a fresh clean
		// pair prunes with no work_lock_busy tally (#13068 negative control).
		const (
			ok2ScopeID = "race-nowait-uncontended"
			ok2GenID   = ok2ScopeID + "-g1"
			ok2WorkID  = "projector_" + ok2ScopeID + "_" + ok2GenID
		)
		seedRetentionScopeRow(t, ctx, database, ok2ScopeID, "repository", "git", "git", ok2ScopeID+"-active")
		seedFailedGenRow(t, ctx, database, ok2ScopeID, ok2GenID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, ok2WorkID, ok2ScopeID, ok2GenID, "dead_letter", 2, old)

		store = generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		uncontended, err := store.PruneSupersededGenerations(ctx, generation.DefaultGenerationRetentionPolicy())
		if err != nil {
			t.Fatalf("PruneSupersededGenerations() error = %v", err)
		}
		if uncontended.GenerationsPruned != 1 {
			t.Fatalf("GenerationsPruned = %d, want 1 (the fresh uncontended control)", uncontended.GenerationsPruned)
		}
		if got := uncontended.Skipped["work_lock_busy"]; got != 0 {
			t.Fatalf(`Skipped["work_lock_busy"] = %d, want 0 (no contention on the follow-up pass)`, got)
		}
		assertGenExists(t, ctx, database, ok2GenID, false)
	})

	t.Run("predrain_rechecks_work_status_after_work_lock", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-replay-scope", "predrain-replay-g1", "projector_predrain-replay-scope_predrain-replay-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		seedPendingReplayFactAndSearchRows(t, ctx, database, scopeID, genID)

		// Commit the replay to 'pending' AFTER generationRetentionChunkPredrainLockQuery
		// passes (seeing dead_letter) and BEFORE recheckChunkPredrainWork runs, so
		// recheckChunkPredrainWork is provably exercised and stops with ineligible.
		var hookCalled bool
		var hookErr error
		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		store.BeforeChunkPredrainWorkRecheck = func() {
			hookCalled = true
			_, hookErr = database.ExecContext(ctx,
				`UPDATE fact_work_items SET status = 'pending', lease_owner = NULL, claim_until = NULL, updated_at = $2 WHERE work_item_id = $1`,
				workID, now)
		}
		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, postgres.SQLDB{DB: database}, now, policy, target, 100)
		if hookErr != nil {
			t.Fatalf("hook commit replay: %v", hookErr)
		}
		if !hookCalled {
			t.Fatal("beforeChunkPredrainWorkRecheck was not invoked; generation lock dropped candidate before recheckChunkPredrainWork")
		}
		if err != nil {
			t.Fatalf("predrainChunkBatch() error = %v", err)
		}
		if batchRes.Committed || batchRes.Chunk.FactsDeleted != 0 {
			t.Fatalf("predrainChunkBatch() = %+v, want uncommitted with 0 facts deleted", batchRes)
		}
		if batchRes.Stopped != generation.ChunkPredrainStopIneligible {
			t.Fatalf("predrainChunkBatch().stopped = %q, want %q", batchRes.Stopped, generation.ChunkPredrainStopIneligible)
		}
		assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, genID, 2)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "pending")
	})

	t.Run("predrain_concurrent_replay_racing_batch1_fenced_by_epq", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-epq-fence-scope", "predrain-epq-fence-g1", "projector_predrain-epq-fence-scope_predrain-epq-fence-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		for i := 1; i <= 4; i++ {
			execSQL(t, ctx, database, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'repository', $4, 'git', $5, $6, $6, FALSE, '{}'::jsonb, fact_domain_family('repository'))`,
				fmt.Sprintf("%s-f%d", genID, i), scopeID, genID, fmt.Sprintf("repo-%s-%d", genID, i), fmt.Sprintf("src-%d", i), old.Add(time.Duration(i)*time.Second))
		}

		// Start RecoveryStore.ReplayFailedWorkItems while predrainChunkBatch holds
		// FOR NO KEY UPDATE on fact_work_items (paused at beforeChunkPredrainPage).
		// Replay snapshots scope_generations.status='failed' + dead_letter and blocks
		// on fact_work_items. Batch 1 then deletes 2 facts, fences scope_generations
		// AND fact_work_items to 'superseded', and commits; Replay wakes up, EPQ
		// sees fact_work_items.status='superseded', and replays 0 rows.
		var (
			wg        sync.WaitGroup
			replayRes recovery.ReplayResult
			replayErr error
		)
		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		store.BeforeChunkPredrainPage = func() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: database})
				replayRes, replayErr = recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
					Stage:    recovery.StageProjector,
					ScopeIDs: []string{scopeID},
				}, now)
			}()
			waitForPendingReplayLockWait(t, ctx, database, "FOR NO KEY UPDATE")
		}

		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, postgres.SQLDB{DB: database}, now, policy, target, 2)
		wg.Wait()
		if err != nil {
			t.Fatalf("predrainChunkBatch() error = %v", err)
		}
		if !batchRes.Committed || batchRes.Chunk.FactsDeleted != 2 {
			t.Fatalf("predrainChunkBatch() = %+v, want committed with 2 facts deleted", batchRes)
		}
		if replayErr != nil {
			t.Fatalf("concurrent ReplayFailedWorkItems() error = %v", replayErr)
		}
		if replayRes.Replayed != 0 {
			t.Fatalf("concurrent ReplayFailedWorkItems().Replayed = %d, want 0 (EPQ must drop fenced work row)", replayRes.Replayed)
		}
		assertPendingReplayWorkStatus(t, ctx, database, workID, "superseded")
	})

	t.Run("predrain_batch1_fences_failed_generation_against_replay", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-fence-scope", "predrain-fence-g1", "projector_predrain-fence-scope_predrain-fence-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		for i := 1; i <= 5; i++ {
			execSQL(t, ctx, database, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'repository', $4, 'git', $5, $6, $6, FALSE, '{}'::jsonb, fact_domain_family('repository'))`,
				fmt.Sprintf("%s-f%d", genID, i), scopeID, genID, fmt.Sprintf("repo-%s-%d", genID, i), fmt.Sprintf("src-%d", i), old.Add(time.Duration(i)*time.Second))
		}

		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, postgres.SQLDB{DB: database}, now, policy, target, 2)
		if err != nil {
			t.Fatalf("predrainChunkBatch(batch 1) error = %v", err)
		}
		if !batchRes.Committed || batchRes.Drained || batchRes.Chunk.FactsDeleted != 2 {
			t.Fatalf("predrainChunkBatch(batch 1) = %+v, want committed=true drained=false factsDeleted=2", batchRes)
		}

		var genStatus, fencedFlag string
		var supersededAt, activatedAt sql.NullTime
		if err := database.QueryRowContext(ctx,
			`SELECT status, superseded_at, activated_at, COALESCE(payload->>'retention_predrain_fenced', '')
			 FROM scope_generations WHERE generation_id = $1`, genID,
		).Scan(&genStatus, &supersededAt, &activatedAt, &fencedFlag); err != nil {
			t.Fatalf("read fenced generation: %v", err)
		}
		if genStatus != "superseded" || !supersededAt.Valid || !supersededAt.Time.UTC().Equal(old.UTC().Truncate(time.Microsecond)) || activatedAt.Valid || fencedFlag != "true" {
			t.Fatalf("after batch 1 scope_generations = (%q, superseded_at=%v/%v, activated_at=%v, fenced=%q), want (superseded, true/%v, false, true)",
				genStatus, supersededAt.Valid, supersededAt.Time, activatedAt.Valid, fencedFlag, old.UTC().Truncate(time.Microsecond))
		}
		// Rollback compatibility: the previous release's retention selector requires
		// status='superseded' AND superseded_at IS NOT NULL AND superseded_at < cutoff.
		var rollbackMatches int
		if err := database.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM scope_generations
			 WHERE generation_id = $1 AND status = 'superseded' AND superseded_at IS NOT NULL AND superseded_at < $2`,
			genID, now,
		).Scan(&rollbackMatches); err != nil {
			t.Fatalf("rollback compatibility probe: %v", err)
		}
		if rollbackMatches != 1 {
			t.Fatalf("rollback compatibility match count = %d, want 1 (previous release must be able to prune fenced row)", rollbackMatches)
		}
		// Ensure a fenced failed generation does not occupy a min_superseded rank slot
		// or displace a real activated superseded generation on the same scope.
		realSupersededID := scopeID + "-real-superseded"
		realSupersededAt := old.Add(-24 * time.Hour)
		execSQL(t, ctx, database, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at, superseded_at
) VALUES ($1, $2, 'manual', 'superseded', $3, $3, $3, $3)`,
			realSupersededID, scopeID, realSupersededAt)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "superseded")

		recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: database})
		replayRes, err := recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
			Stage:    recovery.StageProjector,
			ScopeIDs: []string{scopeID},
		}, now)
		if err != nil {
			t.Fatalf("ReplayFailedWorkItems() after batch 1 error = %v", err)
		}
		if replayRes.Replayed != 0 {
			t.Fatalf("ReplayFailedWorkItems() after batch 1 replayed %d rows, want 0 (truncated failed generation must never revive)", replayRes.Replayed)
		}
		assertPendingReplayWorkStatus(t, ctx, database, workID, "superseded")

		// Full prune pass must drain remaining 3 facts and prune the fenced generation under class failed.
		pruneRes, err := store.PruneSupersededGenerations(ctx, policy)
		if err != nil {
			t.Fatalf("PruneSupersededGenerations() after batch 1 error = %v", err)
		}
		if pruneRes.GenerationsPrunedByClass[generation.GenerationRetentionClassFailed] < 1 {
			t.Fatalf("GenerationsPrunedByClass[failed] = %d, want >= 1 (by_class=%v)",
				pruneRes.GenerationsPrunedByClass[generation.GenerationRetentionClassFailed], pruneRes.GenerationsPrunedByClass)
		}
		assertGenExists(t, ctx, database, genID, false)
		// The real activated superseded generation (rank 1 <= MinSupersededGenerations=2)
		// must survive because the fenced failed row never enters superseded_rank.
		assertGenExists(t, ctx, database, realSupersededID, true)
	})

	t.Run("relock_lock_order_inversion_no_deadlock_40P01", func(t *testing.T) {
		const scopeID, genID, workID = "deadlock-inv-scope", "deadlock-inv-g1", "projector_deadlock-inv-scope_deadlock-inv-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)

		// Session A locks (scope_generations, ingestion_scopes) via TargetedCandidateLock.
		sqlDB := postgres.SQLDB{DB: database}
		txA, err := sqlDB.Begin(ctx)
		if err != nil {
			t.Fatalf("txA begin: %v", err)
		}
		defer func() { _ = txA.Rollback() }()
		policy := generation.DefaultGenerationRetentionPolicy()
		rows, err := txA.QueryContext(ctx, generationRetentionTargetedCandidateQuery,
			policy.TargetedLockArgs(now, []string{}, []string{scopeID}, []string{genID})...)
		if err != nil {
			t.Fatalf("txA targeted lock: %v", err)
		}
		locked, err := generation.ScanCandidates(rows)
		if err != nil {
			t.Fatalf("txA scan locked: %v", err)
		}
		if len(locked) != 1 {
			t.Fatalf("txA locked %d candidates, want 1", len(locked))
		}

		// Session B takes fact_work_items FIRST, then blocks trying to update scope_generations
		// (the exact opposite lock order of markProjectorDeltaBaselineRefusedQuery / refinalize).
		txB, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("txB begin: %v", err)
		}
		defer func() { _ = txB.Rollback() }()
		if _, err := txB.ExecContext(ctx,
			`UPDATE fact_work_items SET status = 'superseded', updated_at = $2 WHERE work_item_id = $1`,
			workID, now); err != nil {
			t.Fatalf("txB lock fact_work_items: %v", err)
		}
		var (
			wgB  sync.WaitGroup
			errB error
		)
		wgB.Add(1)
		go func() {
			defer wgB.Done()
			if _, err := txB.ExecContext(ctx,
				`/* opposite-order-gen-lock */ UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`,
				genID, now); err != nil {
				errB = fmt.Errorf("txB update scope_generations: %w", err)
				return
			}
			if err := txB.Commit(); err != nil {
				errB = fmt.Errorf("txB commit: %w", err)
			}
		}()
		waitForPendingReplayLockWait(t, ctx, database, "opposite-order-gen-lock")

		// Now Session A runs lockAndRecheckCandidateWork while holding scope_generations.
		// With blocking FOR UPDATE this triggers SQLSTATE 40P01; with NOWAIT + SAVEPOINT
		// Session A immediately drops the busy candidate and commits without deadlock.
		store := generation.NewGenerationRetentionStore(sqlDB)
		res := generation.GenerationRetentionResult{PhaseDurations: make(map[string]time.Duration), Skipped: make(map[string]int)}
		kept, err := store.LockAndRecheckCandidateWork(ctx, txA, locked, &res)
		if err != nil {
			t.Fatalf("lockAndRecheckCandidateWork() error = %v, want nil (no 40P01 deadlock)", err)
		}
		if len(kept) != 0 {
			t.Fatalf("lockAndRecheckCandidateWork() kept = %+v, want 0 (busy candidate dropped)", kept)
		}
		if err := txA.Commit(); err != nil {
			t.Fatalf("txA commit: %v", err)
		}
		wgB.Wait()
		if errB != nil {
			t.Fatalf("txB opposite-order writer failed: %v", errB)
		}
	})

	t.Run("predrain_nowait_busy_work_row_stops_without_blocking", func(t *testing.T) {
		const scopeID, genID, workID = "predrain-race-scope", "predrain-race-g1", "projector_predrain-race-scope_predrain-race-g1"
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		seedPendingReplayFactAndSearchRows(t, ctx, database, scopeID, genID)

		// Hold an uncommitted replay lock on fact_work_items while predrainChunkBatch
		// takes its generation lock (seeing dead_letter), then hits FOR NO KEY UPDATE
		// NOWAIT in recheckChunkPredrainWork and immediately yields with row_lock_busy
		// (0ms wait, never hitting lock_timeout or deadlocking).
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

		var hookCalled bool
		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		store.BeforeChunkPredrainWorkRecheck = func() { hookCalled = true }
		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, postgres.SQLDB{DB: database}, now, policy, target, 100)
		if err != nil {
			t.Fatalf("predrainChunkBatch() error = %v", err)
		}
		if err := txB.Commit(); err != nil {
			t.Fatalf("session B commit: %v", err)
		}
		if !hookCalled {
			t.Fatal("beforeChunkPredrainWorkRecheck was not invoked; generation lock dropped candidate before recheckChunkPredrainWork")
		}
		if batchRes.Committed || batchRes.Chunk.FactsDeleted != 0 {
			t.Fatalf("predrainChunkBatch() = %+v, want uncommitted with 0 facts deleted", batchRes)
		}
		if batchRes.Stopped != generation.ChunkPredrainStopRowBusy {
			t.Fatalf("predrainChunkBatch().stopped = %q, want %q (NOWAIT busy work row)", batchRes.Stopped, generation.ChunkPredrainStopRowBusy)
		}
		assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, genID, 2)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "pending")
	})

	t.Run("predrain_failed_blocks_concurrent_refinalize_insert_and_claim", func(t *testing.T) {
		const (
			scopeID      = "predrain-phantom-scope"
			genID        = "predrain-phantom-g1"
			siblingGen   = "predrain-phantom-sibling"
			sourceSystem = "git-phantom"
			workID       = "projector_predrain-phantom-scope_predrain-phantom-g1"
			refinID      = "refinalize_predrain-phantom-scope_predrain-phantom-g1"
		)
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", sourceSystem, "git", scopeID+"-active")
		execSQL(t, ctx, database,
			`UPDATE scope_generations SET observed_at = $1, ingested_at = $1, activated_at = $1 WHERE generation_id = $2`,
			old.Add(-24*time.Hour), scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		execSQL(t, ctx, database, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at
) VALUES ($1, $2, 'snapshot', 'pending', $3, $3)`,
			siblingGen, scopeID, now)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		for i := 1; i <= 4; i++ {
			execSQL(t, ctx, database, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'repository', $4, 'git', $5, $6, $6, FALSE, '{}'::jsonb, fact_domain_family('repository'))`,
				fmt.Sprintf("%s-f%d", genID, i), scopeID, genID, fmt.Sprintf("repo-%s-%d", genID, i), fmt.Sprintf("src-%d", i), old.Add(time.Duration(i)*time.Second))
		}

		// While Batch 1 holds its failed-class predrain lock on genID (paused at
		// BeforeChunkPredrainPage), launch a concurrent refinalize EnqueueProjectorWork
		// + ProjectorQueue.Claim for genID AND verify a sibling-generation fact insert
		// on the same scope still commits without blocking (ingestion_scopes remains
		// FOR NO KEY UPDATE). With FOR UPDATE on the failed scope_generations row,
		// EnqueueProjectorWork blocks on FK FOR KEY SHARE until Batch 1 commits
		// status='superseded', so Claim then sweeps refinalize_ instead of claiming it.
		var (
			wg           sync.WaitGroup
			enqueuedDone = make(chan struct{})
			siblingErr   error
			refinErr     error
			claimErr     error
			claimedWork  bool
		)
		sqlDB := postgres.SQLDB{DB: database}
		store := generation.NewGenerationRetentionStore(sqlDB)
		store.Now = func() time.Time { return now }
		store.BeforeChunkPredrainPage = func() {
			_, siblingErr = database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'repository', $4, 'git', 'src-sib', $5, $5, FALSE, '{}'::jsonb, fact_domain_family('repository'))`,
				siblingGen+"-f1", scopeID, siblingGen, "repo-"+siblingGen, now)

			wg.Add(1)
			go func() {
				defer wg.Done()
				defer close(enqueuedDone)
				tx, err := sqlDB.Begin(ctx)
				if err != nil {
					refinErr = fmt.Errorf("begin refinalize: %w", err)
					return
				}
				var gens reset.Generations
				gens.Append(scopeID, genID)
				if _, err := reset.EnqueueProjectorWork(ctx, resetQueryer{Transaction: tx}, gens, now); err != nil {
					_ = tx.Rollback()
					refinErr = fmt.Errorf("enqueue projector work: %w", err)
					return
				}
				if err := tx.Commit(); err != nil {
					refinErr = fmt.Errorf("commit refinalize: %w", err)
					return
				}
				queue := projectorqueue.NewProjectorQueue(sqlDB, "projector-phantom-test", time.Minute)
				queue.ClaimSourceSystem = sourceSystem
				queue.Now = func() time.Time { return now }
				claimed, ok, err := queue.Claim(ctx)
				if err != nil {
					claimErr = fmt.Errorf("claim after refinalize: %w", err)
					return
				}
				claimedWork = ok && claimed.Generation.GenerationID == genID
			}()

			deadline := time.Now().Add(15 * time.Second)
			for {
				select {
				case <-enqueuedDone:
					return
				default:
				}
				var blocked int
				if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_stat_activity
WHERE pid <> pg_backend_pid()
  AND datname = current_database()
  AND wait_event_type = 'Lock'
  AND query LIKE '%refinalize_%'`).Scan(&blocked); err != nil {
					t.Errorf("poll pg_stat_activity lock wait (refinalize_): %v", err)
					return
				}
				if blocked > 0 {
					return
				}
				if time.Now().After(deadline) {
					t.Errorf("timed out waiting for refinalize_ lock wait or completion")
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}

		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, sqlDB, now, policy, target, 2)
		wg.Wait()
		if err != nil {
			t.Fatalf("PredrainChunkBatch() error = %v", err)
		}
		if siblingErr != nil {
			t.Fatalf("sibling generation fact insert blocked or failed: %v", siblingErr)
		}
		if refinErr != nil {
			t.Fatalf("concurrent refinalize error = %v", refinErr)
		}
		if claimErr != nil {
			t.Fatalf("claim after refinalize error = %v", claimErr)
		}
		if !batchRes.Committed || batchRes.Chunk.FactsDeleted != 2 {
			t.Fatalf("PredrainChunkBatch() = %+v, want committed with 2 facts deleted", batchRes)
		}
		if claimedWork {
			t.Fatalf("ProjectorQueue.Claim() claimed work on predrain-fenced superseded generation %s, want ok=false", genID)
		}
		assertPendingReplayRowCount(t, ctx, database,
			`SELECT count(*) FROM fact_work_items WHERE generation_id = $1 AND status = 'claimed'`, genID, 0)
		assertPendingReplayWorkStatus(t, ctx, database, workID, "superseded")
		assertPendingReplayWorkStatus(t, ctx, database, refinID, "superseded")
	})

	t.Run("predrain_failed_skips_in_flight_refinalize_insert_without_blocking", func(t *testing.T) {
		const (
			scopeID = "predrain-inflight-refin-scope"
			genID   = "predrain-inflight-refin-g1"
			workID  = "projector_predrain-inflight-refin-scope_predrain-inflight-refin-g1"
			refinID = "refinalize_predrain-inflight-refin-scope_predrain-inflight-refin-g1"
		)
		seedRetentionScopeRow(t, ctx, database, scopeID, "repository", "git", "git", scopeID+"-active")
		seedFailedGenRow(t, ctx, database, scopeID, genID, old, nil)
		seedFailedProjectorWorkRow(t, ctx, database, workID, scopeID, genID, "dead_letter", 2, old)
		seedPendingReplayFactAndSearchRows(t, ctx, database, scopeID, genID)

		// Session B begins an uncommitted refinalize EnqueueProjectorWork INSERT,
		// holding FK FOR KEY SHARE on scope_generations(genID). Session A's
		// failed-class PredrainChunkBatch takes FOR UPDATE OF generation SKIP LOCKED,
		// so it must skip genID immediately (row_lock_busy) with 0 facts deleted
		// instead of truncating and superseding genID under Session B's insert.
		sqlDB := postgres.SQLDB{DB: database}
		txB, err := sqlDB.Begin(ctx)
		if err != nil {
			t.Fatalf("session B begin: %v", err)
		}
		defer func() { _ = txB.Rollback() }()
		var gens reset.Generations
		gens.Append(scopeID, genID)
		if _, err := reset.EnqueueProjectorWork(ctx, resetQueryer{Transaction: txB}, gens, now); err != nil {
			t.Fatalf("session B EnqueueProjectorWork: %v", err)
		}

		store := generation.NewGenerationRetentionStore(sqlDB)
		store.Now = func() time.Time { return now }
		policy := generation.DefaultGenerationRetentionPolicy()
		target := generation.Candidate{
			ScopeID:        scopeID,
			GenerationID:   genID,
			ScopeKind:      "repository",
			SupersededAt:   old,
			ObservedAt:     old,
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		batchRes, err := store.PredrainChunkBatch(ctx, sqlDB, now, policy, target, 100)
		if err != nil {
			t.Fatalf("PredrainChunkBatch() error = %v", err)
		}
		if err := txB.Commit(); err != nil {
			t.Fatalf("session B commit: %v", err)
		}
		if batchRes.Committed || batchRes.Chunk.FactsDeleted != 0 {
			t.Fatalf("PredrainChunkBatch() = %+v, want uncommitted with 0 facts deleted", batchRes)
		}
		if batchRes.Stopped != generation.ChunkPredrainStopRowBusy {
			t.Fatalf("PredrainChunkBatch().Stopped = %q, want %q", batchRes.Stopped, generation.ChunkPredrainStopRowBusy)
		}
		var genStatus string
		if err := database.QueryRowContext(ctx, `SELECT status FROM scope_generations WHERE generation_id = $1`, genID).Scan(&genStatus); err != nil {
			t.Fatalf("read %s status: %v", genID, err)
		}
		if genStatus != "failed" {
			t.Fatalf("generation %s status = %q, want failed", genID, genStatus)
		}
		assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, genID, 2)
		assertPendingReplayWorkStatus(t, ctx, database, refinID, "pending")
	})
}

// TestGenerationRetentionMultiWorkerContentionNoDeadlockLive proves on live
// PostgreSQL 18.6 under -race that concurrent retention passes, predrain
// batches, dead-letter replays, projector claim/RefuseDeltaBaseline, and
// refinalize EnqueueProjectorWork over a multi-scope backlog exceeding
// BatchGenerationLimit produce zero SQLSTATE 40P01 deadlocks, finish within
// budget, drain past the batch cap, and never revive a truncated failed
// generation.
func TestGenerationRetentionMultiWorkerContentionNoDeadlockLive(t *testing.T) {
	database, ctx := openPendingReplayProofDB(t)
	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour)

	const (
		contendedScopeCount     = 12
		contendedGensPerScope   = 2 // 24 contended failed generations across 12 scopes
		uncontendedScopeCount   = 18
		uncontendedGensPerScope = 6 // 108 uncontended superseded generations (> BatchGenerationLimit=100)
		scopeCount              = contendedScopeCount + uncontendedScopeCount
		factsPerGen             = 10 // > chunkRows=4 -> multi-batch predrain per generation
		histWorkPerGen          = 3  // historical succeeded reducer work rows per generation
		contentionBudget        = 15 * time.Second
	)
	type seededGen struct {
		scopeID   string
		genID     string
		workID    string
		factNeed  int
		contended bool
	}

	activeOld := old.Add(-24 * time.Hour)
	hardOld := now.Add(-100 * 24 * time.Hour)

	// Bulk-seed 30 scopes (each with its active generation), 24 contended failed
	// generations (newer than their scope's active generation so Claim sweep does
	// not hide them behind a fresh active generation) + 108 uncontended
	// hard-ceiling superseded generations = 132 total (> BatchGenerationLimit=100),
	// 24 dead_letter projector work items, 396 historical succeeded reducer work
	// items, and 1,320 fact_records in set-based SQL so fixture setup stays fast.
	execSQL(t, ctx, database, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
)
SELECT
    'contention-scope-' || lpad(s::text, 2, '0'),
    'repository',
    'git',
    'contention-scope-' || lpad(s::text, 2, '0'),
    'git',
    'contention-scope-' || lpad(s::text, 2, '0'),
    now(),
    now(),
    'active',
    '{}'::jsonb
FROM generate_series(0, $1 - 1) AS s`, scopeCount)
	execSQL(t, ctx, database, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT
    'contention-scope-' || lpad(s::text, 2, '0') || '-active',
    'contention-scope-' || lpad(s::text, 2, '0'),
    'snapshot',
    CASE WHEN s < $2 THEN $3::timestamptz ELSE now() END,
    CASE WHEN s < $2 THEN $3::timestamptz ELSE now() END,
    'active',
    CASE WHEN s < $2 THEN $3::timestamptz ELSE now() END
FROM generate_series(0, $1 - 1) AS s`, scopeCount, contendedScopeCount, activeOld)
	execSQL(t, ctx, database, `
UPDATE ingestion_scopes
SET active_generation_id = scope_id || '-active'
WHERE scope_id LIKE 'contention-scope-%'`)
	// Contended scopes (00..11): 2 failed generations per scope (24 total).
	execSQL(t, ctx, database, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint,
    status, observed_at, ingested_at, activated_at, superseded_at,
    is_delta, delta_baseline_commit_sha, payload
)
SELECT
    'contention-scope-' || lpad(s::text, 2, '0') || '-fail-' || g,
    'contention-scope-' || lpad(s::text, 2, '0'),
    'snapshot',
    'hint',
    'failed',
    $1::timestamptz + ((g - 1) * interval '1 hour'),
    $1::timestamptz + ((g - 1) * interval '1 hour'),
    NULL,
    NULL,
    ((s + g) % 2 = 0),
    CASE WHEN (s + g) % 2 = 0 THEN 'sha-stale' ELSE NULL END,
    '{}'::jsonb
FROM generate_series(0, $2 - 1) AS s,
     generate_series(1, $3) AS g`, old, contendedScopeCount, contendedGensPerScope)
	// Uncontended scopes (12..29): 6 hard-ceiling superseded generations per scope (108 total).
	execSQL(t, ctx, database, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint,
    status, observed_at, ingested_at, activated_at, superseded_at,
    is_delta, payload
)
SELECT
    'contention-scope-' || lpad(s::text, 2, '0') || '-sup-' || g,
    'contention-scope-' || lpad(s::text, 2, '0'),
    'snapshot',
    'hint',
    'superseded',
    $1::timestamptz + (g * interval '1 minute'),
    $1::timestamptz + (g * interval '1 minute'),
    $1::timestamptz + (g * interval '1 minute'),
    $1::timestamptz + (g * interval '1 minute'),
    FALSE,
    '{}'::jsonb
FROM generate_series($2, $3 - 1) AS s,
     generate_series(1, $4) AS g`, hardOld, contendedScopeCount, scopeCount, uncontendedGensPerScope)
	execSQL(t, ctx, database, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_class, created_at, updated_at
)
SELECT
    'projector_contention-scope-' || lpad(s::text, 2, '0') || '_contention-scope-' || lpad(s::text, 2, '0') || '-fail-' || g,
    'contention-scope-' || lpad(s::text, 2, '0'),
    'contention-scope-' || lpad(s::text, 2, '0') || '-fail-' || g,
    'projector',
    'source_local',
    'dead_letter',
    1,
    'projection_transient',
    $1,
    $1
FROM generate_series(0, $2 - 1) AS s,
     generate_series(1, $3) AS g`, old, contendedScopeCount, contendedGensPerScope)
	execSQL(t, ctx, database, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, created_at, updated_at
)
SELECT
    'reducer_hist_' || g.generation_id || '_' || n,
    g.scope_id,
    g.generation_id,
    'reducer',
    'code_call',
    'succeeded',
    1,
    g.ingested_at,
    g.ingested_at
FROM scope_generations AS g,
     generate_series(1, $1) AS n
WHERE g.scope_id LIKE 'contention-scope-%'
  AND g.status <> 'active'`, histWorkPerGen)
	execSQL(t, ctx, database, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
    g.generation_id || '-f' || f,
    g.scope_id,
    g.generation_id,
    'repository',
    'repo-' || g.generation_id || '-' || f,
    'git',
    'src-' || f,
    g.ingested_at + (f * interval '1 second'),
    g.ingested_at + (f * interval '1 second'),
    FALSE,
    '{}'::jsonb,
    fact_domain_family('repository')
FROM scope_generations AS g,
     generate_series(1, $1) AS f
WHERE g.scope_id LIKE 'contention-scope-%'
  AND g.status <> 'active'`, factsPerGen)
	execSQL(t, ctx, database, `ANALYZE ingestion_scopes, scope_generations, fact_work_items, fact_records`)

	totalSeeded := contendedScopeCount*contendedGensPerScope + uncontendedScopeCount*uncontendedGensPerScope
	seeded := make([]seededGen, 0, totalSeeded)
	contended := make([]seededGen, 0, contendedScopeCount*contendedGensPerScope)
	contendedScopes := make([]string, 0, contendedScopeCount)
	for s := 0; s < contendedScopeCount; s++ {
		scopeID := fmt.Sprintf("contention-scope-%02d", s)
		contendedScopes = append(contendedScopes, scopeID)
		for g := 1; g <= contendedGensPerScope; g++ {
			genID := fmt.Sprintf("%s-fail-%d", scopeID, g)
			item := seededGen{
				scopeID:   scopeID,
				genID:     genID,
				workID:    fmt.Sprintf("projector_%s_%s", scopeID, genID),
				factNeed:  factsPerGen,
				contended: true,
			}
			seeded = append(seeded, item)
			contended = append(contended, item)
		}
	}
	for s := contendedScopeCount; s < scopeCount; s++ {
		scopeID := fmt.Sprintf("contention-scope-%02d", s)
		for g := 1; g <= uncontendedGensPerScope; g++ {
			genID := fmt.Sprintf("%s-sup-%d", scopeID, g)
			seeded = append(seeded, seededGen{
				scopeID:   scopeID,
				genID:     genID,
				factNeed:  factsPerGen,
				contended: false,
			})
		}
	}

	sqlDB := postgres.SQLDB{DB: database}
	policy := generation.DefaultGenerationRetentionPolicy()
	if len(seeded) <= policy.BatchGenerationLimit {
		t.Fatalf("seeded backlog %d must exceed BatchGenerationLimit %d", len(seeded), policy.BatchGenerationLimit)
	}

	var (
		wg             sync.WaitGroup
		deadlocks      atomic.Int64
		totalPruned    atomic.Int64
		maxBatchPruned atomic.Int64
		unexpectedErr  atomic.Value
	)
	recordErr := func(worker string, err error) {
		if err == nil {
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			deadlocks.Add(1)
		}
		unexpectedErr.CompareAndSwap(nil, fmt.Errorf("%s: %w", worker, err))
	}

	contentionStart := time.Now()

	// 2 retention prune workers draining past BatchGenerationLimit across passes.
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			store := generation.NewGenerationRetentionStore(sqlDB)
			store.Now = func() time.Time { return now }
			for iter := 0; iter < 6; iter++ {
				res, err := store.PruneSupersededGenerations(ctx, policy)
				if err != nil {
					recordErr(fmt.Sprintf("prune-%d", id), err)
					continue
				}
				pruned := int64(res.GenerationsPruned)
				totalPruned.Add(pruned)
				for {
					prev := maxBatchPruned.Load()
					if pruned <= prev || maxBatchPruned.CompareAndSwap(prev, pruned) {
						break
					}
				}
			}
		}(w)
	}

	// 2 predrain batch workers targeting contended failed generations with
	// chunkRows=4 (3 batches per 10-fact generation).
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			store := generation.NewGenerationRetentionStore(sqlDB)
			store.Now = func() time.Time { return now }
			for iter := 0; iter < 3; iter++ {
				for _, item := range contended {
					target := generation.Candidate{
						ScopeID:        item.scopeID,
						GenerationID:   item.genID,
						ScopeKind:      "repository",
						SupersededAt:   old,
						ObservedAt:     old,
						RetentionClass: generation.GenerationRetentionClassFailed,
					}
					if _, err := store.PredrainChunkBatch(ctx, sqlDB, now, policy, target, 4); err != nil {
						recordErr(fmt.Sprintf("predrain-%d", id), err)
					}
				}
			}
		}(w)
	}

	// 2 replay workers replaying dead-letter rows to pending across contended scopes.
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			recoveryStore := pgrecovery.NewRecoveryStore(sqlDB)
			for iter := 0; iter < 4; iter++ {
				for _, scopeID := range contendedScopes {
					if _, err := recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
						Stage:    recovery.StageProjector,
						ScopeIDs: []string{scopeID},
					}, now); err != nil {
						recordErr(fmt.Sprintf("replay-%d", id), err)
					}
				}
			}
		}(w)
	}

	// 1 projector worker claiming pending work and exercising RefuseDeltaBaseline
	// (opposite lock order: fact_work_items -> scope_generations).
	wg.Add(1)
	go func() {
		defer wg.Done()
		queue := projectorqueue.NewProjectorQueue(sqlDB, "projector-contention", time.Minute)
		queue.Now = func() time.Time { return now }
		for iter := 0; iter < 32; iter++ {
			claimed, ok, err := queue.Claim(ctx)
			if err != nil {
				recordErr("projector-claim", err)
				continue
			}
			if !ok {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if claimed.Generation.IsDelta {
				err := queue.RefuseDeltaBaseline(ctx, claimed, projector.DeltaBaselineRefusal{
					Phase:   projector.DeltaBaselinePhasePreflight,
					Outcome: projector.DeltaBaselineRefusedActiveDiffers,
					State: projector.DeltaBaselineState{
						TargetFound:       true,
						IsDelta:           true,
						BaselineCommitSHA: "sha-stale",
						ActiveCommitSHA:   "sha-current",
					},
				})
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
					recordErr("projector-refuse-delta", err)
				}
			}
		}
	}()

	// 1 refinalize worker running EnqueueProjectorWork over contended generations
	// (opposite lock order: INSERT/ON CONFLICT fact_work_items -> FK FOR KEY SHARE scope_generations).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for iter := 0; iter < 3; iter++ {
			for _, item := range contended {
				tx, err := sqlDB.Begin(ctx)
				if err != nil {
					recordErr("refinalize-begin", err)
					continue
				}
				var gens reset.Generations
				gens.Append(item.scopeID, item.genID)
				_, err = reset.EnqueueProjectorWork(ctx, resetQueryer{Transaction: tx}, gens, now)
				if err != nil {
					_ = tx.Rollback()
					var pgErr *pgconn.PgError
					// FK violation 23503 is expected if retention just deleted item.genID;
					// 40P01 deadlock is NEVER allowed.
					if errors.As(err, &pgErr) && pgErr.Code == "23503" {
						continue
					}
					recordErr("refinalize-enqueue", err)
					continue
				}
				if err := tx.Commit(); err != nil {
					recordErr("refinalize-commit", err)
				}
			}
		}
	}()

	wg.Wait()
	elapsed := time.Since(contentionStart)
	t.Logf("multi-worker contention: backlog=%d scopes=%d pruned=%d max_batch=%d elapsed=%s",
		len(seeded), scopeCount, totalPruned.Load(), maxBatchPruned.Load(), elapsed)

	if elapsed > contentionBudget {
		t.Fatalf("multi-worker contention took %s, exceeding wall-clock budget %s", elapsed, contentionBudget)
	}
	if got := deadlocks.Load(); got != 0 {
		t.Fatalf("observed %d SQLSTATE 40P01 deadlocks under multi-worker contention, want 0", got)
	}
	if errVal := unexpectedErr.Load(); errVal != nil {
		t.Fatalf("multi-worker contention error: %v", errVal.(error))
	}

	uncontendedExpected := int64(uncontendedScopeCount * uncontendedGensPerScope)
	if got := totalPruned.Load(); got < uncontendedExpected {
		t.Fatalf("totalPruned = %d, want >= %d (all uncontended generations across multi-batch drain)", got, uncontendedExpected)
	}

	// Full post-quiescence state verification across all 30 scopes and 120 generations.
	for s := 0; s < scopeCount; s++ {
		scopeID := fmt.Sprintf("contention-scope-%02d", s)
		var activeGen sql.NullString
		if err := database.QueryRowContext(ctx,
			`SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeID,
		).Scan(&activeGen); err != nil {
			t.Fatalf("read scope %s: %v", scopeID, err)
		}
		wantActive := scopeID + "-active"
		if !activeGen.Valid || activeGen.String != wantActive {
			t.Fatalf("scope %s active_generation_id = %+v, want %q", scopeID, activeGen, wantActive)
		}
	}

	// Zero orphaned fact_records or fact_work_items referencing pruned generations.
	assertPendingReplayRowCount(t, ctx, database, `
SELECT count(*)
FROM fact_records f
LEFT JOIN scope_generations g ON g.generation_id = f.generation_id
WHERE f.scope_id LIKE $1 AND g.generation_id IS NULL`, "contention-scope-%", 0)
	assertPendingReplayRowCount(t, ctx, database, `
SELECT count(*)
FROM fact_work_items w
LEFT JOIN scope_generations g ON g.generation_id = w.generation_id
WHERE w.scope_id LIKE $1 AND g.generation_id IS NULL`, "contention-scope-%", 0)

	var survivingFailed, survivingSuperseded, deletedCount int
	for _, item := range seeded {
		var (
			status      string
			activatedAt sql.NullTime
		)
		err := database.QueryRowContext(ctx,
			`SELECT status, activated_at FROM scope_generations WHERE generation_id = $1`, item.genID,
		).Scan(&status, &activatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			deletedCount++
			assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, item.genID, 0)
			assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE generation_id = $1`, item.genID, 0)
			continue
		}
		if err != nil {
			t.Fatalf("check %s status: %v", item.genID, err)
		}
		if !item.contended {
			t.Errorf("uncontended generation %s survived in status %q; multi-batch retention should have drained all uncontended scopes", item.genID, status)
		}
		if activatedAt.Valid {
			t.Errorf("generation %s unexpectedly activated_at=%v", item.genID, activatedAt.Time)
		}
		switch status {
		case "failed":
			survivingFailed++
			// Safety invariant: NO surviving generation in status='failed' may have
			// lost any of its fact_records (truncated failed generation never revives).
			assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, item.genID, item.factNeed)
		case "superseded":
			survivingSuperseded++
			var factCount int
			if err := database.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE generation_id = $1`, item.genID).Scan(&factCount); err != nil {
				t.Fatalf("count facts for superseded %s: %v", item.genID, err)
			}
			if factCount < 0 || factCount > item.factNeed {
				t.Errorf("superseded generation %s fact count = %d, want in [0, %d]", item.genID, factCount, item.factNeed)
			}
			assertPendingReplayRowCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE generation_id = $1 AND status = 'claimed'`, item.genID, 0)
		default:
			t.Errorf("generation %s unexpected post-quiescence status %q", item.genID, status)
		}
	}
	t.Logf("post-quiescence breakdown: deleted=%d surviving_failed=%d surviving_superseded=%d",
		deletedCount, survivingFailed, survivingSuperseded)
}

// TestGenerationRetentionPendingReplayExplainCaptureLive optionally dumps
// EXPLAIN (ANALYZE, BUFFERS) for all six lockstep statements when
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

	policy := generation.DefaultGenerationRetentionPolicy()
	candidatePlan := explainTextLines(t, ctx, database, generationRetentionCandidateQuery, policy.CandidateQueryArgs(now)...)
	relockArgs := policy.TargetedLockArgs(now, []string{},
		[]string{"vuln-1", "deact-1", "repo-11", "repo-20"},
		[]string{"vuln-1-g1", "deact-1-g1", "repo-11-fail-old", "repo-20-fail-old"})
	relockPlan := explainTextLines(t, ctx, database, generationRetentionTargetedCandidateQuery, relockArgs...)
	predrainPlan := explainTextLines(t, ctx, database, generationRetentionChunkPredrainLockQuery,
		policy.TargetedLockArgs(now, []string{}, []string{"repo-20"}, []string{"repo-20-fail-old"})...)
	predrainFailedPlan := explainTextLines(t, ctx, database, generationRetentionChunkPredrainFailedLockQuery,
		policy.TargetedLockArgs(now, []string{}, []string{"repo-20"}, []string{"repo-20-fail-old"})...)
	workRecheckPlan := explainTextLines(t, ctx, database, statements.LockAndRecheckCandidateWork,
		[]string{"vuln-1-g1", "deact-1-g1", "repo-11-fail-old", "repo-20-fail-old"},
		[]string{"vuln-1", "deact-1", "repo-11", "repo-20"})

	// Shipped search/index/retention batch DELETE statements inside ROLLBACK
	// transactions (never hand-copied mirrors).
	searchTermsPlan := explainTextLines(t, ctx, database, indexretention.DeleteTermsBatchQuery,
		"repo-20", "repo-20-fail-old", "", "", 100)
	searchDocsPlan := explainTextLines(t, ctx, database, indexretention.DeleteDocumentsBatchQuery,
		"repo-20", "repo-20-fail-old", "", 100)

	if !strings.Contains(candidatePlan, "CTE live_work") {
		t.Fatalf("candidate plan missing CTE live_work:\n%s", candidatePlan)
	}
	if !strings.Contains(relockPlan, "LockRows") {
		t.Fatalf("relock plan missing LockRows:\n%s", relockPlan)
	}
	if !strings.Contains(predrainPlan, "LockRows") {
		t.Fatalf("predrain lock plan missing LockRows:\n%s", predrainPlan)
	}
	if !strings.Contains(predrainFailedPlan, "LockRows") {
		t.Fatalf("predrain failed lock plan missing LockRows:\n%s", predrainFailedPlan)
	}
	if !strings.Contains(workRecheckPlan, "LockRows") || !strings.Contains(workRecheckPlan, "fact_work_items_generation_idx") {
		t.Fatalf("work recheck plan missing LockRows or fact_work_items_generation_idx:\n%s", workRecheckPlan)
	}
	for name, plan := range map[string]string{
		"search_terms_batch":     searchTermsPlan,
		"search_documents_batch": searchDocsPlan,
	} {
		if !strings.Contains(plan, "fact_work_items_generation_idx") {
			t.Fatalf("%s plan missing fact_work_items_generation_idx:\n%s", name, plan)
		}
		if strings.Contains(plan, "Seq Scan on fact_work_items") {
			t.Fatalf("%s plan fell back to Seq Scan on fact_work_items:\n%s", name, plan)
		}
	}

	// Timing + ScopeLockHold measurement on the same fixture when requested.
	if outPath := strings.TrimSpace(os.Getenv("ESHU_EXPLAIN_OUT_FILE")); outPath != "" {
		store := generation.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
		store.Now = func() time.Time { return now }
		predrainTarget := generation.Candidate{
			ScopeID:        "repo-20",
			GenerationID:   "repo-20-fail-old",
			ScopeKind:      "repository",
			SupersededAt:   now.Add(-10 * 24 * time.Hour),
			ObservedAt:     now.Add(-10 * 24 * time.Hour),
			RetentionClass: generation.GenerationRetentionClassFailed,
		}
		predrainRes, err := store.PredrainChunkBatch(ctx, postgres.SQLDB{DB: database}, now, policy, predrainTarget, 100)
		if err != nil {
			t.Fatalf("predrainChunkBatch timing capture: %v", err)
		}
		pruneRes, err := store.PruneSupersededGenerations(ctx, policy)
		if err != nil {
			t.Fatalf("PruneSupersededGenerations timing capture: %v", err)
		}
		report := fmt.Sprintf(
			"=== 1. CandidateQuery ===\n%s\n\n=== 2. TargetedCandidateLock ===\n%s\n\n=== 3. LockAndRecheckCandidateWork ===\n%s\n\n=== 4. ChunkPredrainLock ===\n%s\n\n=== 5. SearchIndex DeleteTermsBatchQuery (shipped) ===\n%s\n\n=== 6. SearchIndex DeleteDocumentsBatchQuery (shipped) ===\n%s\n\n=== 7. Runtime Timing & Lock-Hold Budget ===\npredrainChunkBatch: committed=%v drained=%v elapsed=%s\nPruneSupersededGenerations: pruned=%d by_class=%v duration=%s scope_lock_hold=%s phases=%v\n",
			candidatePlan, relockPlan, workRecheckPlan, predrainPlan, searchTermsPlan, searchDocsPlan,
			predrainRes.Committed, predrainRes.Drained, predrainRes.Elapsed,
			pruneRes.GenerationsPruned, pruneRes.GenerationsPrunedByClass, pruneRes.Duration, pruneRes.ScopeLockHold, pruneRes.PhaseDurations,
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
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES
    ($2 || '-f1', $1, $2, 'repository', 'repo-' || $2, 'git', 'src-1', now(), now(), FALSE, '{}'::jsonb, fact_domain_family('repository')),
    ($2 || '-f2', $1, $2, 'repository', 'repo2-' || $2, 'git', 'src-2', now(), now(), FALSE, '{}'::jsonb, fact_domain_family('repository'))`,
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
