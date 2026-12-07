-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12221: immutable token extractor for cross-scope aws_resource target
-- lookups (RelationshipTargetStore.LoadSiblingTargets). Emits trimmed non-empty
-- arn, resource_id, and correlation_anchors elements capped at 2,048 bytes so
-- GIN index builds in migration 444 never hit PostgreSQL's 2,712-byte item
-- ceiling. Frozen once shipped.
CREATE OR REPLACE FUNCTION eshu_aws_resource_target_keys_v1(p_payload jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT array_agg(DISTINCT k)
  FROM (
    SELECT btrim(COALESCE(p_payload->>'arn', '')) AS k
    UNION ALL
    SELECT btrim(COALESCE(p_payload->>'resource_id', '')) AS k
    UNION ALL
    SELECT btrim(e) AS k
    FROM jsonb_array_elements_text(
      CASE WHEN jsonb_typeof(p_payload->'correlation_anchors') = 'array'
           THEN p_payload->'correlation_anchors'
           ELSE '[]'::jsonb
      END
    ) AS e
  ) AS s
  WHERE k <> '' AND octet_length(k) <= 2048
$$;
