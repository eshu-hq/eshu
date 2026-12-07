-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12221: partial expression B-tree index on ingestion_scopes for AWS sibling
-- scope lookups by exact (account_id, region) segments
-- (RelationshipTargetStore.ListSiblingScopes / LoadSiblingTargets). Avoids
-- scanning all AWS ingestion_scopes rows across accounts and regions when
-- candidateSiblingScopesQuery resolves sibling scopes for one (account, region).
--
-- CONCURRENTLY with one statement so ApplyBootstrap builds without taking a
-- table write lock; an interrupted invalid build is dropped before retry by
-- concurrentIndexNamesForInvalidCleanup.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ingestion_scopes_aws_account_region_idx
    ON ingestion_scopes ((split_part(scope_id, ':', 2)), (split_part(scope_id, ':', 3)))
    WHERE source_system = 'aws';
