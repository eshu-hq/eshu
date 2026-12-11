-- 490_relationship_reference_candidate_keys_pre_v3_idx.sql: partial btree for
-- Pass 1 keyset pagination over pre-version-3 (keys_version < 3) rows in
-- relationship_reference_candidate_keys (#12533). Built CONCURRENTLY as the
-- sole statement in this file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_pre_v3_idx
    ON relationship_reference_candidate_keys (fact_id)
    WHERE keys_version < 3;
