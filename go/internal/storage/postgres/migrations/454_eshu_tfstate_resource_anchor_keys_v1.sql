-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12307: immutable token extractor for cross-scope terraform_state_resource
-- ID, name, and correlation-anchor lookups (CrossStackStore.LoadCrossStackEvidence).
-- Emits trimmed non-empty 'v:' attributes.id / attributes.name and 'a:'
-- correlation_anchors value_hash tokens capped at 2,048 bytes so GIN index builds
-- in migration 454 never hit PostgreSQL's 2,712-byte item ceiling. Frozen once
-- shipped.
CREATE OR REPLACE FUNCTION eshu_tfstate_resource_anchor_keys_v1(p_payload jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT array_agg(DISTINCT k)
  FROM (
    SELECT 'v:' || btrim(COALESCE(p_payload->'attributes'->>'id', '')) AS k
    WHERE btrim(COALESCE(p_payload->'attributes'->>'id', '')) <> ''
    UNION ALL
    SELECT 'v:' || btrim(COALESCE(p_payload->'attributes'->>'name', '')) AS k
    WHERE btrim(COALESCE(p_payload->'attributes'->>'name', '')) <> ''
    UNION ALL
    SELECT 'a:' || btrim(e->>'value_hash') AS k
    FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p_payload->'correlation_anchors') = 'array'
           THEN p_payload->'correlation_anchors'
           ELSE '[]'::jsonb
      END
    ) AS e
    WHERE e->>'anchor_kind' IN ('arn', 'id', 'name')
      AND btrim(COALESCE(e->>'value_hash', '')) <> ''
  ) AS s
  WHERE octet_length(k) <= 2048
$$;
