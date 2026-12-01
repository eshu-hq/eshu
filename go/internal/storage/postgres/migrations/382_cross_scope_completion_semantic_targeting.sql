-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Migration 382 (#11920): semantic no-op suppression on container_image_identity
-- and targeted cross-scope completion fanout for supply_chain_impact.
-- Every statement is a metadata-only ADD COLUMN with constant default (zero
-- table rewrite on PostgreSQL 18) and fail-open defaults so pre-existing rows
-- remain conservatively eligible until rewritten by a new pass.

ALTER TABLE container_image_identity_scope_state
    ADD COLUMN IF NOT EXISTS last_semantic_hash BYTEA NULL;

ALTER TABLE cross_scope_completion_events
    ADD COLUMN IF NOT EXISTS changed_digests TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS changed_image_refs TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS changed_repository_ids TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS changed_keys_unbounded BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS targeting_merge_epoch BIGINT NOT NULL DEFAULT 0;

ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS cross_scope_interest_unbounded BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS cross_scope_producer_relevant BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS interested_digests TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS interested_image_refs TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS interested_repository_ids TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS cross_scope_interest_ack_epoch BIGINT NOT NULL DEFAULT 0;

-- Converge 093's fallback trigger function so any fallback coalescing onto a
-- bounded pending/retrying completion event fails open to unbounded rather
-- than hiding an older producer's changed keys behind bounded keys.
CREATE OR REPLACE FUNCTION enqueue_cross_scope_completion_event()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    emitted_at TIMESTAMPTZ := clock_timestamp();
BEGIN
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at
    )
    VALUES (
        NEW.domain, 1, 'pending',
        emitted_at + INTERVAL '250 milliseconds', emitted_at, emitted_at
    )
    ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
        producer_item_count =
            cross_scope_completion_events.producer_item_count +
            EXCLUDED.producer_item_count,
        visible_at = CASE
            WHEN cross_scope_completion_events.status = 'retrying'
                THEN cross_scope_completion_events.visible_at
            ELSE LEAST(
                cross_scope_completion_events.created_at + INTERVAL '2 seconds',
                EXCLUDED.visible_at
            )
        END,
        changed_keys_unbounded = TRUE,
        changed_digests = '{}'::text[],
        changed_image_refs = '{}'::text[],
        changed_repository_ids = '{}'::text[],
        updated_at = EXCLUDED.updated_at;
    RETURN NEW;
END;
$$;

-- Rolling-upgrade safety: pre-#11920 pods coalesce onto pending/retrying
-- completion events without bumping targeting_merge_epoch. Fail open to
-- unbounded whenever producer_item_count grows without an epoch advance.
CREATE OR REPLACE FUNCTION enforce_cross_scope_completion_unbounded_on_legacy_merge()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.changed_keys_unbounded := TRUE;
    NEW.changed_digests := '{}'::text[];
    NEW.changed_image_refs := '{}'::text[];
    NEW.changed_repository_ids := '{}'::text[];
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS cross_scope_completion_events_enforce_unbounded_on_legacy_merge
    ON cross_scope_completion_events;
CREATE TRIGGER cross_scope_completion_events_enforce_unbounded_on_legacy_merge
BEFORE UPDATE ON cross_scope_completion_events
FOR EACH ROW
WHEN (
    NEW.producer_item_count > OLD.producer_item_count
    AND NEW.targeting_merge_epoch = OLD.targeting_merge_epoch
)
EXECUTE FUNCTION enforce_cross_scope_completion_unbounded_on_legacy_merge();

-- Rolling-upgrade safety: pre-#11920 pods ACK supply_chain_impact rows without
-- bumping cross_scope_interest_ack_epoch. Fail open to unbounded so stale
-- bounded keys from an earlier pass never mask newly relevant evidence.
-- Named alphabetically before fact_work_items_enforce_cross_scope_required_replay
-- so it sees NEW.status = 'succeeded' before any replay-required reset.
CREATE OR REPLACE FUNCTION enforce_cross_scope_interest_unbounded_on_legacy_ack()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.cross_scope_interest_unbounded := TRUE;
    NEW.cross_scope_producer_relevant := TRUE;
    NEW.interested_digests := '{}'::text[];
    NEW.interested_image_refs := '{}'::text[];
    NEW.interested_repository_ids := '{}'::text[];
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS fact_work_items_enforce_cross_scope_interest_unbounded
    ON fact_work_items;
CREATE TRIGGER fact_work_items_enforce_cross_scope_interest_unbounded
BEFORE UPDATE ON fact_work_items
FOR EACH ROW
WHEN (
    NEW.stage = 'reducer'
    AND NEW.domain = 'supply_chain_impact'
    AND OLD.status IN ('claimed', 'running')
    AND NEW.status = 'succeeded'
    AND NEW.cross_scope_interest_ack_epoch = OLD.cross_scope_interest_ack_epoch
)
EXECUTE FUNCTION enforce_cross_scope_interest_unbounded_on_legacy_ack();
