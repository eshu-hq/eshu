-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12419: partial expression index on graph_node_owner normalized provider raw
-- identity (arn for AWS, falling back to resource_id for GCP/Azure, with Azure
-- /subscriptions/... paths case-folded via lower()) so management_origin and
-- owning_repo_id lookups probe graph_node_owner by index instead of scanning
-- the owner ledger.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_raw_identity_idx
    ON graph_node_owner ((
        CASE
            WHEN lower(COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), ''))) LIKE '/subscriptions/%'
            THEN lower(COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), '')))
            ELSE COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), ''))
        END
    ))
    WHERE winning_row->>'resource_type' IS NOT NULL
      AND (
          CASE
              WHEN lower(COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), ''))) LIKE '/subscriptions/%'
              THEN lower(COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), '')))
              ELSE COALESCE(NULLIF(btrim(winning_row->>'arn'), ''), NULLIF(btrim(winning_row->>'resource_id'), ''))
          END
      ) IS NOT NULL;
