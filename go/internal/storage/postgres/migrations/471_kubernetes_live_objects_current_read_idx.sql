-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12232: read indexes for the fleet Kubernetes resource list, summary, and
-- topology anchor reads over kubernetes_live_objects_current (466).
--
-- * environment_browse_idx serves environment = $n with the browse keyset
--   order (cluster_id, namespace, kind, name, object_id), so a filtered page
--   walks the index in order and stops at LIMIT. The partial predicate
--   matches the reader, which appends environment <> '' to every environment
--   filter so a generic plan can still prove the implication.
-- * node_instance_type_idx serves the group_by=node_instance_type summary and
--   its bound bucket; unbound rows ('') stay out of the index and are counted
--   by the summary through the browse index.
-- * cluster_observed_idx serves per-cluster freshness (MAX(observed_at)) and
--   observed_at ordered cluster reads.
-- * object_idx serves the topology anchor read by object_id alone (the
--   primary key leads with cluster_id), so an anchor without cluster_id is an
--   index probe that also detects the cross-cluster ambiguous case.
-- * name_trgm_idx serves the q substring search (name ILIKE '%q%'); pg_trgm is
--   installed by 004_content_store.sql.
--
-- Lock profile: plain CREATE INDEX takes SHARE on
-- kubernetes_live_objects_current for the build. The table was created by
-- 466 in the same unreleased series, so on every upgrade path the table is
-- empty or holds one fresh projection, and its only writer (the
-- kubernetes_namespace_materialization reducer) retries a blocked write. A
-- multi-index file cannot use CONCURRENTLY: the coordinator runs only a sole
-- concurrent statement in autocommit mode.
--
-- Write amplification: rows are replaced per cluster generation, not updated
-- row by row; the five indexes add one entry each per replaced row. Dropping
-- any of them is safe and preserves exactness (the reads fall back to the 466
-- browse index with a filter).
CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_environment_browse_idx
    ON kubernetes_live_objects_current (environment, cluster_id, namespace, kind, name, object_id)
    WHERE environment <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_node_instance_type_idx
    ON kubernetes_live_objects_current (node_instance_type)
    WHERE node_instance_type <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_cluster_observed_idx
    ON kubernetes_live_objects_current (cluster_id, observed_at DESC);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_object_idx
    ON kubernetes_live_objects_current (object_id);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_name_trgm_idx
    ON kubernetes_live_objects_current USING gin (name gin_trgm_ops);
