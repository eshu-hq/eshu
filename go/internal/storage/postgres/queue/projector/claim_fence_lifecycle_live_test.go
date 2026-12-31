// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// fenceRow reads one scope's fence value; ok is false when the row is missing.
func fenceRow(t *testing.T, database *sql.DB, scopeID string) (int64, bool) {
	t.Helper()
	var fence int64
	err := database.QueryRow(`SELECT fence FROM projector_scope_claim_fences WHERE scope_id = $1`, scopeID).Scan(&fence)
	if err == sql.ErrNoRows {
		return 0, false
	}
	if err != nil {
		t.Fatalf("read fence row %s: %v", scopeID, err)
	}
	return fence, true
}

// upsertProofScope runs the ingestion upsert for one git scope.
func upsertProofScope(t *testing.T, database *sql.DB, scopeID string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.Exec(upsertIngestionScopeQuery,
		scopeID, "repository", "git", scopeID, nil, "git", scopeID, now, now, "active", nil, "{}",
	); err != nil {
		t.Fatalf("upsert scope %s: %v", scopeID, err)
	}
}

// TestProjectorClaimFenceRowLifecycle proves the trigger keeps one fence row
// per scope across the paths that create and remove scopes (#7115): the
// ingestion upsert creates it, re-upserting an existing scope leaves the fence
// untouched, a direct INSERT (the test and migration path) creates it and the
// scope's enqueued work is claimable, and deleting the scope removes it.
func TestProjectorClaimFenceRowLifecycle(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 2)

	upsertProofScope(t, database, "scope-u")
	if fence, ok := fenceRow(t, database, "scope-u"); !ok || fence != 0 {
		t.Fatalf("fence row after upsert insert = (%d, %v), want (0, true)", fence, ok)
	}
	if _, err := database.Exec(`UPDATE projector_scope_claim_fences SET fence = 7 WHERE scope_id = 'scope-u'`); err != nil {
		t.Fatalf("set fence: %v", err)
	}
	upsertProofScope(t, database, "scope-u")
	if fence, ok := fenceRow(t, database, "scope-u"); !ok || fence != 7 {
		t.Fatalf("fence row after re-upsert = (%d, %v), want (7, true) untouched", fence, ok)
	}

	seedClaimMaintenanceScopes(t, database, "scope-d")
	if _, ok := fenceRow(t, database, "scope-d"); !ok {
		t.Fatal("direct INSERT INTO ingestion_scopes left no fence row")
	}
	if _, err := database.Exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-d', 'scope-d', 'push', now(), now(), 'pending')`); err != nil {
		t.Fatalf("insert generation: %v", err)
	}
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "claimer", time.Minute)
	if err := queue.Enqueue(context.Background(), "scope-d", "gen-d"); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	work, ok, err := queue.Claim(context.Background())
	if err != nil || !ok || work.Generation.GenerationID != "gen-d" {
		t.Fatalf("Claim() = (%q, %v, %v), want the enqueued gen-d", work.Generation.GenerationID, ok, err)
	}
	if fence, _ := fenceRow(t, database, "scope-d"); fence != 1 {
		t.Fatalf("scope-d fence after one claim = %d, want 1", fence)
	}

	if _, err := database.Exec(`DELETE FROM ingestion_scopes WHERE scope_id = 'scope-u'`); err != nil {
		t.Fatalf("delete scope: %v", err)
	}
	if _, ok := fenceRow(t, database, "scope-u"); ok {
		t.Fatal("deleting the scope left its fence row")
	}
}

// TestProjectorClaimSkipsScopeWithoutFenceRow pins what a missing fence row
// does: the scope is unclaimable, never claimed without a fence. The claim
// takes the other scope's work and then returns nothing while scope-m's
// pending row waits, and the missing-fence gauge query counts the scope.
func TestProjectorClaimSkipsScopeWithoutFenceRow(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 2)
	seedClaimMaintenanceScopes(t, database, "scope-m", "scope-o")
	seedClaimMaintenanceWork(t, database, "scope-m", "gen-m", "pending", "pending", 2*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-o", "gen-o", "pending", "pending", time.Hour, nil)
	if _, err := database.Exec(`DELETE FROM projector_scope_claim_fences WHERE scope_id = 'scope-m'`); err != nil {
		t.Fatalf("delete fence row: %v", err)
	}

	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "claimer", time.Minute)
	var claimed []string
	for range 3 {
		work, ok, err := queue.Claim(context.Background())
		if err != nil {
			t.Fatalf("Claim() error = %v", err)
		}
		if ok {
			claimed = append(claimed, work.Generation.GenerationID)
		}
	}
	if len(claimed) != 1 || claimed[0] != "gen-o" {
		t.Fatalf("claims = %v, want only gen-o while scope-m has no fence row", claimed)
	}
	if status, _, _ := workState(t, database, "scope-m", "gen-m"); status != "pending" {
		t.Fatalf("gen-m status = %q, want pending (unclaimable, not claimed)", status)
	}
	observer := observer.NewQueueObserverStore(statusstore.SQLQueryer{DB: database})
	missing, err := observer.ProjectorScopesMissingClaimFence(context.Background())
	if err != nil || missing != 1 {
		t.Fatalf("ProjectorScopesMissingClaimFence() = (%d, %v), want 1", missing, err)
	}
}
