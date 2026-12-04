-- 420_relationship_reference_candidate_keys_v0_idx.sql: partial btree for Pass 1
-- keyset pagination over pre-version-2 (keys_version < 2) rows in
-- relationship_reference_candidate_keys (issue #12019). Built CONCURRENTLY as
-- the sole statement in this file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_v0_idx
    ON relationship_reference_candidate_keys (fact_id)
    WHERE keys_version < 2;
