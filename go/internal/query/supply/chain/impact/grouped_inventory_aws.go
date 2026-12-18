// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// groupedInventoryAWSImageReferenceEnvLeg emits digest-anchored environment
// map rows from active ECS aws_image_reference facts (#12341): the
// reducer-admitted ECS running-task deployment evidence the
// container-image-identity resolver already joins by digest. A finding whose
// subject_digest equals the reference manifest or image digest buckets by the
// deploying boundary account id.
//
// Anchor shape: aws_image_reference payloads carry no repository anchor
// (account/region/repository/digests only), so the repository decoder would
// fall back to the AWS ingestion scope string, which never matches a finding
// repository. The leg is therefore digest-anchored with an empty repository_id —
// the same shape as the Kubernetes namespace leg — and joins through
// grouped_digest_matches.
//
// Bucket value: the boundary account_id is the deployment environment
// boundary in AWS practice (account-per-environment); the region varies
// within one environment and one digest is routinely replicated across
// regions, so bucketing by region would fan one finding out across
// per-region buckets. registry_id is the image's owning registry, not where
// it runs — a cross-account ECR pull still deploys in the boundary account —
// so the leg buckets by account_id, never registry_id.
//
// Deployment evidence only: the leg matches service_kind = 'ecs' (ECS
// running-task observations). ECR scanner image references (service_kind =
// 'ecr') are registry inventory — images merely pushed to an account — not
// proof anything runs there, so they never attribute or bucket.
//
// Admission: aws_image_reference is collector deployment evidence, not a
// reducer correlation fact, so the correlation outcome guard
// (groupedInventoryAcceptedCorrelationSQL) does not apply — the payload has
// no outcome field. Tombstoned facts and facts outside the active generation
// never emit, exactly like the sibling legs.
//
// Grants: only the scope-id grant ($19) can admit a digest row (there is no
// repository to admit), mirroring the correlation side of the Kubernetes
// leg. Under a scoped grant, unadmitted rows emit granted = FALSE so
// grouped_hidden marks partly visible buckets partial.
//
// Filter parity: the grouped bucket holds exactly the findings the
// environment=X filter returns — supplyChainAWSFilterEnvironmentMatchesCTESQL
// carries the same account match (service_kind = 'ecs', active generation,
// scope-id grant) into runtime_filter_digests, so bucket==filter parity holds
// for account buckets and the unattributed bucket keeps its exact meaning
// (no current deploy evidence on any leg).
var groupedInventoryAWSImageReferenceEnvLeg = `
  SELECT ''::text AS repository_id,
         aws_digest.digest AS subject_digest,
         BTRIM(ref_fact.payload->>'account_id') AS dim_id,
         COALESCE(
           (
             COALESCE(cardinality($18::text[]), 0) = 0
             AND COALESCE(cardinality($19::text[]), 0) = 0
           )
           OR ref_fact.scope_id = ANY($19::text[]),
           FALSE
         ) AS granted
  FROM fact_records AS ref_fact
  JOIN ingestion_scopes AS ref_scope
    ON ref_scope.scope_id = ref_fact.scope_id
   AND ref_scope.active_generation_id = ref_fact.generation_id
  JOIN scope_generations AS ref_generation
    ON ref_generation.scope_id = ref_fact.scope_id
   AND ref_generation.generation_id = ref_fact.generation_id
  CROSS JOIN LATERAL UNNEST(ARRAY[
    NULLIF(BTRIM(ref_fact.payload->>'manifest_digest'), ''),
    NULLIF(BTRIM(ref_fact.payload->>'image_digest'), '')
  ]) AS aws_digest(digest)
  WHERE ref_fact.fact_kind = 'aws_image_reference'
    AND ref_fact.domain_family = 'cloud_infra'
    AND ref_fact.is_tombstone = FALSE
    AND ref_generation.status = 'active'
    AND ref_fact.payload->>'service_kind' = 'ecs'
    AND jsonb_typeof(ref_fact.payload->'account_id') = 'string'
    AND BTRIM(ref_fact.payload->>'account_id') <> ''
    AND aws_digest.digest IS NOT NULL`

// supplyChainAWSFilterEnvironmentMatchesCTESQL renders the
// runtime_aws_environment_matches CTE body for runtime_filter_sql.go using
// %[3]s (environment), %[4]s (allowed repos), and %[5]s (allowed scopes)
// format verbs so runtime_filter_sql.go stays under the 500-line file cap.
// It emits the subject digests of active, non-tombstoned ECS
// aws_image_reference facts whose deployment account equals the requested
// environment, so runtime_filter_digests resolves account buckets exactly
// like groupedInventoryAWSImageReferenceEnvLeg buckets them. The account
// comparison trims both sides, mirroring the leg's BTRIM bucket; unlike the
// Kubernetes arm there is no canonical-token gate (an account id is never a
// canonical namespace token). ECR registry-inventory facts (service_kind =
// 'ecr') never match, exactly like the grouped leg. Digest rows carry no
// repository, so only the scope-id grant admits them, mirroring the
// correlation side of the Kubernetes leg.
var supplyChainAWSFilterEnvironmentMatchesCTESQL = `
runtime_aws_environment_matches AS MATERIALIZED (
  SELECT DISTINCT digest.subject_digest
  FROM fact_records AS aws_fact
  JOIN ingestion_scopes AS aws_scope
    ON aws_scope.scope_id = aws_fact.scope_id
   AND aws_scope.active_generation_id = aws_fact.generation_id
  JOIN scope_generations AS aws_generation
    ON aws_generation.scope_id = aws_fact.scope_id
   AND aws_generation.generation_id = aws_fact.generation_id
  CROSS JOIN LATERAL UNNEST(ARRAY[
    NULLIF(BTRIM(aws_fact.payload->>'manifest_digest'), ''),
    NULLIF(BTRIM(aws_fact.payload->>'image_digest'), '')
  ]) AS digest(subject_digest)
  WHERE %[3]s <> ''
    AND aws_fact.fact_kind = 'aws_image_reference'
    AND aws_fact.domain_family = 'cloud_infra'
    AND aws_fact.is_tombstone = FALSE
    AND aws_generation.status = 'active'
    AND aws_fact.payload->>'service_kind' = 'ecs'
    AND jsonb_typeof(aws_fact.payload->'account_id') = 'string'
    AND BTRIM(aws_fact.payload->>'account_id') <> ''
    AND BTRIM(aws_fact.payload->>'account_id') = BTRIM(%[3]s)
    AND (
          (
            COALESCE(cardinality(%[4]s::text[]), 0) = 0
            AND COALESCE(cardinality(%[5]s::text[]), 0) = 0
          )
          OR aws_fact.scope_id = ANY(%[5]s::text[])
        )
    AND digest.subject_digest IS NOT NULL
),`
