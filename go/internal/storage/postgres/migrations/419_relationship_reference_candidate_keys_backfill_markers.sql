-- 419_relationship_reference_candidate_keys_backfill_markers.sql: ready marker
-- table gating the keyed unconditional-marker cutover for
-- relationship_reference_candidate_keys (issue #12019).
CREATE TABLE IF NOT EXISTS relationship_reference_candidate_keys_backfill_markers (
    marker_name TEXT PRIMARY KEY,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
