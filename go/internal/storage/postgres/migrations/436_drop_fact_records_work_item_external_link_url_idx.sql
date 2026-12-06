-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: retire fact_records_work_item_external_link_url_idx.
--
-- Migration 003 created this partial index on ((payload->>'url'),
-- (payload->>'work_item_key'), fact_id ASC) for work_item.external_link.
-- TestWorkItemEvidenceQueryAvoidsRawURLMatching forbids raw payload->>'url' =
-- matching in work-item evidence queries (reads match hashed url_fingerprint
-- / work_item_key / linked_repository_id instead), leaving zero production
-- scans on QA primary and standby (656 kB).
-- fact_records_work_item_record_key_idx remains intact.
--
-- CONCURRENTLY so the drop never blocks writers on a populated deployment.
-- IF EXISTS so fresh and already-dropped databases converge identically. Keep
-- this the lone statement in the file so the migration coordinator runs it
-- outside a transaction (coordination.IsSoleConcurrentIndexStatement).
-- Migration 003 stays byte-identical per #7002 (recorded in
-- replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_work_item_external_link_url_idx;
