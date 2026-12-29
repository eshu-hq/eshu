// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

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

func seedContainerImageIdentityAckGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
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

// stampContainerImageIdentityAckClaim stamps a hand-seeded producer row the way
// a real queue claim would (#7691, same family as #7494): last_attempt_at plus
// a DB-clock-relative lease. The ack fence compares last_attempt_at against
// the intent's ClaimedAt and requires a live claim_until, so a seeded row
// without the stamp is legitimately rejected. The stamp explicitly advances
// the identity claim epoch: the migration 088 trigger auto-advances only
// pre-cutover rows and rejects a stamp that leaves the epoch unchanged once
// the v2 cutover marker exists. The returned epoch is the post-stamp value the
// ack intent must carry. For other domains the trigger does not fire and the
// bumped epoch column is unread by the ack fence.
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

func containerImageIdentityAckLegacyFactInsertSQL(suffix string) string {
	return fmt.Sprintf(`
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    collector_kind, source_system, source_fact_key, observed_at, ingested_at,
    payload
) VALUES (
    'reducer_container_image_identity:5854-legacy:%s',
    $1, $2, 'reducer_container_image_identity',
    fact_domain_family('reducer_container_image_identity'),
    'reducer_container_image_identity:5854-legacy:%s',
    'reducer', 'git',
    'reducer_container_image_identity:5854-legacy:%s',
    clock_timestamp(), clock_timestamp(),
    '{"image_ref":"registry.example.com/team/api:prod","outcome":"tag_resolved"}'
)
`, suffix, suffix, suffix)
}

func assertContainerImageIdentityAckWorkItemState(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	wantStatus string,
	wantLeaseOwner string,
) {
	t.Helper()
	var (
		status     string
		leaseOwner sql.NullString
	)
	if err := db.QueryRowContext(ctx, `
SELECT status, lease_owner
FROM fact_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&status, &leaseOwner); err != nil {
		t.Fatalf("read ACK attempt fence work item %s: %v", workItemID, err)
	}
	if status != wantStatus || leaseOwner.String != wantLeaseOwner {
		t.Fatalf(
			"ACK attempt fence work item %s = status %s owner %q, want %s/%q",
			workItemID,
			status,
			leaseOwner.String,
			wantStatus,
			wantLeaseOwner,
		)
	}
}

// containerImageIdentityRowQueryer abstracts the row-state reads the fence
// assertions need over pools, connections, and transactions.

// assertContainerImageIdentityLegacyAckFenced pins the post-096 legacy-ACK
// contract: a legacy ACK (claimed/running to a terminal status without
// clearing provenance_edge_identity_upgrade_required) succeeds and the 096
// enforcement trigger fences the row back to pending with attempt 0, a
// cleared lease, and v2/v3 authorized statuses reset to pending where the
// version is required (empty otherwise, e.g. pre-marker rows). The claim
// epoch is untouched by the fence, so the caller passes the expected value.

// assertContainerImageIdentityWorkItemFenced pins the fenced row shape
// without checking the statement result, for multi-row legacy ACKs where the
// caller asserts the total rows affected separately.

func assertContainerImageIdentityAckFactCount(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	identityFormat string,
	want int,
) {
	t.Helper()
	var got int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = 'reducer_container_image_identity'
  AND COALESCE(payload->>'identity_format', '') = $3
`, scopeID, generationID, identityFormat).Scan(&got); err != nil {
		t.Fatalf("count ACK attempt fence fact rows: %v", err)
	}
	if got != want {
		t.Fatalf(
			"ACK attempt fence fact rows for %s/%s format %q = %d, want %d",
			scopeID,
			generationID,
			identityFormat,
			got,
			want,
		)
	}
}
