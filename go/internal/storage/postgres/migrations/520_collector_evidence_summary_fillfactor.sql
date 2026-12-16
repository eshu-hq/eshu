-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Leave 30% free space on new and compacted collector_evidence_summary heap
-- pages so legitimate observation_count, timestamp, and instance updates stay
-- HOT instead of writing new B-tree index entries on every change.
--
-- SET (fillfactor) takes SHARE UPDATE EXCLUSIVE and changes only the catalog:
-- existing pages are not rewritten. Keep this the only statement in the file.
ALTER TABLE collector_evidence_summary SET (fillfactor = 70);
