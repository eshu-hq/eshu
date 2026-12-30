// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

// TestGenerationLivenessIntegration exercises RecoverWedgedGenerations and
// CountActiveGenerationsByAge against a real Postgres instance seeded with
// scope_generations and fact_work_items fixtures. Set
// ESHU_GENERATION_LIVENESS_PROOF_DSN to a Postgres DSN to run the suite;
// the test is skipped when the env var is absent so the normal unit gate is
// unaffected.
//
// Each subtest provisions its own isolated schema so that a RecoverWedgedGenerations
// sweep in one subtest cannot mutate rows observed by another. This prevents the
// orphaned-supersede CTE from pre-incrementing liveness_recovery_attempts on
// gen-wedged before the WedgedReDrive subtest runs (which would exhaust the
// MaxRecoverAttempts=1 budget and cause Recovered=0).
//
// Scenarios covered:
//
//  1. Wedged re-drive: a generation that has aged past the activation deadline
//     and has outstanding shared_projection_intents is re-enqueued exactly once
//     with liveness_recovery_attempts = 1, even when the normal activation path
//     already left a succeeded source-local projector row. A second sweep past
//     the budget ceiling (MaxRecoverAttempts = 1) does NOT re-enqueue — the
//     budget gate and LEAST cap prevent a poison scope from looping.
//
//  2. Orphaned supersede: an older active generation for a scope that already has
//     a newer active generation is retired to 'superseded'; the newest generation
//     is untouched. A repeat sweep is a no-op (idempotent).
//
//  3. No-op safety: a fresh active generation within the activation deadline is
//     never re-driven. A scope whose pending generation is newer than the active
//     one is also left alone (the projector supersede path owns that case). A
//     scope with same-generation reducer backlog is likewise left alone because
//     reducer work is still progress, not a wedged generation. A scope whose
//     liveness recovery is already pending is also left alone so the sweep does
//     not burn retry budget before the projector can process the pending work.
//
//  4. CountActiveGenerationsByAge returns correct fresh/aging/stuck counts. The
//     stuck bucket requires an outstanding shared_projection_intents row that is
//     actually ready enough to be a source-local wedge, with no unresolved
//     reducer fact-work or in-flight source-local projector work for the same
//     generation. Cross-repo repo_dependency intents remain aging, not stuck,
//     after backward_evidence_committed because their shared resolver owns
//     progress.
//
//  5. Recovery already in flight: with MaxRecoverAttempts above the current
//     attempt count, a pending source-local liveness recovery row is still not
//     selected again. The runner must not burn the remaining retry budget before
//     the projector can process the pending work.
//
//  6. Expired-lease reclaim (#4464 Bug 2): a source-local projector work item
//     stuck in 'claimed' with a lease that expired 25 minutes ago (the sole
//     claimer process died holding it, and nothing else in the runtime
//     topology ever calls Claim() again for source_local) IS re-driven — the
//     expired lease is an orphaned claim, not live work. A sibling case with
//     the same status but a lease that has NOT yet expired must still be
//     excluded, proving the fix discriminates on lease expiry, not status
//     alone.
func TestGenerationLivenessIntegration(t *testing.T) {
	dsn := os.Getenv("ESHU_GENERATION_LIVENESS_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_GENERATION_LIVENESS_PROOF_DSN to run the generation liveness integration proof")
	}

	// Policy: 30-minute activation deadline, budget of 1 re-drive attempt.
	policy := GenerationLivenessPolicy{
		ActivationDeadline: 30 * time.Minute,
		MaxRecoverAttempts: 1,
		BatchLimit:         100,
	}
	now := time.Now().UTC()

	// ---------------------------------------------------------------------------
	// Scenario 4: CountActiveGenerationsByAge before any recovery sweep.
	// Uses the full fixture so all bucket counts are exercised.
	// ---------------------------------------------------------------------------
	t.Run("CountActiveGenerationsByAge", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionAmbiguousActiveLivenessSchema(t, db, generationLivenessProofSeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		counts, err := store.CountActiveGenerationsByAge(ctx, policy, now)
		if err != nil {
			t.Fatalf("CountActiveGenerationsByAge() error = %v", err)
		}
		// Stuck bucket: generations past the full deadline with outstanding
		// shared_projection_intents (completed_at IS NULL).
		//   gen-wedged: activated 2h ago, outstanding intent → stuck.
		//   gen-pending-active has a newer pending generation and cannot be
		//   recovered yet, so it remains aging rather than triggering the alarm.
		if got, want := counts["stuck"], int64(1); got != want {
			t.Fatalf("stuck count = %d, want %d", got, want)
		}
		// Fresh bucket: generations with no activated_at or activated within half
		// the activation deadline (15 min).
		//   gen-fresh: activated 5 min ago → fresh.
		//   plus the baseline's two genesis generations (no activated_at).
		if got, want := counts["fresh"], 1+baselineGenesisFreshGenerations(t, db); got != want {
			t.Fatalf("fresh count = %d, want %d", got, want)
		}
		// Aging bucket: generations past half the deadline but not stuck.
		//   gen-aging: activated 20 min ago, all intents completed → aging.
		//   gen-orphaned-old: activated 3h ago, no intents → aging.
		//   gen-orphaned-new: activated 1h ago, no intents → aging.
		//   gen-reducer-backlog: activated 2h ago, outstanding intent, pending
		//     reducer work for the same generation → aging, not stuck.
		//   gen-shared-backlog: activated 2h ago, cross-repo repo_dependency
		//     intent is draining in its shared resolver after backward evidence →
		//     aging, not a source-local wedge.
		//   gen-recovery-inflight: activated 2h ago, outstanding shared intent,
		//     but liveness recovery is already pending → aging, not stuck.
		//   gen-pending-active: newer pending generation owns forward progress.
		if got, want := counts["aging"], int64(7); got != want {
			t.Fatalf("aging count = %d, want %d", got, want)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 2: orphaned supersede.
	// Isolated schema: only scope-orphaned is seeded so the wedged re-drive CTE
	// finds nothing to recover and cannot create a gen-wedged work item here.
	// scope-orphaned has two active generations: gen-orphaned-old and
	// gen-orphaned-new. The older one must be retired; the newer one must be
	// untouched. A second sweep is a no-op.
	// ---------------------------------------------------------------------------
	t.Run("OrphanedSupersede", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionAmbiguousActiveLivenessSchema(t, db, generationLivenessOrphanedOnlySeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		result, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		// Exactly one orphaned active generation retired.
		if got, want := result.Superseded, 1; got != want {
			t.Fatalf("Superseded = %d, want %d", got, want)
		}
		if len(result.SupersededScopeIDs) != 1 || result.SupersededScopeIDs[0] != "scope-orphaned" {
			t.Fatalf("SupersededScopeIDs = %v, want [scope-orphaned]", result.SupersededScopeIDs)
		}

		// Verify gen-orphaned-old is now superseded in DB.
		var orphanedOldStatus string
		if err := db.QueryRowContext(
			ctx,
			"SELECT status FROM scope_generations WHERE generation_id = 'gen-orphaned-old'",
		).Scan(&orphanedOldStatus); err != nil {
			t.Fatalf("query gen-orphaned-old status: %v", err)
		}
		if orphanedOldStatus != "superseded" {
			t.Fatalf("gen-orphaned-old status = %q, want 'superseded'", orphanedOldStatus)
		}

		// Verify gen-orphaned-new is still active.
		var orphanedNewStatus string
		if err := db.QueryRowContext(
			ctx,
			"SELECT status FROM scope_generations WHERE generation_id = 'gen-orphaned-new'",
		).Scan(&orphanedNewStatus); err != nil {
			t.Fatalf("query gen-orphaned-new status: %v", err)
		}
		if orphanedNewStatus != "active" {
			t.Fatalf("gen-orphaned-new status = %q, want 'active'", orphanedNewStatus)
		}

		// Second sweep is idempotent: no more orphaned actives for scope-orphaned.
		result2, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("second RecoverWedgedGenerations() error = %v", err)
		}
		if result2.Superseded != 0 {
			t.Fatalf("second sweep Superseded = %d, want 0 (idempotent)", result2.Superseded)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 1: wedged re-drive.
	// Isolated schema: only scope-wedged is seeded so liveness_recovery_attempts
	// starts at zero. No prior orphaned-supersede sweep can pre-increment the
	// counter before this subtest runs.
	// gen-wedged: active for scope-wedged, activated 2h ago, has an outstanding
	// shared_projection_intents row (completed_at IS NULL), no newer generation
	// for the scope, and the normal succeeded source-local projector row from
	// activation. First sweep must reopen that projector work item with
	// liveness_recovery_attempts = 1.
	// ---------------------------------------------------------------------------
	t.Run("WedgedReDrive", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionLivenessSchema(t, db, generationLivenessWedgedOnlySeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		result, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		if got, want := result.Recovered, 1; got != want {
			t.Fatalf("Recovered = %d, want %d", got, want)
		}
		if len(result.RecoveredScopeIDs) != 1 || result.RecoveredScopeIDs[0] != "scope-wedged" {
			t.Fatalf("RecoveredScopeIDs = %v, want [scope-wedged]", result.RecoveredScopeIDs)
		}

		// Verify the existing succeeded projector work item was reopened and has
		// liveness_recovery_attempts = 1.
		var attempts int
		var status string
		if err := db.QueryRowContext(ctx, `
			SELECT (payload ->> 'liveness_recovery_attempts')::int, status
			FROM fact_work_items
			WHERE scope_id = 'scope-wedged'
			  AND generation_id = 'gen-wedged'
			  AND stage = 'projector'
		`).Scan(&attempts, &status); err != nil {
			t.Fatalf("query reopened projector work: %v", err)
		}
		if attempts != 1 {
			t.Fatalf("liveness_recovery_attempts = %d, want 1", attempts)
		}
		if status != "pending" {
			t.Fatalf("reopened projector status = %q, want pending", status)
		}

		// Second sweep: budget ceiling is MaxRecoverAttempts = 1, so the work item
		// already has liveness_recovery_attempts = 1 which equals the ceiling. The
		// wedged CTE must exclude it and return zero recovered.
		result2, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("second RecoverWedgedGenerations() error = %v", err)
		}
		if result2.Recovered != 0 {
			t.Fatalf("second sweep Recovered = %d, want 0 (budget exhausted)", result2.Recovered)
		}

		// The work item counter must NOT exceed the ceiling.
		var attemptsAfter int
		if err := db.QueryRowContext(ctx, `
			SELECT (payload ->> 'liveness_recovery_attempts')::int
			FROM fact_work_items
			WHERE scope_id = 'scope-wedged'
			  AND generation_id = 'gen-wedged'
			  AND stage = 'projector'
		`).Scan(&attemptsAfter); err != nil {
			t.Fatalf("query liveness_recovery_attempts after second sweep: %v", err)
		}
		if attemptsAfter != 1 {
			t.Fatalf("liveness_recovery_attempts after second sweep = %d, want 1 (LEAST cap)", attemptsAfter)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 3: no-op safety.
	// Uses the full fixture. No recovery sweep has run on this schema, so
	// scope-fresh and scope-pending-newer are pristine candidates to verify
	// they are correctly excluded.
	// ---------------------------------------------------------------------------
	t.Run("NoOpSafety", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionAmbiguousActiveLivenessSchema(t, db, generationLivenessProofSeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		// Run a sweep. scope-fresh, scope-pending-newer, scope-reducer-backlog,
		// scope-shared-backlog, and scope-recovery-inflight must not be touched.
		// scope-orphaned will be superseded, and the generic wedged scope with a
		// succeeded source-local row may be reopened once.
		result, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		if result.Recovered != 1 {
			t.Fatalf("no-op sweep Recovered = %d, want 1 (only ready wedged row reopened)", result.Recovered)
		}
		if result.Superseded != 1 {
			t.Fatalf("no-op sweep Superseded = %d, want 1 (only scope-orphaned)", result.Superseded)
		}

		// Confirm scope-fresh generation status unchanged.
		var freshStatus string
		if err := db.QueryRowContext(
			ctx,
			"SELECT status FROM scope_generations WHERE generation_id = 'gen-fresh'",
		).Scan(&freshStatus); err != nil {
			t.Fatalf("query gen-fresh status: %v", err)
		}
		if freshStatus != "active" {
			t.Fatalf("gen-fresh status = %q, want 'active'", freshStatus)
		}

		// Confirm scope-pending-newer active generation unchanged.
		var pendingStatus string
		if err := db.QueryRowContext(
			ctx,
			"SELECT status FROM scope_generations WHERE generation_id = 'gen-pending-active'",
		).Scan(&pendingStatus); err != nil {
			t.Fatalf("query gen-pending-active status: %v", err)
		}
		if pendingStatus != "active" {
			t.Fatalf("gen-pending-active status = %q, want 'active'", pendingStatus)
		}

		// Confirm no new projector work item was created for scopes that never
		// had source-local projector work.
		var noOpCount int
		if err := db.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM fact_work_items
				WHERE scope_id IN ('scope-fresh', 'scope-pending-newer', 'scope-reducer-backlog')
				  AND stage = 'projector'
			`).Scan(&noOpCount); err != nil {
			t.Fatalf("count no-op work items: %v", err)
		}
		if noOpCount != 0 {
			t.Fatalf("projector work items for safe scopes = %d, want 0", noOpCount)
		}

		var sharedStatus string
		if err := db.QueryRowContext(ctx, `
			SELECT status
			FROM fact_work_items
			WHERE scope_id = 'scope-shared-backlog'
			  AND generation_id = 'gen-shared-backlog'
			  AND stage = 'projector'
			  AND domain = 'source_local'
		`).Scan(&sharedStatus); err != nil {
			t.Fatalf("query shared-backlog projector work: %v", err)
		}
		if sharedStatus != "succeeded" {
			t.Fatalf("shared-backlog source-local status = %q, want succeeded", sharedStatus)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 5: recovery already in flight.
	// Isolated schema: only scope-recovery-inflight is seeded with a pending
	// source-local projector row carrying liveness_recovery_attempts = 1. The
	// policy allows up to five attempts so the budget gate alone cannot hide the
	// bug; the source-local projector work gate must exclude it.
	// ---------------------------------------------------------------------------
	t.Run("RecoveryInFlightNoOp", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionLivenessSchema(t, db, generationLivenessRecoveryInFlightOnlySeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		result, err := store.RecoverWedgedGenerations(ctx, GenerationLivenessPolicy{
			ActivationDeadline: 30 * time.Minute,
			MaxRecoverAttempts: 5,
			BatchLimit:         100,
		}, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		if result.Recovered != 0 {
			t.Fatalf("Recovered = %d, want 0 (recovery already pending)", result.Recovered)
		}

		var attempts int
		var status string
		if err := db.QueryRowContext(ctx, `
			SELECT (payload ->> 'liveness_recovery_attempts')::int, status
			FROM fact_work_items
			WHERE scope_id = 'scope-recovery-inflight'
			  AND generation_id = 'gen-recovery-inflight'
			  AND stage = 'projector'
			  AND domain = 'source_local'
		`).Scan(&attempts, &status); err != nil {
			t.Fatalf("query recovery-inflight projector work: %v", err)
		}
		if attempts != 1 || status != "pending" {
			t.Fatalf("recovery-inflight work = attempts %d status %q, want attempts 1 status pending", attempts, status)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 6 (positive): expired-lease reclaim (#4464 Bug 2).
	// Isolated schema: only scope-expired-lease is seeded with a 'claimed'
	// source-local projector row whose lease expired 25 minutes ago. The sole
	// claimer (a one-shot bootstrap-index) died holding the claim; nothing else
	// in the runtime topology ever calls Claim() again for source_local. The
	// row must be reclaimed — reopened to 'pending' — even though its status is
	// 'claimed', because the lease itself is no longer live.
	// ---------------------------------------------------------------------------
	t.Run("ExpiredLeaseReclaimed", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionLivenessSchema(t, db, generationLivenessExpiredLeaseOnlySeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		result, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		if got, want := result.Recovered, 1; got != want {
			t.Fatalf("Recovered = %d, want %d (expired-lease claimed row must be reclaimed)", got, want)
		}
		if len(result.RecoveredScopeIDs) != 1 || result.RecoveredScopeIDs[0] != "scope-expired-lease" {
			t.Fatalf("RecoveredScopeIDs = %v, want [scope-expired-lease]", result.RecoveredScopeIDs)
		}

		var status string
		var leaseOwner sql.NullString
		var claimUntil sql.NullTime
		if err := db.QueryRowContext(ctx, `
			SELECT status, lease_owner, claim_until
			FROM fact_work_items
			WHERE scope_id = 'scope-expired-lease'
			  AND generation_id = 'gen-expired-lease'
			  AND stage = 'projector'
			  AND domain = 'source_local'
		`).Scan(&status, &leaseOwner, &claimUntil); err != nil {
			t.Fatalf("query reclaimed projector work: %v", err)
		}
		if status != "pending" {
			t.Fatalf("reclaimed status = %q, want pending", status)
		}
		if leaseOwner.Valid {
			t.Fatalf("reclaimed lease_owner = %q, want cleared (NULL)", leaseOwner.String)
		}
		if claimUntil.Valid {
			t.Fatalf("reclaimed claim_until = %v, want cleared (NULL)", claimUntil.Time)
		}
	})

	// ---------------------------------------------------------------------------
	// Scenario 6 (negative): a LIVE lease must still block re-drive.
	// Isolated schema: only scope-live-lease is seeded with a 'running'
	// source-local projector row whose lease does not expire for 4 more
	// minutes — a worker is genuinely, currently projecting it. This proves the
	// fix discriminates on lease expiry, not merely on status, so it cannot
	// race a live worker's in-flight canonical write.
	// ---------------------------------------------------------------------------
	t.Run("LiveLeaseNotReclaimed", func(t *testing.T) {
		db := openLivenessProofDB(t, dsn)
		provisionLivenessSchema(t, db, generationLivenessLiveLeaseOnlySeedSQL)
		store := NewGenerationLivenessStore(SQLDB{DB: db})
		ctx := context.Background()

		result, err := store.RecoverWedgedGenerations(ctx, policy, now)
		if err != nil {
			t.Fatalf("RecoverWedgedGenerations() error = %v", err)
		}
		if result.Recovered != 0 {
			t.Fatalf("Recovered = %d, want 0 (a live lease must still block re-drive)", result.Recovered)
		}

		var status string
		var leaseOwner sql.NullString
		if err := db.QueryRowContext(ctx, `
			SELECT status, lease_owner
			FROM fact_work_items
			WHERE scope_id = 'scope-live-lease'
			  AND generation_id = 'gen-live-lease'
			  AND stage = 'projector'
			  AND domain = 'source_local'
		`).Scan(&status, &leaseOwner); err != nil {
			t.Fatalf("query live-lease projector work: %v", err)
		}
		if status != "running" {
			t.Fatalf("live-lease status = %q, want running (untouched)", status)
		}
		if !leaseOwner.Valid || leaseOwner.String != "ingester" {
			t.Fatalf("live-lease lease_owner = %v, want 'ingester' (untouched)", leaseOwner)
		}
	})
}
