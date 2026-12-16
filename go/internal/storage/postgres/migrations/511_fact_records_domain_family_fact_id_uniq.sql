-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR3a: composite unique index over
-- fact_records (domain_family, fact_id), the new composite primary-key
-- shape the PR3b ON CONFLICT (domain_family, fact_id) writer cutover
-- targets.
--
-- Lock profile: sole-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on fact_records, never blocking
-- concurrent collector inserts, reducer reads, or backfill updates on live
-- deployments (#7004: IsSoleConcurrentIndexStatement classifies this file
-- as a sole concurrent index statement, so ApplyBootstrap disables
-- lock_timeout and runs it outside an explicit transaction).
--
-- NULL safety: a UNIQUE index treats NULL domain_family rows as distinct
-- (NULLS DISTINCT), so residual NULL rows from the online chunked backfill
-- never collide; fact_id is globally unique, so every NULL row stays
-- distinct. fact_records_pkey (fact_id) is untouched, keeping
-- eshu-api@main reads intact until the PR3b cutover.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS fact_records_domain_family_fact_id_uniq
    ON fact_records (domain_family, fact_id);
