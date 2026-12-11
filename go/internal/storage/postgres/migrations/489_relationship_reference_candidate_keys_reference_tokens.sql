-- 489_relationship_reference_candidate_keys_reference_tokens.sql: add the
-- deduplicated exact-token array column reference_tokens on
-- relationship_reference_candidate_keys for keyed Query B cutover (#12533).
-- Catalog-only metadata ALTER (NOT NULL with constant empty-array default).
ALTER TABLE relationship_reference_candidate_keys
    ADD COLUMN IF NOT EXISTS reference_tokens TEXT[] NOT NULL DEFAULT '{}'::text[];
