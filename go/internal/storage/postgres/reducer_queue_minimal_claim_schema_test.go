// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// reducerClaimCapabilityColumnsSchemaSQL keeps minimal Claim/ClaimBatch test
// schemas aligned with the post-base fact_work_items columns referenced by
// production SQL. These harnesses intentionally omit fact_records, so
// applying the complete container-image migrations would add unrelated schema
// dependencies.
//
// The tracked set is derived, not listed:
// TestReducerClaimCapabilityColumnsSchemaTracksClaimSQL extracts every
// fact_work_items column the production claim/ack constants reference and
// requires this statement to define each one the base fact_work_items
// migration does not. The reopened_at and last_requeue_reason columns below
// duplicate their companion migrations (reducer_work_item_reopened_at and
// fact_work_items_last_requeue_reason), which harnesses also apply; keeping
// them declared here lets the derived assertion read against this one
// statement instead of re-encoding each harness's composition.
const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        provenance_edge_identity_upgrade_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        cross_scope_replay_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        reopened_at
        TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS
        last_requeue_reason
        TEXT NULL,
    ADD COLUMN IF NOT EXISTS
        replay_attempt_baseline
        BIGINT NOT NULL DEFAULT 0
`
