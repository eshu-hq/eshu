-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12303: widen dns_records_current.provider CHECK constraint to permit
-- 'cloudflare' alongside 'aws', 'gcp', and 'azure' so
-- DomainDNSRecordMaterialization can persist cloudflare_dns_record rows.
--
-- Mirrors 092_container_image_identity_support_store.sql and 120: fresh
-- bootstraps (from 448) or existing installs carrying the three-provider
-- check drop it and attach the four-provider check NOT VALID followed by
-- VALIDATE CONSTRAINT, while subsequent restarts skip the ALTER when
-- 'cloudflare' is already present and validated in pg_constraint.
DO $$
DECLARE
    constraint_record RECORD;
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint con
        JOIN pg_attribute att
          ON att.attrelid = con.conrelid
         AND att.attnum = ANY(con.conkey)
        WHERE con.conrelid = 'dns_records_current'::regclass
          AND con.contype = 'c'
          AND att.attname = 'provider'
          AND pg_get_constraintdef(con.oid) NOT LIKE '%cloudflare%'
    ) THEN
        FOR constraint_record IN
            SELECT con.conname
            FROM pg_constraint con
            JOIN pg_attribute att
              ON att.attrelid = con.conrelid
             AND att.attnum = ANY(con.conkey)
            WHERE con.conrelid = 'dns_records_current'::regclass
              AND con.contype = 'c'
              AND att.attname = 'provider'
              AND pg_get_constraintdef(con.oid) NOT LIKE '%cloudflare%'
        LOOP
            EXECUTE format(
                'ALTER TABLE dns_records_current DROP CONSTRAINT %I',
                constraint_record.conname
            );
        END LOOP;

        ALTER TABLE dns_records_current
            ADD CONSTRAINT dns_records_current_provider_check
            CHECK (provider IN ('aws', 'gcp', 'azure', 'cloudflare')) NOT VALID;
        ALTER TABLE dns_records_current
            VALIDATE CONSTRAINT dns_records_current_provider_check;
    END IF;

    IF EXISTS (
        SELECT 1
        FROM pg_constraint con
        WHERE con.conrelid = 'dns_records_current'::regclass
          AND con.conname = 'dns_records_current_provider_check'
          AND NOT con.convalidated
    ) THEN
        ALTER TABLE dns_records_current
            VALIDATE CONSTRAINT dns_records_current_provider_check;
    END IF;
END $$;
