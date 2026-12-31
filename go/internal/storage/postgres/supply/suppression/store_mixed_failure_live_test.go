// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppression

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestVulnerabilitySuppressionStoreRecoversFailedSuccessorWithActivePredecessor(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the vulnerability suppression transaction proof")
	}

	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(
		ctx,
		"DELETE FROM ingestion_scopes WHERE scope_id=$1",
		vulnerabilitySuppressionScopeID,
	); err != nil {
		t.Fatalf("clean operator scope: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(
			context.Background(),
			"DELETE FROM ingestion_scopes WHERE scope_id=$1",
			vulnerabilitySuppressionScopeID,
		)
	})

	store := NewVulnerabilitySuppressionStore(SQLDB{DB: db})
	authoredAt := time.Date(2026, time.July, 28, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return authoredAt }
	activeMutation := vulnerabilitySuppressionMutationFixture(
		"suppression-mixed-lineage",
		"CVE-2026-00006",
		authoredAt,
	)
	active, err := store.Upsert(ctx, activeMutation)
	if err != nil {
		t.Fatalf("active predecessor Upsert() error = %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status='active'
WHERE generation_id=$1`,
		active.GenerationID,
	); err != nil {
		t.Fatalf("activate predecessor generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes
SET status='active', active_generation_id=$1
WHERE scope_id=$2`,
		active.GenerationID,
		vulnerabilitySuppressionScopeID,
	); err != nil {
		t.Fatalf("activate predecessor scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status='succeeded'
WHERE stage='projector' AND scope_id=$2 AND generation_id=$1`,
		active.GenerationID,
		vulnerabilitySuppressionScopeID,
	); err != nil {
		t.Fatalf("activate predecessor generation: %v", err)
	}

	failedMutation := vulnerabilitySuppressionMutationFixture(
		"suppression-mixed-lineage",
		"CVE-2026-00006",
		authoredAt.Add(time.Minute),
	)
	failedMutation.Payload["reason"] = "synthetic successor policy revision"
	failed, err := store.Upsert(ctx, failedMutation)
	if err != nil {
		t.Fatalf("successor Upsert() error = %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status='failed'
WHERE generation_id=$1`,
		failed.GenerationID,
	); err != nil {
		t.Fatalf("fail successor generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status='dead_letter',
    attempt_count=3,
    lease_owner=NULL,
    claim_until=NULL,
    visible_at=NULL,
    next_attempt_at=NULL,
    failure_class='projection_bug',
    failure_message='synthetic terminal failure',
    failure_details='synthetic'
WHERE stage='projector' AND scope_id=$2 AND generation_id=$1`,
		failed.GenerationID,
		vulnerabilitySuppressionScopeID,
	); err != nil {
		t.Fatalf("fail successor generation: %v", err)
	}

	retryResults := make(chan VulnerabilitySuppressionMutationResult, 2)
	retryErrors := make(chan error, 2)
	var retryWG sync.WaitGroup
	for range 2 {
		retryWG.Add(1)
		go func() {
			defer retryWG.Done()
			result, retryErr := store.Upsert(ctx, failedMutation)
			retryResults <- result
			retryErrors <- retryErr
		}()
	}
	retryWG.Wait()
	close(retryResults)
	close(retryErrors)
	for retryErr := range retryErrors {
		if retryErr != nil {
			t.Fatalf("concurrent retry Upsert() error = %v, want failed successor recovery", retryErr)
		}
	}

	var (
		recovery     VulnerabilitySuppressionMutationResult
		changedCount int
	)
	for result := range retryResults {
		if recovery.GenerationID == "" {
			recovery = result
		} else if result.GenerationID != recovery.GenerationID {
			t.Fatalf(
				"concurrent retry generations = %q and %q, want one recovery generation",
				recovery.GenerationID,
				result.GenerationID,
			)
		}
		if result.Changed {
			changedCount++
			recovery = result
		}
	}
	if recovery.GenerationID == failed.GenerationID ||
		recovery.GenerationID == active.GenerationID {
		t.Fatalf(
			"recovery generation = %q, want a new generation after active %q and failed %q",
			recovery.GenerationID,
			active.GenerationID,
			failed.GenerationID,
		)
	}
	if changedCount != 1 {
		t.Fatalf("concurrent retry Changed count = %d, want exactly 1", changedCount)
	}

	var (
		activeStatus            string
		failedStatus            string
		failedWorkStatus        string
		recoveryStatus          string
		recoveryWorkStatus      string
		scopeStatus             string
		scopeActiveGenerationID string
		activeIngestedAt        time.Time
		failedIngestedAt        time.Time
		recoveryIngestedAt      time.Time
		generationCount         int
		workItemCount           int
	)
	if err := db.QueryRowContext(ctx, `
SELECT predecessor.status,
       failed.status,
       failed_work.status,
       recovery.status,
       recovery_work.status,
       scope.status,
       scope.active_generation_id,
       predecessor.ingested_at,
       failed.ingested_at,
       recovery.ingested_at
FROM scope_generations AS predecessor
JOIN scope_generations AS failed ON failed.generation_id=$2
JOIN scope_generations AS recovery ON recovery.generation_id=$3
JOIN ingestion_scopes AS scope ON scope.scope_id=predecessor.scope_id
JOIN fact_work_items AS failed_work
  ON failed_work.scope_id=failed.scope_id
 AND failed_work.generation_id=failed.generation_id
 AND failed_work.stage='projector'
JOIN fact_work_items AS recovery_work
  ON recovery_work.scope_id=recovery.scope_id
 AND recovery_work.generation_id=recovery.generation_id
 AND recovery_work.stage='projector'
WHERE predecessor.generation_id=$1`,
		active.GenerationID,
		failed.GenerationID,
		recovery.GenerationID,
	).Scan(
		&activeStatus,
		&failedStatus,
		&failedWorkStatus,
		&recoveryStatus,
		&recoveryWorkStatus,
		&scopeStatus,
		&scopeActiveGenerationID,
		&activeIngestedAt,
		&failedIngestedAt,
		&recoveryIngestedAt,
	); err != nil {
		t.Fatalf("read mixed-lineage lifecycle: %v", err)
	}
	if activeStatus != "active" ||
		scopeStatus != "active" ||
		scopeActiveGenerationID != active.GenerationID {
		t.Fatalf(
			"active predecessor generation/scope/pointer = %q/%q/%q, want active/active/%q",
			activeStatus,
			scopeStatus,
			scopeActiveGenerationID,
			active.GenerationID,
		)
	}
	if failedStatus != "failed" || failedWorkStatus != "dead_letter" {
		t.Fatalf(
			"failed successor generation/work = %q/%q, want failed/dead_letter",
			failedStatus,
			failedWorkStatus,
		)
	}
	if recoveryStatus != "pending" || recoveryWorkStatus != "pending" {
		t.Fatalf(
			"recovery generation/work = %q/%q, want pending/pending",
			recoveryStatus,
			recoveryWorkStatus,
		)
	}
	if !failedIngestedAt.After(activeIngestedAt) ||
		!recoveryIngestedAt.After(failedIngestedAt) {
		t.Fatalf(
			"lineage ingestion order = %s, %s, %s, want strictly increasing under a fixed clock",
			activeIngestedAt,
			failedIngestedAt,
			recoveryIngestedAt,
		)
	}
	if err := db.QueryRowContext(
		ctx,
		"SELECT count(*) FROM scope_generations WHERE scope_id=$1",
		vulnerabilitySuppressionScopeID,
	).Scan(&generationCount); err != nil {
		t.Fatalf("count mixed-lineage generations: %v", err)
	}
	if err := db.QueryRowContext(
		ctx,
		"SELECT count(*) FROM fact_work_items WHERE stage='projector' AND scope_id=$1",
		vulnerabilitySuppressionScopeID,
	).Scan(&workItemCount); err != nil {
		t.Fatalf("count mixed-lineage work items: %v", err)
	}
	if generationCount != 3 || workItemCount != 3 {
		t.Fatalf("mixed-lineage generations/work items = %d/%d, want 3/3", generationCount, workItemCount)
	}

	noOp, err := store.Upsert(ctx, failedMutation)
	if err != nil {
		t.Fatalf("post-recovery identical Upsert() error = %v", err)
	}
	if noOp.Changed || noOp.GenerationID != recovery.GenerationID {
		t.Fatalf(
			"post-recovery identical result = %#v, want unchanged generation %q",
			noOp,
			recovery.GenerationID,
		)
	}
}
