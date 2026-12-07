-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12308: Concurrent partial B-tree index on content_entities supporting bounded
-- keyset reads of deployment configuration entities (datasource, jndi_resource,
-- servlet_declaration, secret_reference) without scanning general Variable rows.
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on content_entities (allows concurrent SELECT/INSERT/UPDATE/DELETE;
-- blocks only concurrent DDL/VACUUM/ANALYZE) as the sole statement in this
-- migration file.
--
-- Dropping this index (DROP INDEX CONCURRENTLY) preserves exactness and reverts
-- deployment-config reads to the existing repo/entity_type indexes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS content_entities_config_kind_partial_idx
    ON content_entities (
        repo_id,
        relative_path,
        start_line,
        entity_id,
        (metadata->>'config_kind')
    )
    WHERE entity_type = 'Variable'
      AND metadata->>'config_kind' IN (
          'datasource',
          'jndi_resource',
          'servlet_declaration',
          'secret_reference'
      );
