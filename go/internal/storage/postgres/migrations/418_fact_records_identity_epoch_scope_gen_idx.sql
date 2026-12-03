-- 418_fact_records_identity_epoch_scope_gen_idx.sql
--
-- #12031: covering partial index on fact_records (scope_id, generation_id, observed_at)
-- for the container-image-identity epoch probe (probeIdentityEpochQuery and the
-- container_image_identity reopen gate's current_epoch CTE).
--
-- Migration 105's fact_records_identity_epoch_idx_v2 is keyed on
-- (observed_at, fact_id) to serve keyset-paginated full loads
-- (listActiveContainerImageIdentityFactsQuery) without sorting, and stays intact.
-- Because that index does not lead with (scope_id, generation_id), the epoch
-- probe had to scan every historical superseded identity row and heap-fetch each
-- row to filter active (scope_id, generation_id) pairs. Leading with
-- (scope_id, generation_id, observed_at) lets the active-generation JOIN descend
-- directly into each active (scope_id, generation_id) pair via Index Only Scan
-- with zero heap fetches and zero superseded rows scanned.
--
-- The partial-index predicate matches migration 105 and Go's
-- identityFactFilterSQL verbatim (drift-locked by
-- TestIdentityEpochIndexPredicateMatchesIdentityFactFilter).
-- Built CONCURRENTLY as the sole statement in this file so ingest writes to
-- fact_records are never blocked.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_identity_epoch_scope_gen_idx
    ON fact_records (scope_id, generation_id, observed_at)
    WHERE (
        (
            fact_kind IN ('oci_registry.image_tag_observation', 'oci_registry.image_manifest', 'oci_registry.image_index')
            AND source_system = 'oci_registry'
        )
        OR (
            fact_kind = 'aws_image_reference'
            AND source_system = 'aws'
        )
        OR (
            fact_kind = 'azure_image_reference'
            AND source_system = 'azure'
        )
        OR (
            fact_kind = 'gcp_image_reference'
            AND source_system = 'gcp'
        )
        OR (
            fact_kind = 'aws_relationship'
            AND source_system = 'aws'
            AND payload->>'target_type' = 'container_image'
        )
        OR (
            fact_kind = 'content_entity'
            AND source_system = 'git'
            AND (
                payload->'entity_metadata' ? 'container_images'
                OR payload->'metadata' ? 'container_images'
            )
        )
        OR (
            fact_kind = 'file'
            AND source_system = 'git'
            AND payload->'parsed_file_data' ? 'dockerfile_stages'
        )
    )
    AND is_tombstone = FALSE;
