// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// groupedInventoryAWSImageReferenceEnvLeg emits digest-anchored environment
// map rows from active aws_image_reference facts (#12341): the
// reducer-admitted ECS running-task and ECR image deployment evidence the
// container-image-identity resolver already joins by digest. A finding whose
// subject_digest equals the reference manifest or image digest buckets by the
// deploying boundary account id.
//
// Anchor shape: aws_image_reference payloads carry no repository anchor
// (account/region/repository/digests only), so the repository decoder would
// fall back to the AWS ingestion scope string, which never matches a finding
// repository. The leg is therefore digest-anchored with repository_id ” —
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
// Filter parity: the grouped bucket holds findings the environment=X filter
// does not (yet) return — the runtime-filter environment surface must gain
// the matching AWS leg before bucket==filter parity holds for account
// buckets. That surface is a separate lane; until it lands, AWS account
// buckets are grouped-only and the unattributed bucket keeps its exact
// meaning (no current deploy evidence on any leg).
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
    AND ref_fact.is_tombstone = FALSE
    AND ref_generation.status = 'active'
    AND jsonb_typeof(ref_fact.payload->'account_id') = 'string'
    AND BTRIM(ref_fact.payload->>'account_id') <> ''
    AND aws_digest.digest IS NOT NULL`
