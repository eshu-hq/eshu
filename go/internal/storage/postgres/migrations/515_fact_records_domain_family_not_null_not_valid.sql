-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR3: enforce fact_records.domain_family NOT NULL in two
-- zero-lock files using PostgreSQL 18 named NOT NULL constraints.
--
-- This file (515) installs fact_records_domain_family_not_null as
-- NOT VALID: metadata-only, zero full-table scan, taking only a brief
-- catalog ACCESS EXCLUSIVE bounded by the migrator's lock_timeout and
-- retry. From the moment it commits, every new INSERT or UPDATE writing
-- domain_family IS NULL fails closed with SQLSTATE 23502. Pre-existing
-- NULL rows (old binaries, not-yet-backfilled rows) remain readable and
-- deletable, and can be updated only when assigning a non-NULL
-- domain_family: MVCC UPDATE evaluates NOT VALID NOT NULL constraints on
-- every new tuple via ExecConstraints even when the UPDATE modifies only
-- other columns, raising SQLSTATE 23502. Migration 516 validates the
-- constraint in a separate committed transaction once the Stage 2B PR2b
-- backfill converges to zero NULL rows.
--
-- Lock profile: ADD CONSTRAINT ... NOT NULL ... NOT VALID never scans
-- the heap, so the ACCESS EXCLUSIVE is catalog-only and bounded. 516's
-- VALIDATE CONSTRAINT takes only SHARE UPDATE EXCLUSIVE and never
-- blocks concurrent reads or writes. The two files must stay separate:
-- 515's lock commits before 516's scan starts.
--
-- Idempotency: the DO block re-applies cleanly. When the column is
-- already attnotnull (including PR4's partitioned fact_records, which
-- declares domain_family TEXT NOT NULL at CREATE time) or the
-- constraint row already exists, the block takes no table lock at all.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_attribute
        WHERE attrelid = 'fact_records'::regclass
          AND attname = 'domain_family'
          AND attnotnull
          AND NOT attisdropped
    ) AND NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'fact_records'::regclass
          AND conname = 'fact_records_domain_family_not_null'
    ) THEN
        ALTER TABLE fact_records
            ADD CONSTRAINT fact_records_domain_family_not_null
            NOT NULL domain_family NOT VALID;
    END IF;
END $$;
