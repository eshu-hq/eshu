// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// Test-only access to the probe's reader, evaluator and shape table for the
// external mutation_test package. No other test file uses package mutation.

type (
	Catalog           = catalog
	CatalogColumn     = catalogColumn
	CatalogSequence   = catalogSequence
	CatalogFunction   = catalogFunction
	SchemaState       = schemaState
	LedgerRow         = ledgerRow
	ExpectedMigration = expectedMigration
	ColumnShape       = columnShape
)

var (
	Evaluate           = evaluate
	LedgerReadable     = ledgerReadable
	ReadRelations      = readRelations
	ExpectedMigrations = expectedMigrations
	CanonicalType      = canonicalType
)

// MaxMigrationFindings is the per-kind cap on migration findings.
const MaxMigrationFindings = maxMigrationFindings

// RelationShapes returns a copy of the generated shape table.
func RelationShapes() []ColumnShape {
	return append([]ColumnShape(nil), relationShapes...)
}

// ContentProbeShapeGrants returns a copy of the content probe-shape rows
// whose columns the shape table also covers.
func ContentProbeShapeGrants() []Grant {
	return cloneGrants(contentProbeShapeGrants)
}
