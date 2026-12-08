// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

const awsCanonicalNodesCommittedPhasePredicate = `EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'aws_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )`

const gcpCanonicalNodesCommittedPhasePredicate = `EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'gcp_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )`

const loadOriginCandidateWatermarkSQL = `
SELECT
    COUNT(*)::text || '|' ||
    COALESCE(
        STRING_AGG(
            s.scope_id || '=' || s.active_generation_id || '@' ||
            TO_CHAR(phase.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') || '/' ||
            TO_CHAR(phase.committed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
            ','
            ORDER BY s.scope_id ASC, s.active_generation_id ASC
        ),
        ''
    ) AS watermark
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN graph_projection_phase_state phase
    ON phase.scope_id = s.scope_id
   AND phase.acceptance_unit_id = (
       CASE
           WHEN s.source_system = 'aws' THEN 'aws_resource_materialization:' || s.scope_id
           ELSE 'gcp_resource_materialization:' || s.scope_id
       END
   )
   AND phase.source_run_id = s.active_generation_id
   AND phase.generation_id = s.active_generation_id
   AND phase.keyspace = 'cloud_resource_uid'
   AND phase.phase = 'canonical_nodes_committed'
WHERE s.status = 'active'
  AND s.source_system IN ('aws', 'gcp')`

const loadOriginEndpointCandidatesSQL = `
SELECT fact_id, scope_id, generation_id, fact_kind, payload, observed_at
FROM (
    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = ANY($1::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'gcp_cloud_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'gcp'
      AND COALESCE(fr.payload->>'asset_type', '') = ANY($2::text[])
      AND ` + gcpCanonicalNodesCommittedPhasePredicate + `
) AS active_endpoints
ORDER BY observed_at ASC, fact_id ASC
LIMIT $3`

const loadMatchedOriginListenersAndSGSQL = `
SELECT fact_id, scope_id, generation_id, fact_kind, payload, observed_at
FROM (
    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = 'aws_elbv2_listener'
      AND COALESCE(
          NULLIF(fr.payload->'attributes'->>'load_balancer_arn', ''),
          NULLIF(fr.payload->'attributes'->'attributes'->>'load_balancer_arn', ''),
          NULLIF(fr.payload->>'load_balancer_arn', ''),
          ''
      ) = ANY($1::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_security_group_rule'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND LOWER(COALESCE(fr.payload->>'direction', '')) = 'ingress'
      AND COALESCE(fr.payload->>'group_id', '') = ANY($2::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = 'aws_ec2_security_group_rule'
      AND LOWER(COALESCE(fr.payload->'attributes'->>'is_egress', '')) <> 'true'
      AND LOWER(COALESCE(fr.payload->'attributes'->'attributes'->>'is_egress', '')) <> 'true'
      AND COALESCE(
          NULLIF(fr.payload->'attributes'->>'group_id', ''),
          NULLIF(fr.payload->'attributes'->'attributes'->>'group_id', ''),
          ''
      ) = ANY($2::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `
) AS attached_origin_rules
ORDER BY observed_at ASC, fact_id ASC
LIMIT $3`

const loadMatchedALBListenerRulesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'aws_resource'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'aws'
  AND COALESCE(fr.payload->>'resource_type', '') = 'aws_elbv2_rule'
  AND COALESCE(
      NULLIF(fr.payload->'attributes'->>'listener_arn', ''),
      NULLIF(fr.payload->'attributes'->'attributes'->>'listener_arn', ''),
      NULLIF(fr.payload->>'listener_arn', ''),
      ''
  ) = ANY($1::text[])
  AND ` + awsCanonicalNodesCommittedPhasePredicate + `
ORDER BY fr.observed_at ASC, fr.fact_id ASC
LIMIT $2`
