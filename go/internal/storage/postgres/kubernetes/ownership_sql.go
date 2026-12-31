// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

// lockOwnershipClusterSQL serializes ownership writers of one cluster, in
// its own lock namespace beside the live-objects lock.
const lockOwnershipClusterSQL = `SELECT pg_advisory_xact_lock(hashtextextended('kubernetes_live_object_ownership_current|' || $1, 0))`

// upsertOwnershipSQL batch-upserts desired rows. Args: cluster_id, scope_id,
// generation_id, then UNNEST arrays of object_id, owning_repo_id,
// ownership_source, and gitops_application_uid.
const upsertOwnershipSQL = `
INSERT INTO kubernetes_live_object_ownership_current (
    cluster_id, object_id, scope_id, generation_id, owning_repo_id,
    ownership_source, gitops_application_uid, updated_at
)
SELECT $1, u.object_id, $2, $3, u.owning_repo_id,
       u.ownership_source, u.gitops_application_uid, NOW()
FROM UNNEST($4::text[], $5::text[], $6::text[], $7::text[])
    AS u(object_id, owning_repo_id, ownership_source, gitops_application_uid)
ON CONFLICT (cluster_id, object_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    owning_repo_id = EXCLUDED.owning_repo_id,
    ownership_source = EXCLUDED.ownership_source,
    gitops_application_uid = EXCLUDED.gitops_application_uid,
    updated_at = NOW()`

// pruneOwnershipCompleteSQL removes this scope's cluster rows outside the
// desired set. The upsert just refreshed every desired row under the
// cluster lock after the active-generation check, so one desired-set
// statement retracts both older-generation rows and a same-generation
// reopen that lost ownership. The (scope_id, cluster_id, object_id) index
// serves the predicate.
const pruneOwnershipCompleteSQL = `
DELETE FROM kubernetes_live_object_ownership_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND NOT (object_id = ANY($3::text[]))`

// pruneOwnershipObservedSQL retracts, for a non-complete snapshot, only the
// observed objects that no longer resolve an owner.
const pruneOwnershipObservedSQL = `
DELETE FROM kubernetes_live_object_ownership_current
WHERE scope_id = $1
  AND cluster_id = $2
  AND object_id = ANY($3::text[])
  AND NOT (object_id = ANY($4::text[]))`

// syncLiveObjectsOwnershipSQL propagates reducer-derived owning_repo_id values
// into kubernetes_live_objects_current by primary key (cluster_id, object_id).
// The IS DISTINCT FROM guard avoids dead-tuple churn on idempotent replays.
const syncLiveObjectsOwnershipSQL = `
UPDATE kubernetes_live_objects_current AS o
SET owning_repo_id = u.owning_repo_id,
    updated_at = NOW()
FROM UNNEST($2::text[], $3::text[]) AS u(object_id, owning_repo_id)
WHERE o.cluster_id = $1
  AND o.object_id = u.object_id
  AND o.owning_repo_id IS DISTINCT FROM u.owning_repo_id`

// clearLiveObjectsOwnershipCompleteSQL clears owning_repo_id on live objects
// belonging to this scope and cluster outside the desired ownership set. The
// (scope_id, cluster_id, object_id) index serves the predicate.
const clearLiveObjectsOwnershipCompleteSQL = `
UPDATE kubernetes_live_objects_current
SET owning_repo_id = '',
    updated_at = NOW()
WHERE scope_id = $1
  AND cluster_id = $2
  AND owning_repo_id <> ''
  AND NOT (object_id = ANY($3::text[]))`

// clearLiveObjectsOwnershipObservedSQL clears owning_repo_id, for a
// non-complete snapshot, only on observed live objects that no longer resolve
// an owner.
const clearLiveObjectsOwnershipObservedSQL = `
UPDATE kubernetes_live_objects_current
SET owning_repo_id = '',
    updated_at = NOW()
WHERE scope_id = $1
  AND cluster_id = $2
  AND owning_repo_id <> ''
  AND object_id = ANY($3::text[])
  AND NOT (object_id = ANY($4::text[]))`
