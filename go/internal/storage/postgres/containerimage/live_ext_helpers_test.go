// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openDisposablePublicBootstrapCloneDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	flavour string,
	timeout time.Duration,
	apply func(context.Context, *sql.DB) error,
) (context.Context, *sql.DB) {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set the family disposable opt-in to 1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, timeout, flavour, apply)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, cleanup, err := postgresproof.CloneBootstrapTemplate(ctx, dsn, optIn, template)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	t.Cleanup(cleanup)
	return ctx, db
}

func openContainerImageIdentityAckCapabilityProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	return postgresproof.OpenIsolatedSchema(t, dsn, "eshu_5854_ack_attempt_fence", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
}

func seedContainerImageIdentityAckScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID); err != nil {
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
}

func seedContainerImageIdentityAckWorkItem(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	scopeID string,
	generationID string,
	leaseOwner string,
	claimUntil time.Time,
	updatedAt time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain,
    conflict_domain, conflict_key, status, attempt_count,
    lease_owner, claim_until, payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', 'container_image_identity',
    'intent', $1, 'claimed', 1,
    $4, $5,
    jsonb_build_object(
        'entity_key', $1::text,
        'reason', 'synthetic mixed-version ACK proof',
        'fact_id', $1::text,
        'source_system', 'git'
    ),
    $6, $6
)
`, workItemID, scopeID, generationID, leaseOwner, claimUntil, updatedAt); err != nil {
		t.Fatalf("seed ACK attempt fence work item %s: %v", workItemID, err)
	}
	var claimEpochExists bool
	if err := db.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM pg_attribute
    WHERE attrelid = 'fact_work_items'::regclass
      AND attname = 'container_image_identity_claim_epoch'
      AND NOT attisdropped
)
`).Scan(&claimEpochExists); err != nil {
		t.Fatalf("inspect ACK claim epoch column %s: %v", workItemID, err)
	}
	if claimEpochExists {
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET container_image_identity_claim_epoch = 1
WHERE work_item_id = $1
`, workItemID); err != nil {
			t.Fatalf("seed ACK claim epoch %s: %v", workItemID, err)
		}
	}
}

func stampContainerImageIdentityAckClaim(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
) (claimedAt time.Time, claimEpoch int64) {
	t.Helper()
	claimedAt = time.Now().UTC().Truncate(time.Microsecond)
	if err := db.QueryRowContext(ctx, `
UPDATE fact_work_items
SET last_attempt_at = $1,
    claim_until = clock_timestamp() + INTERVAL '1 minute',
    container_image_identity_claim_epoch = container_image_identity_claim_epoch + 1
WHERE work_item_id = $2
RETURNING container_image_identity_claim_epoch
`, claimedAt, workItemID).Scan(&claimEpoch); err != nil {
		t.Fatalf("stamp ACK attempt fence claim %s: %v", workItemID, err)
	}
	return claimedAt, claimEpoch
}

func insertContainerImageIdentityCutoverMarker(
	t *testing.T,
	ctx context.Context,
	db interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	},
	scopeID string,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_cutovers (
    scope_id,
    generation_id,
    activated_by_work_item_id,
    activated_by_claim_epoch
)
SELECT
    $1,
    $2,
    work_item_id,
    container_image_identity_claim_epoch
FROM fact_work_items
WHERE scope_id = $1
  AND generation_id = $2
  AND stage = 'reducer'
  AND domain = 'container_image_identity'
ON CONFLICT (scope_id, generation_id) DO NOTHING
`, scopeID, generationID); err != nil {
		t.Fatalf("insert ACK attempt fence cutover marker: %v", err)
	}
}

func testReducerTruthContract(canonicalKind string) truth.Contract {
	return truth.Contract{
		CanonicalKind: canonicalKind,
		SourceLayers: []truth.Layer{
			truth.LayerSourceDeclaration,
		},
	}
}

func seedClaimMaintenanceWork(
	t *testing.T,
	database *sql.DB,
	scopeID, generationID, generationStatus, workStatus string,
	age time.Duration,
	claimUntil *time.Duration,
) {
	t.Helper()
	at := time.Now().UTC().Add(-age)
	if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'push', $3, $3, $4)
`, generationID, scopeID, at, generationStatus); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
	var until any
	owner := any(nil)
	if claimUntil != nil {
		until = time.Now().UTC().Add(*claimUntil)
		owner = "other-worker"
	}
	if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7,
          '{}'::jsonb, $7, $7, $7)
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, workStatus, owner, until, at); err != nil {
		t.Fatalf("insert work %s: %v", generationID, err)
	}
}

func workState(t *testing.T, database *sql.DB, scopeID, generationID string) (string, string, string) {
	t.Helper()
	var status string
	var failureClass, owner sql.NullString
	if err := database.QueryRow(`
SELECT status, failure_class, lease_owner FROM fact_work_items WHERE work_item_id = $1
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID)).Scan(&status, &failureClass, &owner); err != nil {
		t.Fatalf("read work %s: %v", generationID, err)
	}
	return status, failureClass.String, owner.String
}

func generationState(t *testing.T, database *sql.DB, generationID string) string {
	t.Helper()
	var status string
	if err := database.QueryRow(`SELECT status FROM scope_generations WHERE generation_id = $1`,
		generationID).Scan(&status); err != nil {
		t.Fatalf("read generation %s: %v", generationID, err)
	}
	return status
}
