-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #10825: partial covering B-tree index on relationship_generations for
-- active-generation joins against resolved_relationships across repository
-- summary (repositoryDependencyCountSQL), relationship read model, deployment
-- evidence read model (which also projects g.scope), corpus-fence / by-repos
-- reads, Terraform module readers, and active-generation wait checks.
-- Without this index, superseded generation history accumulates and forces
-- sequential or primary-key scans over all relationship_generations rows.
-- Including scope in the index key (generation_id, scope) covers
-- repositoryDeploymentEvidenceReadModelSQL (avoiding scattered heap fetches)
-- and matches (generation_id, scope) wait predicates in Index Cond while
-- preserving identical Index Only Scan plans for generation_id-only readers.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on relationship_generations, never
-- blocking concurrent activations, supersessions, or relationship reads.
CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_generations_active_generation_idx
    ON relationship_generations (generation_id, scope)
    WHERE status = 'active';
