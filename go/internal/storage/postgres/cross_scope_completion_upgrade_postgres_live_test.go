// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestCrossScopeCompletionQuietUpgradeSeedsCanonicalReplayOnceLive(t *testing.T) {
	db := openContainerImageIdentityAckDMLProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Now().UTC()
	const (
		scopeID    = "repository:5740-quiet-upgrade"
		generation = "generation:5740-quiet-upgrade"
		identityID = "reducer_5740_upgrade_identity"
		cicdID     = "reducer_5740_upgrade_cicd"
		owner      = "upgrade-old-reducer"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generation)
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1
`, scopeID, generation); err != nil {
		t.Fatalf("activate quiet-upgrade scope: %v", err)
	}
	insertCrossScopeCompletionBaseConsumer(
		t, ctx, db, identityID, scopeID, generation,
		reducer.DomainContainerImageIdentity, now,
	)
	insertCrossScopeCompletionRunningProducer(
		t, ctx, db, cicdID, scopeID, generation,
		reducer.DomainCICDRunCorrelation, owner, now,
	)
	if _, err := db.ExecContext(ctx, `
DELETE FROM cross_scope_completion_upgrade_markers
WHERE marker_name = 'cross_scope_completion_upgrade_095'
`); err != nil {
		t.Fatalf("reset isolated upgrade marker: %v", err)
	}
	if _, err := db.ExecContext(ctx, crossScopeCompletionUpgrade095SQL); err != nil {
		t.Fatalf("apply quiet-upgrade seed: %v", err)
	}
	assertCrossScopeConsumerState(t, ctx, db, identityID, "pending", false)
	assertCrossScopeConsumerState(t, ctx, db, cicdID, "running", true)

	if _, err := db.ExecContext(ctx, crossScopeCompletionUpgrade095SQL); err != nil {
		t.Fatalf("reapply quiet-upgrade seed: %v", err)
	}
	assertCrossScopeConsumerState(t, ctx, db, identityID, "pending", false)
	assertCrossScopeConsumerState(t, ctx, db, cicdID, "running", true)

	legacyAckCICD(t, ctx, db, cicdID, owner)
	assertCrossScopeConsumerState(t, ctx, db, cicdID, "pending", false)
	assertCrossScopeCompletionEventCount(t, ctx, db, reducer.DomainCICDRunCorrelation, 0)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'running', lease_owner = $2, claim_until = clock_timestamp() + INTERVAL '1 minute'
WHERE work_item_id = $1 AND status = 'pending'
`, cicdID, owner); err != nil {
		t.Fatalf("claim clean CI/CD upgrade replay: %v", err)
	}
	legacyAckCICD(t, ctx, db, cicdID, owner)
	assertCrossScopeConsumerState(t, ctx, db, cicdID, "succeeded", false)
	assertCrossScopeCompletionEventCount(t, ctx, db, reducer.DomainCICDRunCorrelation, 1)
}

func TestCrossScopeCompletionLegacyRetryAndFailClearDirtyReplayLive(t *testing.T) {
	db := openContainerImageIdentityAckDMLProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Now().UTC()
	const (
		scopeID    = "repository:5740-legacy-terminal"
		generation = "generation:5740-legacy-terminal"
		owner      = "legacy-terminal-owner"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generation)
	for _, item := range []struct {
		id         string
		status     string
		wantReplay bool
	}{
		{id: "reducer_5740_legacy_retry", status: "retrying", wantReplay: false},
		// Migration 543 (#11159) preserves cross_scope_replay_required on
		// dead_letter so flagged unsafe dead letters retain their owed rerun
		// until force-replayed, while retrying continues to clear the flag.
		{id: "reducer_5740_legacy_deadletter", status: "dead_letter", wantReplay: true},
	} {
		insertCrossScopeCompletionRunningProducer(
			t, ctx, db, item.id, scopeID, generation,
			reducer.DomainSupplyChainImpact, owner, now,
		)
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items SET cross_scope_replay_required = TRUE WHERE work_item_id = $1
`, item.id); err != nil {
			t.Fatalf("dirty legacy %s: %v", item.status, err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = $2, lease_owner = NULL, claim_until = NULL, updated_at = clock_timestamp()
WHERE work_item_id = $1 AND status = 'running'
`, item.id, item.status); err != nil {
			t.Fatalf("legacy %s mutation: %v", item.status, err)
		}
		assertCrossScopeConsumerState(t, ctx, db, item.id, item.status, item.wantReplay)
	}
}

func legacyAckCICD(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	owner string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL,
    visible_at = NULL, updated_at = clock_timestamp(),
    failure_class = NULL, failure_message = NULL, failure_details = NULL
WHERE work_item_id = $1
  AND stage = 'reducer'
  AND domain = 'ci_cd_run_correlation'
  AND lease_owner = $2
  AND status IN ('claimed', 'running')
`, workItemID, owner); err != nil {
		t.Fatalf("legacy CI/CD ACK: %v", err)
	}
}

// crossScopeCompletionUpgrade095SQL is the frozen pre-squash 095
// quiet-upgrade seed, replayed verbatim below (Wave 2A folded 095 into
// 001_baseline.sql as marker rows only; the baseline does not re-execute
// its one-time replay backfill). The marker insert and the consumer
// reopen share one statement, so reapplying after a successful seed is
// a no-op.
const crossScopeCompletionUpgrade095SQL = `
WITH upgrade_marker AS MATERIALIZED (
    INSERT INTO cross_scope_completion_upgrade_markers (marker_name, applied_at)
    VALUES ('cross_scope_completion_upgrade_095', clock_timestamp())
    ON CONFLICT (marker_name) DO NOTHING
    RETURNING marker_name
)
UPDATE fact_work_items AS source
SET status = CASE
        WHEN source.status = 'succeeded' THEN 'pending'
        ELSE source.status
    END,
    attempt_count = CASE
        WHEN source.status = 'succeeded' THEN 0
        ELSE source.attempt_count
    END,
    container_image_identity_v2_authorized_status = CASE
        WHEN source.status = 'succeeded' AND source.container_image_identity_v2_required
            THEN 'pending'
        ELSE source.container_image_identity_v2_authorized_status
    END,
    container_image_identity_v3_authorized_status = CASE
        WHEN source.status = 'succeeded' AND source.container_image_identity_v3_required
            THEN 'pending'
        ELSE source.container_image_identity_v3_authorized_status
    END,
    lease_owner = CASE WHEN source.status = 'succeeded' THEN NULL ELSE source.lease_owner END,
    claim_until = CASE WHEN source.status = 'succeeded' THEN NULL ELSE source.claim_until END,
    visible_at = CASE
        WHEN source.status = 'succeeded' THEN clock_timestamp()
        ELSE source.visible_at
    END,
    next_attempt_at = CASE
        WHEN source.status = 'succeeded' THEN NULL
        ELSE source.next_attempt_at
    END,
    updated_at = CASE
        WHEN source.status = 'succeeded' THEN clock_timestamp()
        ELSE source.updated_at
    END,
    reopened_at = CASE
        WHEN source.status = 'succeeded' THEN clock_timestamp()
        ELSE source.reopened_at
    END,
    cross_scope_replay_required = source.status IN ('claimed', 'running'),
    failure_class = CASE WHEN source.status = 'succeeded' THEN NULL ELSE source.failure_class END,
    failure_message = CASE WHEN source.status = 'succeeded' THEN NULL ELSE source.failure_message END,
    failure_details = CASE WHEN source.status = 'succeeded' THEN NULL ELSE source.failure_details END
FROM ingestion_scopes AS scope,
     scope_generations AS generation,
     upgrade_marker
WHERE scope.scope_id = source.scope_id
  AND scope.active_generation_id = source.generation_id
  AND generation.scope_id = source.scope_id
  AND generation.generation_id = source.generation_id
  AND generation.status = 'active'
  AND source.stage = 'reducer'
  AND source.domain IN ('container_image_identity', 'ci_cd_run_correlation')
  AND source.status IN ('succeeded', 'claimed', 'running');
`
