-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12010: migration 406 disables fastupdate on fact_records_anchor_payload_trgm_idx (created by migration 360).
-- With default fastupdate = on, GIN batches inserts into a pending list that
-- every trigram lookup must linearly scan and recheck against the heap. In the
-- QA environment (13 GB GIN over 569 GB fact_records), a 0-match query returned 202
-- pending-list entries and spent 3.1-3.9s reading 12,043 TOAST buffers (~96 MB)
-- to detoast and discard 198 multi-MB JSONB payloads.
--
-- Setting fastupdate = off matches migration 341's GIN doctrine: new writes
-- maintain the posting tree directly so pending-list TOAST storms cannot
-- accumulate. Existing pending entries drain on the next autovacuum or
-- gin_clean_pending_list call.
--
-- Catalog-only SHARE UPDATE EXCLUSIVE change: non-blocking for reads and
-- writes, no table or index rewrite, idempotent on replay.
ALTER INDEX IF EXISTS fact_records_anchor_payload_trgm_idx
    SET (fastupdate = off);
