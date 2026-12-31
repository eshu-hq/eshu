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

func TestVulnerabilitySuppressionStoreIsIdempotentAndPreservesConcurrentUpdates(t *testing.T) {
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
	if _, err := db.ExecContext(ctx, "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID); err != nil {
		t.Fatalf("clean operator scope: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID)
	})

	store := NewVulnerabilitySuppressionStore(SQLDB{DB: db})
	authoredAt := time.Date(2026, time.July, 27, 12, 0, 0, 0, time.UTC)
	first := vulnerabilitySuppressionMutationFixture("suppression-a", "CVE-2026-00001", authoredAt)
	firstResult, err := store.Upsert(ctx, first)
	if err != nil {
		t.Fatalf("first Upsert() error = %v", err)
	}
	if !firstResult.Changed {
		t.Fatal("first Upsert() Changed = false, want true")
	}
	retryResult, err := store.Upsert(ctx, first)
	if err != nil {
		t.Fatalf("retry Upsert() error = %v", err)
	}
	if retryResult.Changed {
		t.Fatal("retry Upsert() Changed = true, want false")
	}
	if retryResult.GenerationID != firstResult.GenerationID {
		t.Fatalf("retry generation = %q, want %q", retryResult.GenerationID, firstResult.GenerationID)
	}

	mutations := []VulnerabilitySuppressionMutation{
		vulnerabilitySuppressionMutationFixture("suppression-b", "CVE-2026-00002", authoredAt.Add(time.Minute)),
		vulnerabilitySuppressionMutationFixture("suppression-c", "CVE-2026-00003", authoredAt.Add(2*time.Minute)),
	}
	results := make(chan VulnerabilitySuppressionMutationResult, len(mutations))
	errors := make(chan error, len(mutations))
	var wg sync.WaitGroup
	for _, mutation := range mutations {
		mutation := mutation
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, upsertErr := store.Upsert(ctx, mutation)
			results <- result
			errors <- upsertErr
		}()
	}
	wg.Wait()
	close(results)
	close(errors)
	for upsertErr := range errors {
		if upsertErr != nil {
			t.Fatalf("concurrent Upsert() error = %v", upsertErr)
		}
	}
	for result := range results {
		if !result.Changed {
			t.Fatalf("concurrent result = %#v, want Changed=true", result)
		}
	}

	var (
		latestGenerationID string
		suppressionCount   int
		distinctKeys       int
		workItemCount      int
		generationCount    int
	)
	if err := db.QueryRowContext(ctx, `
SELECT generation_id
FROM scope_generations
WHERE scope_id=$1 AND status IN ('pending','active')
ORDER BY ingested_at DESC, generation_id DESC
LIMIT 1`, vulnerabilitySuppressionScopeID).Scan(&latestGenerationID); err != nil {
		t.Fatalf("read latest generation: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*), count(DISTINCT stable_fact_key)
FROM fact_records
WHERE scope_id=$1 AND generation_id=$2 AND fact_kind='vulnerability.suppression' AND is_tombstone=false`,
		vulnerabilitySuppressionScopeID, latestGenerationID,
	).Scan(&suppressionCount, &distinctKeys); err != nil {
		t.Fatalf("read latest suppressions: %v", err)
	}
	if suppressionCount != 3 || distinctKeys != 3 {
		t.Fatalf("latest suppression rows = %d/%d distinct, want 3/3", suppressionCount, distinctKeys)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM scope_generations WHERE scope_id=$1", vulnerabilitySuppressionScopeID).Scan(&generationCount); err != nil {
		t.Fatalf("count generations: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM fact_work_items WHERE scope_id=$1 AND stage='projector'", vulnerabilitySuppressionScopeID).Scan(&workItemCount); err != nil {
		t.Fatalf("count projector work: %v", err)
	}
	if generationCount != 3 || workItemCount != 3 {
		t.Fatalf("generations/work items = %d/%d, want 3/3 (identical retry must add neither)", generationCount, workItemCount)
	}
}

func TestVulnerabilitySuppressionStoreRecoversFailedGenerationOnIdenticalRetry(t *testing.T) {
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
	if _, err := db.ExecContext(ctx, "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID); err != nil {
		t.Fatalf("clean operator scope: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID)
	})

	store := NewVulnerabilitySuppressionStore(SQLDB{DB: db})
	authoredAt := time.Date(2026, time.July, 27, 12, 0, 0, 0, time.UTC)
	mutation := vulnerabilitySuppressionMutationFixture(
		"suppression-failed-retry",
		"CVE-2026-00005",
		authoredAt,
	)
	first, err := store.Upsert(ctx, mutation)
	if err != nil {
		t.Fatalf("first Upsert() error = %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status='failed'
WHERE generation_id=$1`,
		first.GenerationID,
	); err != nil {
		t.Fatalf("fail generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes
SET status='failed', active_generation_id=NULL
WHERE scope_id=$1`,
		vulnerabilitySuppressionScopeID,
	); err != nil {
		t.Fatalf("fail scope: %v", err)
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
WHERE stage='projector' AND scope_id=$1 AND generation_id=$2`,
		vulnerabilitySuppressionScopeID,
		first.GenerationID,
	); err != nil {
		t.Fatalf("dead-letter projector work: %v", err)
	}

	retryResults := make(chan VulnerabilitySuppressionMutationResult, 2)
	retryErrors := make(chan error, 2)
	var retryWG sync.WaitGroup
	for range 2 {
		retryWG.Add(1)
		go func() {
			defer retryWG.Done()
			result, retryErr := store.Upsert(ctx, mutation)
			retryResults <- result
			retryErrors <- retryErr
		}()
	}
	retryWG.Wait()
	close(retryResults)
	close(retryErrors)
	for retryErr := range retryErrors {
		if retryErr != nil {
			t.Fatalf("concurrent retry Upsert() error = %v, want failed generation lineage recovery", retryErr)
		}
	}

	var (
		retry        VulnerabilitySuppressionMutationResult
		changedCount int
	)
	for result := range retryResults {
		if retry.GenerationID == "" {
			retry = result
		} else if result.GenerationID != retry.GenerationID {
			t.Fatalf("concurrent retry generations = %q and %q, want one serialized recovery generation", retry.GenerationID, result.GenerationID)
		}
		if result.Changed {
			changedCount++
			retry = result
		}
	}
	if retry.GenerationID == first.GenerationID {
		t.Fatalf("retry generation = %q, want a new generation descended from the failed one", retry.GenerationID)
	}
	if changedCount != 1 {
		t.Fatalf("concurrent retry Changed count = %d, want exactly 1", changedCount)
	}

	var (
		failedGenerationStatus string
		failedWorkStatus       string
		retryGenerationStatus  string
		scopeStatus            string
		retryWorkStatus        string
		generationCount        int
		workItemCount          int
	)
	if err := db.QueryRowContext(ctx, `
SELECT status FROM scope_generations WHERE generation_id=$1`,
		first.GenerationID,
	).Scan(&failedGenerationStatus); err != nil {
		t.Fatalf("read failed generation: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT status FROM fact_work_items
WHERE stage='projector' AND scope_id=$1 AND generation_id=$2`,
		vulnerabilitySuppressionScopeID,
		first.GenerationID,
	).Scan(&failedWorkStatus); err != nil {
		t.Fatalf("read failed work item: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT generation.status, scope.status, work.status
FROM scope_generations AS generation
JOIN ingestion_scopes AS scope ON scope.scope_id=generation.scope_id
JOIN fact_work_items AS work
  ON work.scope_id=generation.scope_id
 AND work.generation_id=generation.generation_id
 AND work.stage='projector'
WHERE generation.generation_id=$1`,
		retry.GenerationID,
	).Scan(&retryGenerationStatus, &scopeStatus, &retryWorkStatus); err != nil {
		t.Fatalf("read recovery generation lifecycle: %v", err)
	}
	if failedGenerationStatus != "failed" || failedWorkStatus != "dead_letter" {
		t.Fatalf(
			"failed lineage statuses generation/work = %q/%q, want failed/dead_letter",
			failedGenerationStatus,
			failedWorkStatus,
		)
	}
	if retryGenerationStatus != "pending" || scopeStatus != "pending" || retryWorkStatus != "pending" {
		t.Fatalf(
			"recovery statuses generation/scope/work = %q/%q/%q, want pending/pending/pending",
			retryGenerationStatus,
			scopeStatus,
			retryWorkStatus,
		)
	}
	if err := db.QueryRowContext(
		ctx,
		"SELECT count(*) FROM scope_generations WHERE scope_id=$1",
		vulnerabilitySuppressionScopeID,
	).Scan(&generationCount); err != nil {
		t.Fatalf("count recovery generations: %v", err)
	}
	if err := db.QueryRowContext(
		ctx,
		"SELECT count(*) FROM fact_work_items WHERE stage='projector' AND scope_id=$1",
		vulnerabilitySuppressionScopeID,
	).Scan(&workItemCount); err != nil {
		t.Fatalf("count recovery work items: %v", err)
	}
	if generationCount != 2 || workItemCount != 2 {
		t.Fatalf("recovery generations/work items = %d/%d, want 2/2", generationCount, workItemCount)
	}

	noOp, err := store.Upsert(ctx, mutation)
	if err != nil {
		t.Fatalf("post-recovery identical Upsert() error = %v", err)
	}
	if noOp.Changed || noOp.GenerationID != retry.GenerationID {
		t.Fatalf("post-recovery identical result = %#v, want unchanged generation %q", noOp, retry.GenerationID)
	}
}

func TestVulnerabilitySuppressionStoreRollsBackWhenProjectorEnqueueFails(t *testing.T) {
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
	if _, err := db.ExecContext(ctx, "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID); err != nil {
		t.Fatalf("clean operator scope: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM ingestion_scopes WHERE scope_id=$1", vulnerabilitySuppressionScopeID)
	})

	const triggerName = "test_fail_vulnerability_suppression_enqueue"
	if _, err := db.ExecContext(ctx, `
CREATE OR REPLACE FUNCTION test_fail_vulnerability_suppression_enqueue()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.scope_id = 'operator:vulnerability_suppressions' THEN
        RAISE EXCEPTION 'synthetic projector enqueue failure';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS test_fail_vulnerability_suppression_enqueue ON fact_work_items;
CREATE TRIGGER test_fail_vulnerability_suppression_enqueue
BEFORE INSERT ON fact_work_items
FOR EACH ROW
EXECUTE FUNCTION test_fail_vulnerability_suppression_enqueue();
`); err != nil {
		t.Fatalf("install enqueue failure trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS "+triggerName+" ON fact_work_items")
		_, _ = db.ExecContext(context.Background(), "DROP FUNCTION IF EXISTS "+triggerName+"()")
	})

	store := NewVulnerabilitySuppressionStore(SQLDB{DB: db})
	mutation := vulnerabilitySuppressionMutationFixture(
		"suppression-rollback",
		"CVE-2026-00004",
		time.Date(2026, time.July, 27, 12, 0, 0, 0, time.UTC),
	)
	if _, err := store.Upsert(ctx, mutation); err == nil {
		t.Fatal("Upsert() error = nil, want injected projector enqueue failure")
	}

	for table, query := range map[string]string{
		"scope":      "SELECT count(*) FROM ingestion_scopes WHERE scope_id=$1",
		"generation": "SELECT count(*) FROM scope_generations WHERE scope_id=$1",
		"facts":      "SELECT count(*) FROM fact_records WHERE scope_id=$1",
		"work":       "SELECT count(*) FROM fact_work_items WHERE scope_id=$1",
	} {
		var count int
		if err := db.QueryRowContext(ctx, query, vulnerabilitySuppressionScopeID).Scan(&count); err != nil {
			t.Fatalf("count %s rows: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("%s rows after failed enqueue = %d, want 0 (transaction rollback)", table, count)
		}
	}
}

func vulnerabilitySuppressionMutationFixture(
	suppressionID string,
	cveID string,
	authoredAt time.Time,
) VulnerabilitySuppressionMutation {
	return VulnerabilitySuppressionMutation{
		SuppressionID: suppressionID,
		ObservedAt:    authoredAt,
		Payload: map[string]any{
			"suppression_id": suppressionID,
			"source":         "eshu_policy",
			"justification":  "accepted_risk",
			"author":         "shared_token",
			"authored_at":    authoredAt.Format(time.RFC3339),
			"reason":         "compensating control verified",
			"scope":          map[string]any{"cve_id": cveID},
		},
	}
}
