-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12223: Partial trigram GIN index on graph_node_owner for bounded
-- case-insensitive cloud resource substring search (`q` filter on
-- GET /api/v0/cloud/resources and GET /api/v0/cloud/resources/summary).
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on graph_node_owner (allows concurrent SELECT/INSERT/UPDATE/DELETE;
-- blocks only concurrent DDL/VACUUM/ANALYZE) as the sole statement in this
-- migration file.
--
-- Write-amplification and index-size notes: graph_node_owner holds one row per
-- canonical node UID (upserted on reducer ownership changes only when
-- excluded.source_order_key > graph_node_owner.source_order_key) rather than
-- append-only fact_records churn. Keeping the index partial to
-- `winning_row->>'resource_type' IS NOT NULL` omits non-cloud owner rows
-- (e.g. KubernetesWorkload) and limits GIN trigram posting writes to cloud
-- resource rows. Dropping this index (`DROP INDEX CONCURRENTLY`) is safe and
-- preserves exactness, only reverting `q` lookups to owner-index/seq scans.
--
-- Query alignment: the 9-field lowercase concatenation and partial predicate
-- MUST stay identical to cloudResourceSearchTextExpr and the
-- `owner.winning_row->>'resource_type' IS NOT NULL` condition emitted by
-- appendExtendedCloudResourceFilterConditions (cloud_resources_params.go),
-- which pairs the `LIKE $escaped ESCAPE '\'` trigram prefilter with the exact
-- 9-branch `strpos(...) > 0` check so cross-field boundary and `< 3`-char
-- queries stay exact.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_search_trgm_idx
    ON graph_node_owner USING gin (
        lower(
            COALESCE(winning_row->>'name', '') || ' ' ||
            uid || ' ' ||
            COALESCE(winning_row->>'arn', '') || ' ' ||
            COALESCE(winning_row->>'resource_type', '') || ' ' ||
            COALESCE(winning_row->>'service_name', '') || ' ' ||
            COALESCE(winning_row->>'service_kind', '') || ' ' ||
            COALESCE(winning_row->>'region', '') || ' ' ||
            COALESCE(winning_row->>'account_id', '') || ' ' ||
            COALESCE(winning_row->>'state', '')
        ) gin_trgm_ops
    )
    WHERE winning_row->>'resource_type' IS NOT NULL;
