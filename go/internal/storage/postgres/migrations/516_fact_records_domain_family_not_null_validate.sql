-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR3: validate fact_records_domain_family_not_null
-- (installed NOT VALID by 515) in its own committed transaction.
--
-- VALIDATE CONSTRAINT scans fact_records while taking only SHARE UPDATE
-- EXCLUSIVE, so it never blocks concurrent collector inserts, reducer
-- reads, or writer updates on live deployments. It runs in this
-- separate file so 515's brief catalog ACCESS EXCLUSIVE commits before
-- the scan starts.
--
-- Fail-closed: when any domain_family IS NULL row remains (the Stage 2B
-- PR2b backfill has not converged), validation aborts with SQLSTATE
-- 23502 and the constraint stays NOT VALID; nothing is half-applied.
-- Once validated, re-applying this file is a zero-lock catalog no-op:
-- the guard finds no unvalidated constraint row and takes no lock.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'fact_records'::regclass
          AND conname = 'fact_records_domain_family_not_null'
          AND NOT convalidated
    ) THEN
        ALTER TABLE fact_records
            VALIDATE CONSTRAINT fact_records_domain_family_not_null;
    END IF;
END $$;
