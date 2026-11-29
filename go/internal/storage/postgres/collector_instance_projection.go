// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CollectorInstanceProjectionVersion is the derivation version the coordinator
// stamps into collector_instances.projection_version (#11715). Migration 367
// pins the same literal in the generated projection_current column, so a row
// is current only when it was derived by this version from its stored
// configuration. A change to the derivation bumps this constant and ships a
// migration that drops and re-adds projection_current with the new literal.
const CollectorInstanceProjectionVersion = 1

// collectorInstanceProjectionSchemaSQL is migration 367's body, mirrored into
// workflowCoordinatorStateSchemaSQL so a table built by EnsureSchema carries
// the same columns. collector_instance_projection_test.go pins the two equal.
const collectorInstanceProjectionSchemaSQL = `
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

// canonicalCollectorConfigurationsQuery returns the jsonb-canonical text of
// each document and its scan_interval value, the same two expressions the
// status reader selects from the stored column. Deriving from this text, not
// the raw input, keeps the projection equal to what the reader computes: the
// raw document can carry duplicate or case-variant keys that jsonb collapses.
const canonicalCollectorConfigurationsQuery = `
SELECT d.ord, d.doc::jsonb::text, (d.doc::jsonb->'scan_interval')::text
FROM unnest($1::text[]) WITH ORDINALITY AS d(doc, ord)
ORDER BY d.ord
`

// collectorInstanceProjection is the version-1 derivation of one stored
// configuration: the two bounded values the satellite reader needs.
type collectorInstanceProjection struct {
	extensionHosted bool
	// scanInterval is the status layer's interval: zero when the value is
	// unset or unreadable.
	scanInterval time.Duration
	// scanIntervalSet is true only for a present, readable value; only then is
	// scan_interval_ns stored non-NULL.
	scanIntervalSet       bool
	scanIntervalMalformed bool
}

// deriveCollectorInstanceProjection derives the projection from the canonical
// configuration text (configuration::text) and the
// (configuration->'scan_interval')::text value, with the same two calls the
// status reader makes. It is the one definition the writer, the repair sweep,
// and listCoordinatorCollectorInstances share.
func deriveCollectorInstanceProjection(canonicalConfiguration string, scanInterval sql.NullString) collectorInstanceProjection {
	projection := collectorInstanceProjection{
		extensionHosted: activation.IsConfiguration(canonicalConfiguration),
	}
	if !scanInterval.Valid {
		return projection
	}
	interval, set, err := schedule.ParseScanIntervalValue(json.RawMessage(scanInterval.String))
	switch {
	case err != nil:
		projection.scanIntervalMalformed = true
	case set:
		projection.scanInterval = interval
		projection.scanIntervalSet = true
	}
	return projection
}

// scanIntervalNanoseconds is the scan_interval_ns column value.
func (p collectorInstanceProjection) scanIntervalNanoseconds() sql.NullInt64 {
	if !p.scanIntervalSet {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(p.scanInterval), Valid: true}
}

// collectorInstanceConfigurationSHA256 is the projection_source_sha256 value:
// the SHA-256 of the exact canonical text the derivation ran on. It equals
// collector_instance_configuration_sha256(configuration) on a UTF8 database.
func collectorInstanceConfigurationSHA256(canonicalConfiguration string) []byte {
	sum := sha256.Sum256([]byte(canonicalConfiguration))
	return sum[:]
}

// canonicalCollectorConfiguration is one document as PostgreSQL stores it.
type canonicalCollectorConfiguration struct {
	text         string
	scanInterval sql.NullString
}

// canonicalizeCollectorConfigurations returns, in input order, the canonical
// text and scan_interval value PostgreSQL stores for each document. It reads
// one row per document and fails on any shortfall, so a write never pairs a
// document with another document's projection.
func canonicalizeCollectorConfigurations(ctx context.Context, queryer db.Queryer, documents []string) ([]canonicalCollectorConfiguration, error) {
	if len(documents) == 0 {
		return nil, nil
	}
	rows, err := queryer.QueryContext(ctx, canonicalCollectorConfigurationsQuery, documents)
	if err != nil {
		return nil, fmt.Errorf("canonicalize collector configurations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	canonical := make([]canonicalCollectorConfiguration, 0, len(documents))
	for rows.Next() {
		var ordinal int64
		var document canonicalCollectorConfiguration
		if err := rows.Scan(&ordinal, &document.text, &document.scanInterval); err != nil {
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
