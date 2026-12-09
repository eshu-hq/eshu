-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12419: partial expression index on graph_node_owner provider raw identity
-- (arn for AWS, falling back to resource_id for GCP/Azure) so
-- management_origin=applied/declared candidate lookups probe graph_node_owner
-- by index instead of scanning the owner ledger.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_raw_identity_idx
    ON graph_node_owner ((COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), ''))))
    WHERE winning_row->>'resource_type' IS NOT NULL
      AND COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), '')) IS NOT NULL;
