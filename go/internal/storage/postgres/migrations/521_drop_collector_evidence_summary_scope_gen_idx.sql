-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Drop the redundant prefix index collector_evidence_summary_scope_gen_idx
-- over (scope_id, generation_id): collector_evidence_summary_pkey already
-- leads with (scope_id, generation_id, evidence_source, source_system), so
-- the secondary index duplicates the leading lookup prefix while doubling
-- non-HOT index bloat and write amplification.
--
-- Lock profile: sole-statement DROP INDEX CONCURRENTLY IF EXISTS runs in
-- autocommit mode without lock_timeout (#7004: IsSoleConcurrentIndexStatement)
-- and never blocks concurrent reads or writes. Schema-unqualified on purpose
-- so it resolves in both public and isolated test schemas.
DROP INDEX CONCURRENTLY IF EXISTS collector_evidence_summary_scope_gen_idx;
