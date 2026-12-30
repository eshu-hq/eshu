// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11357 real PostgreSQL 18 proof that repository retirement and ProjectorQueue.Fail fence active Go evidence and reopen cross-scope holders, and stay crash-safe in both orders
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

const goFence11357LeaseOwner = "11357-projector"

func seedRepoForGoRetirement(t *testing.T, ctx context.Context, db *sql.DB, repoID string) string {
	t.Helper()
	gitScope := "git-scope:" + repoID
	gitGen := gitScope + "/g1"
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
	(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	 observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, now(), now(), 'active', NULL, '{}'::jsonb)`,
		gitScope, repoID); err != nil {
		t.Fatalf("seed git scope %s: %v", gitScope, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
	(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', now(), now(), 'active', now(), '{}'::jsonb)`,
		gitGen, gitScope); err != nil {
		t.Fatalf("seed git generation %s: %v", gitGen, err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
		gitScope, gitGen); err != nil {
		t.Fatalf("activate git scope %s: %v", gitScope, err)
	}
	return gitScope
}

func seedClaimedGoProjectorWork(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID, scopeID, generationID, leaseOwner string,
	attempt int,
) projector.ScopeGenerationWork {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items
	(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
	 lease_owner, claim_until, last_attempt_at, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'projector', 'source_local', 'claimed', $4,
	 $5, now() + interval '5 minutes', now(), '{}'::jsonb, now(), now())`,
		workItemID, scopeID, generationID, attempt, leaseOwner); err != nil {
		t.Fatalf("seed claimed projector work %s: %v", workItemID, err)
	}
	return projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: scopeID},
		Generation:   scope.ScopeGeneration{ScopeID: scopeID, GenerationID: generationID},
		WorkItemID:   workItemID,
		AttemptCount: attempt,
	}
}

func seedPendingGoSuccessorWork(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, leaseOwner string,
) projector.ScopeGenerationWork {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
	(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'snapshot', now(), now(), 'pending', '{}'::jsonb)`,
		generationID, scopeID); err != nil {
		t.Fatalf("seed pending go generation %s: %v", generationID, err)
	}
	workItemID := "projector_" + scopeID + "_" + generationID
	return seedClaimedGoProjectorWork(t, ctx, db, workItemID, scopeID, generationID, leaseOwner, 1)
}

func readWorkItemStatus(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		`SELECT status FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(&status); err != nil {
		t.Fatalf("read work item %s status: %v", workItemID, err)
	}
	return status
}

func readScopeActiveGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID string) sql.NullString {
	t.Helper()
	var active sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeID).Scan(&active); err != nil {
		t.Fatalf("read scope %s active_generation_id: %v", scopeID, err)
	}
	return active
}

func readGenerationStatus(t *testing.T, ctx context.Context, db *sql.DB, generationID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		`SELECT status FROM scope_generations WHERE generation_id = $1`, generationID).Scan(&status); err != nil {
		t.Fatalf("read generation %s status: %v", generationID, err)
	}
	return status
}

func holderSupportVerdictNotCalled(c *convergence, holder string) bool {
	c.t.Helper()
	var count int
	if err := c.db.QueryRowContext(c.ctx, `
SELECT count(*) FROM supply_chain_impact_finding_supports s
JOIN ingestion_scopes sc ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
WHERE s.scope_id = $1
  AND s.payload->>'runtime_reachability' = $2`, holder, string(supplychaincore.GoVulnReachabilityNotCalled)).Scan(&count); err != nil {
		c.t.Fatalf("read holder support verdict: %v", err)
	}
	return count > 0
}

func isDeadlockErr(err error) bool {
	var pgErr *pgconn.PgError
	return err != nil && errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func wiredGoProjectorQueue(db *sql.DB, leaseOwner string) projectorqueue.ProjectorQueue {
	q := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: db}, leaseOwner, 5*time.Minute)
	q.MaxAttempts = 1
	q.GoEvidenceFencer = goEvidenceFenceStore(db, nil)
	return q
}

func wiredGoRetirementFencer(db *sql.DB) retirementstore.RetirementFencer {
	handle := postgres.SQLDB{DB: db}
	fencer := retirementstore.NewRetirementFencer(handle, handle).WithGoEvidenceFencer(goEvidenceFenceStore(db, nil))
	fencer.Options.DrainPollInterval = 20 * time.Millisecond
	fencer.Options.RetryMinSleep = 10 * time.Millisecond
	fencer.Options.RetryMaxSleep = 30 * time.Millisecond
	return fencer
}

// TestRetirementFencesGoEvidenceAndReopensCrossScopeHolderLive proves AC5:
// retiring a repository whose Go-reachability scope holds active evidence fences
// the Go scope before retirement nulls its pointer, reopens a holder outside the
// retired repository's own scopes, causes that holder to lose its stale
// not_called verdict once drained, and is idempotent on retry.
func TestRetirementFencesGoEvidenceAndReopensCrossScopeHolderLive(t *testing.T) {
	c := newGoEvidenceConvergence(t)
	seed := seedGoEvidenceChain(c, "113571", 1)
	repoID := strings.TrimPrefix(seed.goScopes[0], "go-reachability://")
	gitScope := seedRepoForGoRetirement(t, c.ctx, c.db, repoID)

	c.drain()
	settleSupplyChainImpactSupports(t, c.ctx, c.db)
	if !holderSupportVerdictNotCalled(c, seed.holder) {
		t.Fatal("holder must carry the not_called Go verdict before retirement")
	}

	handle := postgres.SQLDB{DB: c.db}
	req := retirementstore.FenceRequest{
		Retirements:        []retirementstore.FenceRetirement{{RetirementID: "rr_11357_ret1", RepoID: repoID, ScopeID: gitScope}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ActorClass:         "operator",
		IdempotencyKeyHash: "key-rr-11357-ret1",
	}
	fencer := wiredGoRetirementFencer(c.db)
	if _, err := fencer.FenceRepository(c.ctx, req); err != nil {
		t.Fatalf("FenceRepository: %v", err)
	}
	if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.Valid {
		t.Fatalf("go scope active_generation_id after retirement fence = %q, want NULL", ptr.String)
	}
	if status := readWorkItemStatus(t, c.ctx, c.db, seed.item); status != "pending" {
		t.Fatalf("cross-scope holder item status after retirement fence = %q, want pending", status)
	}

	again, err := fencer.FenceRepository(c.ctx, req)
	if err != nil {
		t.Fatalf("second FenceRepository: %v", err)
	}
	if again.GenerationsFenced != 0 {
		t.Fatalf("second FenceRepository moved %d generations, want 0", again.GenerationsFenced)
	}

	purged, err := retirementstore.NewRetirementPurger(handle, handle).PurgeRetired(c.ctx, retirementstore.PurgeRequest{RepoIDs: []string{repoID}})
	if err != nil || len(purged.Completed) != 1 {
		t.Fatalf("PurgeRetired = %+v, %v, want 1 completion", purged, err)
	}

	c.drain()
	if holderSupportVerdictNotCalled(c, seed.holder) {
		t.Fatal("cross-scope holder still carries stale not_called verdict after repository retirement")
	}
}

// TestProjectorFailFencesActiveGoEvidenceAndReopensHolderLive proves that
// ProjectorQueue.Fail terminal failure fences an active non-spared Go generation
// and reopens cross-scope holders, while leaving pending-generation failures,
// #7978 spared generations, and stale-claim rejections untouched.
func TestProjectorFailFencesActiveGoEvidenceAndReopensHolderLive(t *testing.T) {
	c := newGoEvidenceConvergence(t)
	queue := wiredGoProjectorQueue(c.db, goFence11357LeaseOwner)

	t.Run("active_non_spared_go_generation_fences_and_reopens_holder", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113572", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		if !holderSupportVerdictNotCalled(c, seed.holder) {
			t.Fatal("holder must carry not_called verdict before Fail")
		}
		work := seedClaimedGoProjectorWork(t, c.ctx, c.db,
			"refinalize_"+seed.goScopes[0]+"_"+seed.generations[0],
			seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 1)

		if err := queue.Fail(c.ctx, work, errors.New("terminal projection error")); err != nil {
			t.Fatalf("ProjectorQueue.Fail: %v", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.Valid {
			t.Fatalf("go scope active_generation_id after Fail = %q, want NULL", ptr.String)
		}
		if status := readGenerationStatus(t, c.ctx, c.db, seed.generations[0]); status != "superseded" {
			t.Fatalf("fenced go generation status = %q, want superseded", status)
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, work.WorkItemID); status != "dead_letter" {
			t.Fatalf("projector work status = %q, want dead_letter", status)
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, seed.item); status != "pending" {
			t.Fatalf("holder work status after Fail = %q, want pending", status)
		}
		c.drain()
		if holderSupportVerdictNotCalled(c, seed.holder) {
			t.Fatal("holder still carries stale not_called verdict after ProjectorQueue.Fail")
		}
	})

	t.Run("pending_generation_fail_leaves_active_go_generation_untouched", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113573", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		pendingWork := seedPendingGoSuccessorWork(t, c.ctx, c.db, seed.goScopes[0], seed.goScopes[0]+"/g2", goFence11357LeaseOwner)
		if err := queue.Fail(c.ctx, pendingWork, errors.New("terminal pending failure")); err != nil {
			t.Fatalf("ProjectorQueue.Fail pending: %v", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.String != seed.generations[0] {
			t.Fatalf("active pointer = %v, want %q preserved", ptr, seed.generations[0])
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, seed.item); status != "succeeded" {
			t.Fatalf("holder work status = %q, want succeeded (untouched)", status)
		}
	})

	t.Run("spared_reconcile_generation_stays_active_and_unfenced", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113574", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		if _, err := c.db.ExecContext(c.ctx, `
UPDATE scope_generations
SET payload = jsonb_build_object('reconcile_requested_at', now())
WHERE generation_id = $1`, seed.generations[0]); err != nil {
			t.Fatalf("stamp reconcile_requested_at: %v", err)
		}
		canonicalID := "projector_" + seed.goScopes[0] + "_" + seed.generations[0]
		work := seedClaimedGoProjectorWork(t, c.ctx, c.db, canonicalID, seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 1)
		if err := queue.Fail(c.ctx, work, errors.New("terminal reconcile failure")); err != nil {
			t.Fatalf("ProjectorQueue.Fail spared: %v", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.String != seed.generations[0] {
			t.Fatalf("spared generation active pointer = %v, want %q preserved", ptr, seed.generations[0])
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, seed.item); status != "succeeded" {
			t.Fatalf("holder of spared generation status = %q, want succeeded (untouched)", status)
		}
	})

	t.Run("stale_claim_rejected_without_fencing", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113575", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		work := seedClaimedGoProjectorWork(t, c.ctx, c.db,
			"refinalize_"+seed.goScopes[0]+"_"+seed.generations[0],
			seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 2)
		stale := work
		stale.AttemptCount = 1
		if err := queue.Fail(c.ctx, stale, errors.New("stale terminal failure")); !errors.Is(err, projectorqueue.ErrProjectorClaimRejected) {
			t.Fatalf("stale Fail error = %v, want ErrProjectorClaimRejected", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.String != seed.generations[0] {
			t.Fatalf("active pointer after stale Fail = %v, want %q preserved", ptr, seed.generations[0])
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, seed.item); status != "succeeded" {
			t.Fatalf("holder status after stale Fail = %q, want succeeded", status)
		}
	})
}

// TestGoEvidenceCrashSafetyBetweenFenceAndRetirementOrFailLive proves AC4:
// crashing between the Go fence and retirement, or between the Go fence and the
// failed work item, is safe and converges cleanly in both orders.
func TestGoEvidenceCrashSafetyBetweenFenceAndRetirementOrFailLive(t *testing.T) {
	c := newGoEvidenceConvergence(t)
	fencer := wiredGoRetirementFencer(c.db)
	queue := wiredGoProjectorQueue(c.db, goFence11357LeaseOwner)

	t.Run("crash_after_fence_before_retirement_and_late_fence_after_retirement", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113576", 1)
		repoID := strings.TrimPrefix(seed.goScopes[0], "go-reachability://")
		gitScope := seedRepoForGoRetirement(t, c.ctx, c.db, repoID)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)

		res, err := goEvidenceFence(c.ctx, c.db, seed.goScopes[0], seed.generations[0], nil)
		if err != nil || res.Fenced != 1 || res.HoldersReopened != 1 {
			t.Fatalf("pre-crash fence = %+v, %v, want 1 fenced and 1 reopened", res, err)
		}
		req := retirementstore.FenceRequest{
			Retirements:        []retirementstore.FenceRetirement{{RetirementID: "rr_11357_crash1", RepoID: repoID, ScopeID: gitScope}},
			ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
			ActorClass:         "operator",
			IdempotencyKeyHash: "key-rr-11357-crash1",
		}
		if _, err := fencer.FenceRepository(c.ctx, req); err != nil {
			t.Fatalf("resumed FenceRepository after crash: %v", err)
		}
		late, err := goEvidenceFence(c.ctx, c.db, seed.goScopes[0], seed.generations[0], nil)
		if err != nil || late.Fenced != 0 || late.HoldersReopened != 0 {
			t.Fatalf("late fence after retirement = %+v, %v, want 0/0/nil", late, err)
		}
		c.drain()
		if holderSupportVerdictNotCalled(c, seed.holder) {
			t.Fatal("holder kept stale not_called verdict after crash-resumed retirement")
		}
	})

	t.Run("crash_after_fence_before_fail_blocks_ack_and_fail_resumes", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113577", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		work := seedClaimedGoProjectorWork(t, c.ctx, c.db,
			"refinalize_"+seed.goScopes[0]+"_"+seed.generations[0],
			seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 1)

		res, err := goEvidenceFence(c.ctx, c.db, seed.goScopes[0], seed.generations[0], nil)
		if err != nil || res.Fenced != 1 || res.HoldersReopened != 1 {
			t.Fatalf("pre-crash fence = %+v, %v, want 1 fenced and 1 reopened", res, err)
		}
		if err := queue.Fail(c.ctx, work, errors.New("resumed terminal failure")); err != nil {
			t.Fatalf("resumed Fail: %v", err)
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, work.WorkItemID); status != "dead_letter" {
			t.Fatalf("work status after resumed Fail = %q, want dead_letter", status)
		}
		c.drain()
		if holderSupportVerdictNotCalled(c, seed.holder) {
			t.Fatal("holder kept stale not_called verdict after crash-resumed Fail")
		}

		seed2 := seedGoEvidenceChain(c, "113578", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		work2 := seedClaimedGoProjectorWork(t, c.ctx, c.db,
			"refinalize_"+seed2.goScopes[0]+"_"+seed2.generations[0],
			seed2.goScopes[0], seed2.generations[0], goFence11357LeaseOwner, 1)
		if _, err := goEvidenceFence(c.ctx, c.db, seed2.goScopes[0], seed2.generations[0], nil); err != nil {
			t.Fatalf("pre-ack fence: %v", err)
		}
		if err := queue.Ack(c.ctx, work2, projectorruntime.Result{}); !errors.Is(err, failure.ErrWorkSuperseded) {
			t.Fatalf("Ack after crash fence = %v, want ErrWorkSuperseded", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed2.goScopes[0]); ptr.Valid {
			t.Fatalf("pointer revived after Ack = %q, want NULL", ptr.String)
		}
	})

	t.Run("successor_ack_between_fence_and_fail_preserves_successor", func(t *testing.T) {
		seed := seedGoEvidenceChain(c, "113579", 1)
		c.drain()
		settleSupplyChainImpactSupports(t, c.ctx, c.db)
		oldWork := seedClaimedGoProjectorWork(t, c.ctx, c.db,
			"refinalize_"+seed.goScopes[0]+"_"+seed.generations[0],
			seed.goScopes[0], seed.generations[0], goFence11357LeaseOwner, 1)
		succWork := seedPendingGoSuccessorWork(t, c.ctx, c.db, seed.goScopes[0], seed.goScopes[0]+"/g2", goFence11357LeaseOwner)

		if _, err := goEvidenceFence(c.ctx, c.db, seed.goScopes[0], seed.generations[0], nil); err != nil {
			t.Fatalf("fence old generation: %v", err)
		}
		if err := queue.Ack(c.ctx, succWork, projectorruntime.Result{}); err != nil {
			t.Fatalf("Ack successor: %v", err)
		}
		if err := queue.Fail(c.ctx, oldWork, errors.New("late fail of fenced old generation")); err != nil {
			t.Fatalf("late Fail of old generation: %v", err)
		}
		if ptr := readScopeActiveGen(t, c.ctx, c.db, seed.goScopes[0]); ptr.String != succWork.Generation.GenerationID {
			t.Fatalf("pointer after late Fail = %v, want successor %q", ptr, succWork.Generation.GenerationID)
		}
		if status := readWorkItemStatus(t, c.ctx, c.db, oldWork.WorkItemID); status != "dead_letter" {
			t.Fatalf("old work status = %q, want dead_letter", status)
		}
	})
}
