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
-- Rollout sequencing gate: 511 builds the composite unique index
-- (domain_family, fact_id) ahead of time with standard NULLS DISTINCT
-- (matching the PR4 composite PRIMARY KEY). The PR3b writer switch to
-- ON CONFLICT (domain_family, fact_id) is strictly sequenced AFTER all
-- writers (including eshu-api) dual-write non-NULL domain_family, the
-- fact_records_domain_family_v1 backfill converges (0 NULL rows), and
-- 513/514 enforce NOT NULL. A non-NULL upsert ('code', fact_id) cannot
-- arbitrate against a residual (NULL, fact_id) row -- not even under
-- NULLS NOT DISTINCT -- and falls through to fact_records_pkey with
-- SQLSTATE 23505 (paired negative proof lives in
-- TestFactRecordsDomainFamilyUniqIdxApplyAndRecoverLive).
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS fact_records_domain_family_fact_id_uniq
    ON fact_records (domain_family, fact_id);
