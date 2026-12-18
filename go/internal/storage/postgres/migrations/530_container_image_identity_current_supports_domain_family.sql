-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Wave 47B-1): add LIST-partition pruning to the legacy arm of
-- container_image_identity_current_supports. The arm only ever reads
-- fact_kind = 'reducer_container_image_identity', which maps to
-- domain_family = 'reducer_derived' (go/internal/facts/domain_family.go and
-- fact_domain_family()), so the added predicate
-- fact.domain_family = 'reducer_derived' inside the MATERIALIZED CTE prunes
-- the scan from all 8 fact_records leaves to fact_records_reducer_derived
-- alone without changing any output row.
--
-- This is migration 478's view text verbatim plus that one predicate:
-- output columns, types, order, row semantics, and security_invoker = true
-- are unchanged. Migration 524 deferred this predicate because reader roles
-- lacked SELECT (domain_family) on fact_records; eshu-api#876 has since
-- granted that column to incidentread, servicesread, and supplyread, so the
-- SECURITY INVOKER view now resolves for them and still fails closed with
-- SQLSTATE 42501 for any caller without the column grant.
--
-- Lock profile: CREATE OR REPLACE VIEW is catalog-only (brief lock on the
-- view relation, bounded by the migrator's lock_timeout and retry). No heap
-- scan, no rewrite, zero DML (#7961).
CREATE OR REPLACE VIEW container_image_identity_current_supports
WITH (security_invoker = true)
AS
SELECT
    'reducer_container_image_identity:' ||
        encode(sha256(convert_to(
            '{"fact_type":"reducer_container_image_identity","identity":{"digest":' ||
            to_json(support.digest)::TEXT || '}}', 'UTF8'
        )), 'hex') AS identity_id,
    'canonical:container_image_identity:' || support.digest AS canonical_id,
    support.set_id,
    support.digest,
    support.support_id,
    support.image_ref,
    support.repository_id,
    support.outcome,
    support.identity_strength,
    support.source_revision,
    support.source_revision_provenance,
    support.reason,
    support.canonical_writes,
    support.source_repository_ids,
    support.build_provenance_repository_ids,
    support.base_image_for_repository_ids,
    support.workload_ids,
    support.service_ids,
    support.source_layers,
    support.evidence_fact_ids,
    support.missing_evidence,
    state.scope_id,
    state.active_generation_id AS generation_id,
    state.activation_epoch,
    state.published_claim_epoch,
    state.source_system,
    state.collector_kind,
    state.source_confidence,
    state.source_fact_key,
    state.cause,
    state.observed_at,
    state.ingested_at,
    state.fencing_token
FROM container_image_identity_scope_state AS state
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.active_generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = state.scope_id
 AND generation.generation_id = state.active_generation_id
 AND generation.status = 'active'
JOIN container_image_identity_supports AS support
  ON support.set_id = state.active_set_id
UNION ALL
SELECT
    'reducer_container_image_identity:' ||
        encode(sha256(convert_to(
            '{"fact_type":"reducer_container_image_identity","identity":{"digest":' ||
            to_json(fact.payload->>'digest')::TEXT || '}}', 'UTF8'
        )), 'hex') AS identity_id,
    'canonical:container_image_identity:' || (fact.payload->>'digest') AS canonical_id,
    NULL::BYTEA AS set_id,
    fact.payload->>'digest' AS digest,
    sha256(convert_to(fact.fact_id, 'UTF8')) AS support_id,
    COALESCE(fact.payload->>'image_ref', '') AS image_ref,
    COALESCE(fact.payload->>'repository_id', '') AS repository_id,
    COALESCE(fact.payload->>'outcome', '') AS outcome,
    COALESCE(fact.payload->>'identity_strength', '') AS identity_strength,
    COALESCE(fact.payload->>'source_revision', '') AS source_revision,
    COALESCE(fact.payload->>'source_revision_provenance', '') AS source_revision_provenance,
    COALESCE(fact.payload->>'reason', '') AS reason,
    GREATEST(COALESCE((fact.payload->>'canonical_writes')::INTEGER, 0), 0) AS canonical_writes,
    CASE WHEN jsonb_typeof(fact.payload->'source_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'source_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'build_provenance_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'build_provenance_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'base_image_for_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'base_image_for_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'workload_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'workload_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'service_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'service_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'source_layers') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'source_layers')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'evidence_fact_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'evidence_fact_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'missing_evidence') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'missing_evidence')) ELSE '{}'::TEXT[] END,
    state.scope_id,
    state.active_generation_id AS generation_id,
    state.activation_epoch,
    state.published_claim_epoch,
    fact.source_system,
    fact.collector_kind,
    fact.source_confidence,
    fact.source_fact_key,
    COALESCE(fact.payload->>'cause', '') AS cause,
    fact.observed_at,
    fact.ingested_at,
    fact.fencing_token
FROM (
    WITH legacy_facts AS MATERIALIZED (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.source_system,
            fact.collector_kind,
            fact.source_confidence,
            fact.source_fact_key,
            fact.observed_at,
            fact.ingested_at,
            fact.fencing_token,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.domain_family = 'reducer_derived'
          AND fact.fact_kind = 'reducer_container_image_identity'
          AND NOT fact.is_tombstone
          AND COALESCE(fact.payload->>'digest', '') <> ''
    )
    SELECT * FROM legacy_facts
) AS fact
JOIN container_image_identity_scope_state AS state
  ON state.scope_id = fact.scope_id
 AND state.active_generation_id = fact.generation_id
 AND state.active_set_id IS NULL
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.active_generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = state.scope_id
 AND generation.generation_id = state.active_generation_id
 AND generation.status = 'active';
