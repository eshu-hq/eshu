// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectorcursor

// collectorScopeCursorSchemaSQL is the DDL for collector_scope_cursors. It must
// stay in exact parity with migrations/556_collector_scope_cursors.sql:
// TestDDLMigrationParity checks the table, column, and constraint names.
const collectorScopeCursorSchemaSQL = `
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
`

// GetCursorQuery probes one cursor row by its composite primary key.
const GetCursorQuery = `
SELECT
    collector_instance_id,
    collector_kind,
    scope_id,
    cursor_value,
    etag,
    serial,
    watermark_at,
    metadata,
    cas_version,
    last_generation_id,
    last_outcome,
    updated_at,
    last_unchanged_at
FROM collector_scope_cursors
WHERE collector_instance_id = $1
  AND collector_kind = $2
  AND scope_id = $3
`

// InsertInitialCursorQuery inserts the first cursor row (cas_version = 1) when
// expectedVersion == 0. ON CONFLICT DO NOTHING leaves a concurrently inserted
// row untouched and reports RowsAffected() == 0 as ErrCASConflict.
const InsertInitialCursorQuery = `
INSERT INTO collector_scope_cursors (
    collector_instance_id,
    collector_kind,
    scope_id,
    cursor_value,
    etag,
    serial,
    watermark_at,
    metadata,
    cas_version,
    last_generation_id,
    last_outcome,
    updated_at,
    last_unchanged_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8::jsonb, 1, $9, $10, $11, $12
)
ON CONFLICT (collector_instance_id, collector_kind, scope_id) DO NOTHING
`

// CompareAndAdvanceCursorQuery advances an existing cursor row iff its stored
// cas_version matches $13, incrementing cas_version by 1.
const CompareAndAdvanceCursorQuery = `
UPDATE collector_scope_cursors
SET
    cursor_value = $4,
    etag = $5,
    serial = $6,
    watermark_at = $7,
    metadata = $8::jsonb,
    cas_version = cas_version + 1,
    last_generation_id = $9,
    last_outcome = $10,
    updated_at = GREATEST(updated_at, $11),
    last_unchanged_at = CASE
        WHEN $12::timestamptz IS NOT NULL
        THEN GREATEST(COALESCE(last_unchanged_at, $12::timestamptz), $12::timestamptz)
        ELSE last_unchanged_at
    END
WHERE collector_instance_id = $1
  AND collector_kind = $2
  AND scope_id = $3
  AND cas_version = $13
`

// TouchUnchangedCursorQuery records an unchanged observation iff cas_version
// still matches $6, leaving cas_version and all cursor token fields untouched.
const TouchUnchangedCursorQuery = `
UPDATE collector_scope_cursors
SET
    last_unchanged_at = GREATEST(COALESCE(last_unchanged_at, $4), $4),
    last_generation_id = $5,
    last_outcome = 'unchanged'
WHERE collector_instance_id = $1
  AND collector_kind = $2
  AND scope_id = $3
  AND cas_version = $6
`

// SchemaSQL returns the collector_scope_cursors DDL.
func SchemaSQL() string {
	return collectorScopeCursorSchemaSQL
}
