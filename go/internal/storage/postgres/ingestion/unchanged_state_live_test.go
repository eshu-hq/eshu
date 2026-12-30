// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason disposable PostgreSQL 18 proof for IngestionStore.CommitClaimedUnchangedState on both the in-tree HeartbeatClaim path (active claim persists cursor with zero fact_records/scope_generations/fact_work_items rows; stale fencing token fails closed) and the split claim-plane path (persists cursor cleanly without writing generation_commit_fences or requiring a scope_generations row)
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/collectorcursor"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestIngestionStoreCommitClaimedUnchangedStateLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the CommitClaimedUnchangedState live PG18 proof")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "unchanged_state_live", func(ctx context.Context, db *sql.DB) error {
		return ApplyBootstrap(ctx, SQLDB{DB: db})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	// heartbeatWorkflowClaimQuery parses scanner_image_scan_results in its
	// derived-scanner OR EXISTS branch, while migration 241a is public-only and
	// skipped in isolated schemas. Create the empty stub table in this isolated
	// schema so the real in-tree HeartbeatClaim statement executes end-to-end.
	if _, err := database.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_scan_results (
    work_item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    scan_scope_id TEXT NOT NULL,
    scan_generation_id TEXT NOT NULL,
    claim_id TEXT NOT NULL,
    claim_fencing_token BIGINT NOT NULL,
    claim_owner_id TEXT NOT NULL
)`); err != nil {
		t.Fatalf("create isolated scanner_image_scan_results stub: %v", err)
	}

	sqlDB := SQLDB{DB: database}
	cursorStore := collectorcursor.NewStore(sqlDB)
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. In-tree HeartbeatClaim path: real workflow run, work item, and active claim.
	const (
		inTreeInst  = "inst-unchanged-live"
		inTreeKind  = "grafana"
		inTreeScope = "scope-unchanged-in-tree"
		inTreeRun   = "run-unchanged-in-tree"
		inTreeItem  = "item-unchanged-in-tree"
		inTreeGen   = "gen-unchanged-in-tree"
	)
	if _, err := database.ExecContext(ctx,
		`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
		inTreeRun, string(workflow.TriggerKindSchedule), string(workflow.RunStatusCollectionPending), now,
	); err != nil {
		t.Fatalf("insert workflow_runs: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		`INSERT INTO workflow_work_items (
			work_item_id, run_id, collector_kind, collector_instance_id,
			source_system, scope_id, acceptance_unit_id, source_run_id,
			generation_id, fairness_key, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $3, $5, $5, $6, $6, $5, 'pending', $7, $7)`,
		inTreeItem, inTreeRun, inTreeKind, inTreeInst, inTreeScope, inTreeGen, now,
	); err != nil {
		t.Fatalf("insert workflow_work_items: %v", err)
	}

	controlStore := workflowcontrol.NewWorkflowControlStore(sqlDB)
	claimedItem, claim, found, err := controlStore.ClaimNextEligible(ctx, workflow.ClaimSelector{
		CollectorKind:       scope.CollectorKind(inTreeKind),
		CollectorInstanceID: inTreeInst,
		OwnerID:             "owner-unchanged-live",
		ClaimID:             "claim-unchanged-live-1",
	}, now, 5*time.Minute)
	if err != nil || !found {
		t.Fatalf("ClaimNextEligible = (found=%v, err=%v), want found", found, err)
	}

	inTreeStore := NewIngestionStore(sqlDB)
	inTreeStore.Now = func() time.Time { return now }
	inTreeScopeValue := scope.IngestionScope{
		ScopeID:       inTreeScope,
		SourceSystem:  inTreeKind,
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorKind(inTreeKind),
		PartitionKey:  inTreeScope,
	}
	inTreeGeneration := scope.ScopeGeneration{
		GenerationID: inTreeGen,
		ScopeID:      inTreeScope,
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
	inTreeMutation := workflow.ClaimMutation{
		WorkItemID:    claimedItem.WorkItemID,
		ClaimID:       claim.ClaimID,
		FencingToken:  claim.FencingToken,
		OwnerID:       claim.OwnerID,
		ObservedAt:    now,
		LeaseDuration: 5 * time.Minute,
		ScopeID:       inTreeScope,
		SourceRunID:   inTreeGen,
		GenerationID:  inTreeGen,
	}

	inTreeKey := collectorcursor.Key{
		CollectorInstanceID: inTreeInst,
		CollectorKind:       inTreeKind,
		ScopeID:             inTreeScope,
	}
	// Seed initial cursor (v=0 -> v=1) on unchanged path.
	if err := inTreeStore.CommitClaimedUnchangedState(
		ctx,
		inTreeMutation,
		inTreeScopeValue,
		inTreeGeneration,
		collectorcursor.CompareAndAdvanceWriter(inTreeKey, 0, collectorcursor.Update{
			ETag:         `W/"etag-v1"`,
			GenerationID: inTreeGen,
			Outcome:      collectorcursor.OutcomeUnchanged,
			ObservedAt:   now,
		}),
	); err != nil {
		t.Fatalf("CommitClaimedUnchangedState(in-tree seed) error = %v", err)
	}

	// TouchUnchanged (v=1 -> v=1) on the same active claim.
	tTouch := now.Add(time.Minute)
	inTreeStore.Now = func() time.Time { return tTouch }
	if err := inTreeStore.CommitClaimedUnchangedState(
		ctx,
		inTreeMutation,
		inTreeScopeValue,
		inTreeGeneration,
		collectorcursor.TouchUnchangedWriter(inTreeKey, 1, "gen-unchanged-touch", tTouch),
	); err != nil {
		t.Fatalf("CommitClaimedUnchangedState(in-tree touch) error = %v", err)
	}

	cur, found, err := cursorStore.GetCursor(ctx, inTreeKey)
	if err != nil || !found {
		t.Fatalf("GetCursor(in-tree) = (found=%v, err=%v)", found, err)
	}
	if cur.CASVersion != 1 || cur.ETag != `W/"etag-v1"` || cur.LastOutcome != collectorcursor.OutcomeUnchanged || cur.LastGenerationID != "gen-unchanged-touch" {
		t.Fatalf("unexpected in-tree cursor: %+v", cur)
	}
	if cur.LastUnchangedAt == nil || !cur.LastUnchangedAt.Equal(tTouch) {
		t.Fatalf("LastUnchangedAt = %v, want %v", cur.LastUnchangedAt, tTouch)
	}

	// Verify zero scope_generations, fact_records, and fact_work_items rows were written.
	for _, table := range []string{"scope_generations", "fact_records", "fact_work_items"} {
		var count int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE scope_id = $1`, inTreeScope).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("%s count for unchanged scope = %d, want 0", table, count)
		}
	}

	// Stale fencing token MUST fail HeartbeatClaim and leave cursor untouched.
	staleMutation := inTreeMutation
	staleMutation.FencingToken = claim.FencingToken + 99
	err = inTreeStore.CommitClaimedUnchangedState(
		ctx,
		staleMutation,
		inTreeScopeValue,
		inTreeGeneration,
		collectorcursor.CompareAndAdvanceWriter(inTreeKey, 1, collectorcursor.Update{
			ETag:         `W/"stale-must-not-land"`,
			GenerationID: "gen-stale",
			Outcome:      collectorcursor.OutcomeUnchanged,
			ObservedAt:   tTouch.Add(time.Minute),
		}),
	)
	if !errors.Is(err, workflow.ErrClaimRejected) {
		t.Fatalf("stale fencing token error = %v, want ErrClaimRejected", err)
	}
	afterStale, found, err := cursorStore.GetCursor(ctx, inTreeKey)
	if err != nil || !found || afterStale.CASVersion != 1 || afterStale.ETag != `W/"etag-v1"` {
		t.Fatalf("stale fencing token mutated cursor: %+v (found=%v, err=%v)", afterStale, found, err)
	}

	// 2. Split claim-plane path: persists cursor with ZERO scope_generations and ZERO generation_commit_fences rows.
	const (
		planeInst  = "inst-unchanged-plane"
		planeKind  = "pagerduty"
		planeScope = "scope-unchanged-plane"
		planeGen   = "gen-unchanged-plane"
	)
	pinner := &claimFenceFakePinner{}
	planeStore := NewIngestionStore(sqlDB)
	planeStore.Now = func() time.Time { return now }
	planeStore.ClaimPlane = &ClaimPlaneFence{
		Pinner:     pinner,
		Code:       claimFenceTestCode,
		PinBackoff: time.Microsecond,
		Ticks:      func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} },
	}
	planeKey := collectorcursor.Key{
		CollectorInstanceID: planeInst,
		CollectorKind:       planeKind,
		ScopeID:             planeScope,
	}
	if err := planeStore.CommitClaimedUnchangedState(
		ctx,
		claimFenceTestMutation(planeScope, planeGen, "claim-plane-unchanged-1", 4),
		claimFenceTestScope(planeScope),
		claimFenceTestGeneration(planeScope, planeGen, now),
		collectorcursor.CompareAndAdvanceWriter(planeKey, 0, collectorcursor.Update{
			CursorValue:  "plane-cursor-1",
			ETag:         `W/"plane-v1"`,
			GenerationID: planeGen,
			Outcome:      collectorcursor.OutcomeUnchanged,
			ObservedAt:   now,
		}),
	); err != nil {
		t.Fatalf("CommitClaimedUnchangedState(split claim plane) error = %v", err)
	}

	planeCur, found, err := cursorStore.GetCursor(ctx, planeKey)
	if err != nil || !found {
		t.Fatalf("GetCursor(plane) = (found=%v, err=%v)", found, err)
	}
	if planeCur.CASVersion != 1 || planeCur.CursorValue != "plane-cursor-1" || planeCur.ETag != `W/"plane-v1"` {
		t.Fatalf("unexpected plane cursor: %+v", planeCur)
	}
	for _, table := range []string{"scope_generations", "fact_records", "fact_work_items", "generation_commit_fences"} {
		var count int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE scope_id = $1`, planeScope).Scan(&count); err != nil {
			t.Fatalf("count %s for plane scope: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("%s count for split claim-plane unchanged scope = %d, want 0", table, count)
		}
	}
}
