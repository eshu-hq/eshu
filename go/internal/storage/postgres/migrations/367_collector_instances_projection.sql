-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11715: project the two values the satellite collector-failure reader needs
-- out of collector_instances.configuration (free JSONB that can hold secret
-- material) into typed columns, so that reader is granted named columns and
-- never configuration.
--
-- The coordinator writes extension_hosted, scan_interval_ns,
-- projection_version, and projection_source_sha256 in the same upsert that
-- writes configuration. Go derives them (activation.IsConfiguration and
-- schedule.ParseScanIntervalValue) from the jsonb-canonical configuration
-- text, and a Go repair sweep fills rows another writer left behind. Nothing
-- here derives them: a SQL derivation would be a second definition.
--
-- projection_current is the fail-closed flag. It is TRUE only when the stored
-- digest equals the digest of the stored configuration and the version is 1.
-- A binary that changes configuration without these columns flips it to
-- FALSE, and the reader then refuses the row instead of using stale values.
-- A derivation change ships a new migration that drops and re-adds this
-- column with the next version literal and bumps
-- CollectorInstanceProjectionVersion in Go.
--
-- convert_to is STABLE, so the digest goes through an IMMUTABLE SQL function,
-- the migration 170 config_artifact_utf8 precedent: server_encoding is fixed
-- for the life of a database. The function keeps the default PUBLIC EXECUTE;
-- revoking it fails every non-owner write to collector_instances.
--
-- Lock and rewrite: the four plain columns are catalog-only, but the STORED
-- generated column rewrites collector_instances once under ACCESS EXCLUSIVE
-- on this one relation, bounded by the migrator's lock_timeout and retry.
-- The table holds one row per declared collector instance. A re-run skips
-- every column. No CHECK, NOT NULL, default, or index: a CHECK failure prints
-- the failing row, configuration included, into the server log. The file
-- holds no DML.
CREATE OR REPLACE FUNCTION collector_instance_configuration_sha256(configuration jsonb) RETURNS bytea
LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT
RETURN sha256(convert_to(configuration::text, 'UTF8'));

ALTER TABLE collector_instances
    ADD COLUMN IF NOT EXISTS extension_hosted BOOLEAN NULL,
    ADD COLUMN IF NOT EXISTS scan_interval_ns BIGINT NULL,
    ADD COLUMN IF NOT EXISTS projection_version INTEGER NULL,
    ADD COLUMN IF NOT EXISTS projection_source_sha256 BYTEA NULL,
    ADD COLUMN IF NOT EXISTS projection_current BOOLEAN GENERATED ALWAYS AS (
        extension_hosted IS NOT NULL
        AND projection_version IS NOT DISTINCT FROM 1
        AND projection_source_sha256 IS NOT DISTINCT FROM collector_instance_configuration_sha256(configuration)
    ) STORED;
