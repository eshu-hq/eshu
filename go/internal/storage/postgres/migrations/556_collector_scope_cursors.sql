-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Generic per-(collector_instance_id, collector_kind, scope_id) cursor store
-- for non-Git satellite collectors. Explicit cas_version fencing protects
-- opaque tokens (HTTP ETags, Terraform state serials, registry digests,
-- Kubernetes resourceVersion values) that have no total integer order.
--
-- Pure DDL (CREATE TABLE IF NOT EXISTS): zero DML, zero secondary indexes,
-- zero triggers. All reads and CAS updates key on the primary key.
-- The metadata jsonb_out bound (4224 bytes) provides headroom above the
-- 4096-byte compact Go JSON cap for PostgreSQL jsonb::text whitespace.

CREATE TABLE IF NOT EXISTS collector_scope_cursors (
    collector_instance_id TEXT NOT NULL,
    collector_kind TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    cursor_value TEXT NOT NULL DEFAULT '',
    etag TEXT NOT NULL DEFAULT '',
    serial TEXT NOT NULL DEFAULT '',
    watermark_at TIMESTAMPTZ NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    cas_version BIGINT NOT NULL DEFAULT 1,
    last_generation_id TEXT NOT NULL DEFAULT '',
    last_outcome TEXT NOT NULL DEFAULT 'complete',
    updated_at TIMESTAMPTZ NOT NULL,
    last_unchanged_at TIMESTAMPTZ NULL,
    PRIMARY KEY (collector_instance_id, collector_kind, scope_id),
    CONSTRAINT collector_scope_cursors_instance_nonempty CHECK (btrim(collector_instance_id) <> ''),
    CONSTRAINT collector_scope_cursors_kind_nonempty CHECK (btrim(collector_kind) <> ''),
    CONSTRAINT collector_scope_cursors_scope_nonempty CHECK (btrim(scope_id) <> ''),
    CONSTRAINT collector_scope_cursors_cas_version_positive CHECK (cas_version >= 1),
    CONSTRAINT collector_scope_cursors_cursor_value_bound CHECK (octet_length(cursor_value) <= 4096),
    CONSTRAINT collector_scope_cursors_etag_bound CHECK (octet_length(etag) <= 512),
    CONSTRAINT collector_scope_cursors_serial_bound CHECK (octet_length(serial) <= 256),
    CONSTRAINT collector_scope_cursors_generation_bound CHECK (octet_length(last_generation_id) <= 512),
    CONSTRAINT collector_scope_cursors_metadata_object CHECK (
        jsonb_typeof(metadata) = 'object' AND octet_length(metadata::text) <= 4224
    ),
    CONSTRAINT collector_scope_cursors_outcome_valid CHECK (
        last_outcome IN ('complete', 'partial', 'unchanged')
    )
);
