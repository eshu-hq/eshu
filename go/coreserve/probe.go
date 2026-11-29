// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// Admin mutation schema probe (v0.3.0): the read-only compatibility check a
// host runs before it serves an admin mutation. Identity aliases only.
type (
	// AdminMutationSchemaReport is the result of one schema probe. Its
	// Verdict method returns incompatible when any finding is incompatible
	// or the migration ledger was not read, unknown when any finding is
	// unknown, and compatible otherwise. The zero report is incompatible.
	AdminMutationSchemaReport = mutation.SchemaReport
	// AdminMutationSchemaFinding is one probe finding. It carries catalog
	// names, canonical types, and ledger paths only: no row value,
	// checksum, role name, or connection detail.
	AdminMutationSchemaFinding = mutation.SchemaFinding
	// AdminMutationSchemaVerdict is the probe verdict for a database.
	AdminMutationSchemaVerdict = mutation.SchemaVerdict
	// AdminMutationSchemaFindingKind names one kind of probe finding.
	AdminMutationSchemaFindingKind = mutation.SchemaFindingKind
)

// AdminMutationSchemaVerdict values.
const (
	// AdminMutationSchemaCompatible means every probed object, privilege,
	// and embedded migration is present as expected.
	AdminMutationSchemaCompatible = mutation.SchemaCompatible
	// AdminMutationSchemaUnknown means the ledger records migrations this
	// library does not embed or with a changed checksum, as on a database
	// bootstrapped by a newer core than the pinned parent commit.
	AdminMutationSchemaUnknown = mutation.SchemaUnknown
	// AdminMutationSchemaIncompatible means an object, privilege, or
	// embedded migration is missing, as on a database behind the pin.
	AdminMutationSchemaIncompatible = mutation.SchemaIncompatible
)

// AdminMutationSchemaFindingKind values, in report sort order.
const (
	// AdminMutationFindingSchemaMissing is a schema that does not exist.
	AdminMutationFindingSchemaMissing = mutation.FindingSchemaMissing
	// AdminMutationFindingRelationMissing is a table that does not exist.
	AdminMutationFindingRelationMissing = mutation.FindingRelationMissing
	// AdminMutationFindingColumnMissing is a column that does not exist.
	AdminMutationFindingColumnMissing = mutation.FindingColumnMissing
	// AdminMutationFindingColumnType is a column whose type differs from
	// the expected shape.
	AdminMutationFindingColumnType = mutation.FindingColumnType
	// AdminMutationFindingColumnRequired is a NOT NULL column with no
	// default, identity, or generation that an INSERT row does not name,
	// so every insert would fail.
	AdminMutationFindingColumnRequired = mutation.FindingColumnRequired
	// AdminMutationFindingPrivilegeMissing is a privilege the role does
	// not hold.
	AdminMutationFindingPrivilegeMissing = mutation.FindingPrivilegeMissing
	// AdminMutationFindingMigrationMissing is an embedded migration with
	// no ledger row.
	AdminMutationFindingMigrationMissing = mutation.FindingMigrationMissing
	// AdminMutationFindingMigrationChanged is a ledger row whose checksum
	// is neither current nor an accepted alias.
	AdminMutationFindingMigrationChanged = mutation.FindingMigrationChanged
	// AdminMutationFindingMigrationUnrecognized is a ledger path this
	// library does not embed.
	AdminMutationFindingMigrationUnrecognized = mutation.FindingMigrationUnrecognized
)

// ErrAdminMutationSchemaProbeInput marks a ProbeAdminMutationSchema call
// refused before any SQL: a nil db, an empty manifest, a row Statement would
// refuse, or a table or column with no expected shape. It is the same error
// value core returns, so errors.Is matches either name.
var ErrAdminMutationSchemaProbeInput = mutation.ErrSchemaProbeInput

// AdminMutationSchemaProbeGrants returns the rows every probed role needs on
// top of its own manifest (the audit role included) for
// ProbeAdminMutationSchema to read the migration ledger. The result is a
// deep copy.
func AdminMutationSchemaProbeGrants() []AdminMutationGrant {
	return mutation.SchemaProbeGrants()
}

// ProbeAdminMutationSchema checks, read-only, whether the database db
// connects to is compatible with grants as the role db connects as: every
// named schema, table, column, and column type exists with its expected
// shape, the role holds every privilege the rows grant plus
// AdminMutationSchemaProbeGrants, every INSERT row's table accepts an insert
// of only those columns, and the migration ledger holds every migration
// embedded at the pinned parent commit.
//
// It runs at most three fixed SELECT statements in one read-only,
// repeatable-read transaction that it always rolls back, and it logs
// nothing; the caller bounds ctx. Input refused before any SQL returns an
// error matching ErrAdminMutationSchemaProbeInput. A probe that ran returns
// a report and a nil error whatever its verdict.
func ProbeAdminMutationSchema(ctx context.Context, db *sql.DB, grants []AdminMutationGrant) (AdminMutationSchemaReport, error) {
	return mutation.ProbeSchema(ctx, db, grants) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
