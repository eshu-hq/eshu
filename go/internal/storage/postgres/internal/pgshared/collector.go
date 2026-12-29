// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// CollectorInstanceProjectionVersion is the derivation version the
// coordinator stamps into collector_instances.projection_version. Migration
// 367 pins the same literal in the generated projection_current column, so a
// row is current only when it was derived by this version from its stored
// configuration. A change to the derivation bumps this constant and ships a
// migration that drops and re-adds projection_current with the new literal.
const CollectorInstanceProjectionVersion = 1

// CollectorInstanceProjectionSchemaSQL is migration 367's body, mirrored
// into the coordinator-state schema so a table built by EnsureSchema
// carries the same columns.
const CollectorInstanceProjectionSchemaSQL = `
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
`

// CanonicalCollectorConfigurationsQuery returns the jsonb-canonical text of
// each document and its scan_interval value, the same two expressions the
// status reader selects from the stored column. Deriving from this text,
// not the raw input, keeps the projection equal to what the reader
// computes: the raw document can carry duplicate or case-variant keys that
// jsonb collapses.
const CanonicalCollectorConfigurationsQuery = `
SELECT d.ord, d.doc::jsonb::text, (d.doc::jsonb->'scan_interval')::text
FROM unnest($1::text[]) WITH ORDINALITY AS d(doc, ord)
ORDER BY d.ord
`

// CollectorInstanceProjection is the version-1 derivation of one stored
// configuration: the two bounded values the satellite reader needs.
type CollectorInstanceProjection struct {
	ExtensionHosted bool
	// ScanInterval is the status layer's interval: zero when the value is
	// unset or unreadable.
	ScanInterval time.Duration
	// ScanIntervalSet is true only for a present, readable value; only
	// then is scan_interval_ns stored non-NULL.
	ScanIntervalSet       bool
	ScanIntervalMalformed bool
}

// DeriveCollectorInstanceProjection derives the projection from the
// canonical configuration text (configuration::text) and the
// (configuration->'scan_interval')::text value, with the same two calls the
// status reader makes. It is the one definition the writer, the repair
// sweep, and the coordinator-instance reader share.
func DeriveCollectorInstanceProjection(canonicalConfiguration string, scanInterval sql.NullString) CollectorInstanceProjection {
	projection := CollectorInstanceProjection{
		ExtensionHosted: component.IsActivationConfiguration(canonicalConfiguration),
	}
	if !scanInterval.Valid {
		return projection
	}
	interval, set, err := schedule.ParseScanIntervalValue(json.RawMessage(scanInterval.String))
	switch {
	case err != nil:
		projection.ScanIntervalMalformed = true
	case set:
		projection.ScanInterval = interval
		projection.ScanIntervalSet = true
	}
	return projection
}

// ScanIntervalNanoseconds is the scan_interval_ns column value.
func (p CollectorInstanceProjection) ScanIntervalNanoseconds() sql.NullInt64 {
	if !p.ScanIntervalSet {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(p.ScanInterval), Valid: true}
}

// CollectorInstanceConfigurationSHA256 is the projection_source_sha256
// value: the SHA-256 of the exact canonical text the derivation ran on. It
// equals collector_instance_configuration_sha256(configuration) on a UTF8
// database.
func CollectorInstanceConfigurationSHA256(canonicalConfiguration string) []byte {
	sum := sha256.Sum256([]byte(canonicalConfiguration))
	return sum[:]
}

// CanonicalCollectorConfiguration is one document as PostgreSQL stores it.
type CanonicalCollectorConfiguration struct {
	Text         string
	ScanInterval sql.NullString
}

// CanonicalizeCollectorConfigurations returns, in input order, the
// canonical text and scan_interval value PostgreSQL stores for each
// document. It reads one row per document and fails on any shortfall, so a
// write never pairs a document with another document's projection.
func CanonicalizeCollectorConfigurations(ctx context.Context, queryer db.Queryer, documents []string) ([]CanonicalCollectorConfiguration, error) {
	if len(documents) == 0 {
		return nil, nil
	}
	rows, err := queryer.QueryContext(ctx, CanonicalCollectorConfigurationsQuery, documents)
	if err != nil {
		return nil, fmt.Errorf("canonicalize collector configurations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	canonical := make([]CanonicalCollectorConfiguration, 0, len(documents))
	for rows.Next() {
		var ordinal int64
		var document CanonicalCollectorConfiguration
		if err := rows.Scan(&ordinal, &document.Text, &document.ScanInterval); err != nil {
			return nil, fmt.Errorf("canonicalize collector configurations: %w", err)
		}
		if ordinal != int64(len(canonical)+1) {
			return nil, fmt.Errorf("canonicalize collector configurations: row %d arrived at position %d", ordinal, len(canonical)+1)
		}
		canonical = append(canonical, document)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("canonicalize collector configurations: %w", err)
	}
	if len(canonical) != len(documents) {
		return nil, fmt.Errorf("canonicalize collector configurations: got %d rows for %d documents", len(canonical), len(documents))
	}
	return canonical, nil
}
