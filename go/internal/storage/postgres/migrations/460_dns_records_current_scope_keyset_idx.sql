-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12222 (PRRT_kwDOSU-uHM7AximS): Composite B-tree index on dns_records_current
-- for scope-bounded reads (r.scope_id = ... / ANY($1)) ordered by keyset
-- (normalized_record_name, record_type, hosted_zone_id, record_uid) in
-- Reader.ReadDNSRecords.
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on dns_records_current (allows concurrent SELECT/INSERT/UPDATE/DELETE;
-- blocks only concurrent DDL/VACUUM/ANALYZE) as the sole statement in this
-- migration file.
--
-- Write-amplification and index-size notes: dns_records_current holds one active
-- or staging row per (scope_id, generation_id, record_uid), replaced per
-- generation rather than high-churn row-by-row updates. Leading with scope_id
-- lets scoped callers stay inside their granted scope(s) in keyset order rather
-- than combining dns_records_current_pkey with the global
-- dns_records_current_keyset_idx via BitmapAnd plus an in-memory Sort.
-- Dropping this index (`DROP INDEX CONCURRENTLY`) is safe and preserves
-- exactness, reverting to dns_records_current_pkey / dns_records_current_keyset_idx.
CREATE INDEX CONCURRENTLY IF NOT EXISTS dns_records_current_scope_keyset_idx
    ON dns_records_current (scope_id, normalized_record_name, record_type, hosted_zone_id, record_uid);
