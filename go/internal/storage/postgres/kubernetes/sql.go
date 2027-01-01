// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// lockClusterSQL serializes every writer of one cluster's rows. The table's
// primary key is (cluster_id, object_id), not scope-keyed, so two scopes that
// observe the same cluster must take the same lock; keying the lock on the
// cluster alone gives one fixed lock per transaction and no lock-order cycle.
const lockClusterSQL = `SELECT pg_advisory_xact_lock(hashtextextended('kubernetes_live_objects_current|' || $1, 0))`

// activeGenerationSQL reads the scope's active generation inside the cluster
// lock. A newer generation's write can only commit after that generation is
// active, so a write whose generation is no longer active is stale and is
// skipped whole; this closes the window between the reducer runtime's
// freshness check and the write, in which a late retry of an older complete
// generation could otherwise re-insert rows a newer generation pruned.
const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

// generationWatermarkSQL reads the generation's own observed_at, the prune
// watermark for a complete generation that loaded no facts.
const generationWatermarkSQL = `
SELECT observed_at
FROM scope_generations
WHERE scope_id = $1
  AND generation_id = $2`

// upsertObjectsSQL is the single-statement batched upsert. The ON CONFLICT
// WHERE clause is the generation-aware fencing guard (fenced.WinsSQL):
// within one generation the higher fencing_token wins, then observed_at;
// across generations the later observed_at wins, then token, then
// generation_id. A newer generation on its first lease therefore replaces
// an older retried generation, a stale retry never regresses newer state,
// and an identical replay converges.
var upsertObjectsSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::text[],
        $26::text[], $27::text[], $28::text[], $29::text[]
    ) AS u(
        object_id, cluster_id, scope_id, generation_id, fencing_token_raw,
        namespace, kind, api_version, group_version_resource, name,
        uid, service_account, node_name, pod_phase, desired_replicas_raw,
        ready_replicas_raw, available_replicas_raw, labels_json, image_refs_json, hostnames_json,
        lb_hostnames_json, argocd_app, owning_repo_id, workload_id, environment,
        node_instance_type, observation_source, metadata_summary_json, observed_at_raw
    )
)
INSERT INTO kubernetes_live_objects_current (
    object_id, cluster_id, scope_id, generation_id, fencing_token,
    namespace, kind, api_version, group_version_resource, name,
    uid, service_account, node_name, pod_phase, desired_replicas,
    ready_replicas, available_replicas, labels, image_refs, hostnames,
    lb_hostnames, argocd_app, owning_repo_id, workload_id, environment,
    node_instance_type, observation_source, metadata_summary, observed_at, updated_at
)
SELECT
    i.object_id, i.cluster_id, i.scope_id, i.generation_id, i.fencing_token_raw::bigint,
    i.namespace, i.kind, i.api_version, i.group_version_resource, i.name,
    i.uid, i.service_account, i.node_name, i.pod_phase, NULLIF(i.desired_replicas_raw, '')::integer,
    NULLIF(i.ready_replicas_raw, '')::integer, NULLIF(i.available_replicas_raw, '')::integer,
    i.labels_json::jsonb,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.image_refs_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.hostnames_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.lb_hostnames_json::jsonb)), '{}'::text[]),
    i.argocd_app, COALESCE(NULLIF(i.owning_repo_id, ''), own.owning_repo_id, ''), i.workload_id, i.environment,
    i.node_instance_type, i.observation_source, i.metadata_summary_json::jsonb,
    i.observed_at_raw::timestamptz, NOW()
FROM input AS i
LEFT JOIN kubernetes_live_object_ownership_current AS own
    ON own.cluster_id = i.cluster_id
   AND own.object_id = i.object_id
ON CONFLICT (cluster_id, object_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    namespace = EXCLUDED.namespace,
    kind = EXCLUDED.kind,
    api_version = EXCLUDED.api_version,
    group_version_resource = EXCLUDED.group_version_resource,
    name = EXCLUDED.name,
    uid = EXCLUDED.uid,
    service_account = EXCLUDED.service_account,
    node_name = EXCLUDED.node_name,
    pod_phase = EXCLUDED.pod_phase,
    desired_replicas = EXCLUDED.desired_replicas,
    ready_replicas = EXCLUDED.ready_replicas,
    available_replicas = EXCLUDED.available_replicas,
    labels = EXCLUDED.labels,
    image_refs = EXCLUDED.image_refs,
    hostnames = EXCLUDED.hostnames,
    lb_hostnames = EXCLUDED.lb_hostnames,
    argocd_app = EXCLUDED.argocd_app,
    owning_repo_id = COALESCE(NULLIF(EXCLUDED.owning_repo_id, ''), kubernetes_live_objects_current.owning_repo_id),
    workload_id = EXCLUDED.workload_id,
    environment = EXCLUDED.environment,
    node_instance_type = EXCLUDED.node_instance_type,
    observation_source = EXCLUDED.observation_source,
    metadata_summary = EXCLUDED.metadata_summary,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("kubernetes_live_objects_current.generation_id", "kubernetes_live_objects_current.fencing_token", "kubernetes_live_objects_current.observed_at",
	"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

// deleteTombstonesSQL removes rows for tombstoned objects under the same
// fencing rule upserts use, so a deletion never removes a newer recreation.
var deleteTombstonesSQL = `
DELETE FROM kubernetes_live_objects_current AS t
USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[]) AS d(object_id, generation_id, fencing_token_raw, observed_at_raw)
WHERE t.cluster_id = $1
  AND t.object_id = d.object_id
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)

// generationCommitFenceSQL reads the highest claim fence recorded for the
// generation's commits. MAX() returns one row, NULL when the generation was
// committed without a claim fence. It is the prune's fencing bound for a
// complete generation that loaded no facts to carry a token. The
// generation_id primary-key prefix serves the predicate.
const generationCommitFenceSQL = `
SELECT MAX(fencing_token)
FROM generation_commit_fences
WHERE generation_id = $1
  AND scope_id = $2`

// pruneAbsentObjectsSQL removes this scope's rows for the cluster that a
// complete generation did not observe. A row is pruned only when the
// prune fence ($4 generation_id, $5 fencing_token, $6 watermark) strictly
// outranks it under the generation-aware rule upserts and tombstones use,
// so a newer generation on its first lease prunes absent rows an older
// retried generation left behind, while rows a newer generation wrote
// survive a late retry of an older one. The (scope_id, cluster_id,
// object_id) index serves the predicate.
var pruneAbsentObjectsSQL = `
DELETE FROM kubernetes_live_objects_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND NOT (object_id = ANY($3::text[]))
  AND ` + fenced.WinsSQL("generation_id", "fencing_token", "observed_at",
	"$4", "$5", "$6", false)

// pruneAbsentObjectsByWatermarkSQL is the prune for a complete generation
// that has no fencing token at all: it loaded no facts and committed
// without a claim fence. Bounding it by token 0 would keep every fenced
// prior row, so it is bounded by observed_at alone. The caller runs it only
// when, under the cluster lock, the generation is the scope's recorded
// active generation.
const pruneAbsentObjectsByWatermarkSQL = `
DELETE FROM kubernetes_live_objects_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND NOT (object_id = ANY($3::text[]))
  AND observed_at < $4`

// pruneAbsentObjectsByKindsSQL is the per-kind variant of pruneAbsentObjectsSQL
// for partial generations whose unwarned kinds are safe to prune. Rows outside
// $7::text[] are untouched. Uses kubernetes_live_objects_current_scope_idx.
var pruneAbsentObjectsByKindsSQL = `
DELETE FROM kubernetes_live_objects_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND NOT (object_id = ANY($3::text[]))
  AND kind = ANY($7::text[])
  AND ` + fenced.WinsSQL("generation_id", "fencing_token", "observed_at",
	"$4", "$5", "$6", false)

// pruneAbsentObjectsByKindsByWatermarkSQL is the watermark-only per-kind prune
// when a generation has no fencing token and no commit fence.
const pruneAbsentObjectsByKindsByWatermarkSQL = `
DELETE FROM kubernetes_live_objects_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND NOT (object_id = ANY($3::text[]))
  AND kind = ANY($5::text[])
  AND observed_at < $4`
