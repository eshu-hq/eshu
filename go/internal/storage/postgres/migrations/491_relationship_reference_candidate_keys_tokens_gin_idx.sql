-- 491_relationship_reference_candidate_keys_tokens_gin_idx.sql: partial GIN
-- index serving keyed Query B's exact-token overlap predicate
-- (reference_tokens && $1::text[]) over version-3 rows (#12533). Built
-- CONCURRENTLY as the sole statement in this file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_tokens_gin_idx
    ON relationship_reference_candidate_keys
    USING gin (reference_tokens)
    WITH (fastupdate = off)
    WHERE keys_version >= 3;
