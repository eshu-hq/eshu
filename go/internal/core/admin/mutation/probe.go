// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SchemaVerdict is the overall outcome of a schema probe.
type SchemaVerdict string

// The three schema probe outcomes, from best to worst.
const (
	// SchemaCompatible means every probed object, column, privilege, and
	// minimum required migration matched, no incompatible_floor marker
	// exceeds this binary's embedded migrations, and no ledger row carries
	// a variant outside the closed allowlist {"full", "deferred",
	// "incompatible_floor"}. Newer additive migrations applied under "full"
	// or "deferred" beyond the embedded set are compatible.
	SchemaCompatible SchemaVerdict = "compatible"
	// SchemaUnknown means nothing the probe checks is incompatible, but an
	// embedded migration's recorded checksum differs from the expected
	// checksum and its accepted aliases, or a ledger row carries an
	// unrecognized variant outside {"full", "deferred",
	// "incompatible_floor"}. The host chooses its policy; it is not fatal
	// here.
	SchemaUnknown SchemaVerdict = "unknown"
	// SchemaIncompatible means a probed object, column, column type,
	// privilege, or embedded migration is missing or wrong, or the ledger
	// carries an explicit incompatible_floor marker above this binary's
	// embedded migration set.
	SchemaIncompatible SchemaVerdict = "incompatible"
)

// SchemaFindingKind names one kind of schema probe finding.
type SchemaFindingKind string

// IncompatibleFloorVariant is the eshu_schema_migrations.variant value that
// records an explicit breaking-schema floor for rare destructive DDL bumps.
// A row with this variant names a migration path (or floor token) that every
// consumer MUST embed to be compatible with the database. Consumers whose
// embedded migration set does not include that path fail closed with
// FindingIncompatibleFloor (SchemaIncompatible).
const IncompatibleFloorVariant = "incompatible_floor"

// The finding kinds. The first eight are incompatible; the last two are
// unknown.
const (
	// FindingSchemaMissing: a probed schema does not exist.
	FindingSchemaMissing SchemaFindingKind = "schema_missing"
	// FindingRelationMissing: a probed table, a probed sequence, or a probed
	// function signature (Relation carries the signature text) does not
	// exist in its schema.
	FindingRelationMissing SchemaFindingKind = "relation_missing"
	// FindingColumnMissing: a probed column does not exist on its table.
	FindingColumnMissing SchemaFindingKind = "column_missing"
	// FindingColumnType: a probed column has a type other than its
	// expected shape; Expected and Actual carry the two canonical types.
	FindingColumnType SchemaFindingKind = "column_type"
	// FindingColumnRequired: a table the manifest inserts into has a NOT
	// NULL column outside the INSERT row with no default, identity or
	// generation, so every insert would fail.
	FindingColumnRequired SchemaFindingKind = "column_required"
	// FindingPrivilegeMissing: the probing role lacks one privilege a
	// manifest row grants, on a schema, on one column, on a whole table
	// (DELETE, with Column empty), on a sequence (USAGE, with Relation the
	// sequence and Column empty), or on a function (EXECUTE, with Relation
	// the signature text and Column empty).
	FindingPrivilegeMissing SchemaFindingKind = "privilege_missing"
	// FindingMigrationMissing: an embedded migration has no ledger row.
	FindingMigrationMissing SchemaFindingKind = "migration_missing"
	// FindingIncompatibleFloor: the migration ledger holds an explicit
	// incompatible_floor marker naming a path that this binary does not
	// embed, so the database has crossed a breaking DDL floor above the
	// consumer's supported ceiling.
	FindingIncompatibleFloor SchemaFindingKind = "incompatible_floor"
	// FindingMigrationChanged: an embedded migration's full ledger row has
	// a checksum that is neither current nor an accepted alias.
	FindingMigrationChanged SchemaFindingKind = "migration_changed"
	// FindingMigrationUnrecognized: a ledger row carries an unrecognized
	// variant outside the closed allowlist {"full", "deferred",
	// "incompatible_floor"}. Unrecognized variants never satisfy applied
	// receipts and never return SchemaCompatible. Newer additive migrations
	// applied under "full" or "deferred" do not emit this finding.
	FindingMigrationUnrecognized SchemaFindingKind = "migration_unrecognized"
)

// SchemaFinding is one probe finding. Fields that do not apply to Kind are
// empty. Findings carry catalog names, canonical type names and migration
// ledger paths only: no table row value, checksum, role name or connection
// detail.
type SchemaFinding struct {
	Kind     SchemaFindingKind
	Schema   string
	Relation string
	Column   string
	// Privilege is set for FindingPrivilegeMissing.
	Privilege Privilege
	// Expected and Actual are canonical types, set for FindingColumnType.
	Expected string
	Actual   string
	// Migration is the ledger path, set for the migration kinds.
	Migration string
}

// Verdict returns the verdict this finding forces. A kind the package does
// not define is incompatible, so an unexpected value fails closed.
func (f SchemaFinding) Verdict() SchemaVerdict {
	switch f.Kind {
	case FindingMigrationChanged, FindingMigrationUnrecognized:
		return SchemaUnknown
	default:
		return SchemaIncompatible
	}
}

// maxMigrationFindings caps the findings per migration kind. The report's
// MigrationsMissing, MigrationsChanged and MigrationsUnrecognized totals
// carry the full counts.
const maxMigrationFindings = 16

// SchemaReport is the result of one schema probe.
type SchemaReport struct {
	// Findings is sorted by kind, then schema, relation, column,
	// privilege and migration, so equal databases give equal reports.
	// Each migration kind holds at most 16 findings.
	Findings []SchemaFinding
	// LedgerRead reports whether the probe read the migration ledger. It
	// is false when the role cannot read it, and the findings say why.
	LedgerRead bool
	// MigrationsExpected is the number of migrations the library embeds.
	MigrationsExpected int
	// MigrationsMissing counts embedded migrations with no ledger row.
	MigrationsMissing int
	// MigrationsChanged counts embedded migrations whose full ledger row has
	// a checksum that is neither current nor an accepted alias.
	MigrationsChanged int
	// MigrationsUnrecognized counts distinct ledger paths that are either
	// newer additive migrations applied under "full"/"deferred" beyond this
	// binary's embedded floor or carry an unrecognized variant outside
	// {"full", "deferred", "incompatible_floor"}. Additive paths under
	// allowed variants do not emit findings; unrecognized variants emit
	// FindingMigrationUnrecognized.
	MigrationsUnrecognized int
}

// Verdict returns incompatible when any finding is incompatible or the
// ledger was not read, unknown when any finding is unknown, and compatible
// otherwise. The zero report is incompatible.
func (r SchemaReport) Verdict() SchemaVerdict {
	verdict := SchemaCompatible
	if !r.LedgerRead {
		return SchemaIncompatible
	}
	for _, f := range r.Findings {
		switch f.Verdict() {
		case SchemaIncompatible:
			return SchemaIncompatible
		case SchemaUnknown:
			verdict = SchemaUnknown
		case SchemaCompatible:
			// No finding kind maps here; listed for exhaustiveness.
		}
	}
	return verdict
}

// ErrSchemaProbeInput marks a ProbeSchema call refused before any SQL: a
// nil db, an empty manifest, a row Grant.Statement would refuse, or a table
// or column the package has no expected shape for.
var ErrSchemaProbeInput = errors.New("schema probe input is invalid")

// schemaProbeGrants is what any probed role needs beyond its manifest:
// USAGE on public and SELECT on the migration ledger columns the probe
// reads.
var schemaProbeGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "eshu_schema_migrations", Privilege: PrivilegeSelect,
		Columns: []string{"checksum_sha256", "path", "variant"},
	},
}

// SchemaProbeGrants returns the rows a role needs, on top of its own
// manifest, for ProbeSchema to read the migration ledger. Every probed role,
// the audit role included, must hold them. The result is a deep copy.
func SchemaProbeGrants() []Grant {
	return cloneGrants(schemaProbeGrants)
}

// ProbeSchema checks, read-only, whether the database db connects to is
// compatible with grants as the role db connects as. It checks that every
// schema, table, sequence, function signature, column and column type the
// rows name exists with its expected shape, that the role holds every
// privilege the rows grant plus SchemaProbeGrants, that every table an
// INSERT row names accepts an insert of only those columns, that the
// migration ledger holds an allowed applied receipt ("full" or "deferred")
// for every minimum required migration the library embeds, no explicit
// incompatible_floor marker names a path this library does not embed, and no
// ledger row carries an unrecognized variant outside {"full", "deferred",
// "incompatible_floor"}. Newer additive migrations applied under "full" or
// "deferred" beyond the embedded set are compatible. Breaking DDL that omits
// an incompatible_floor marker without changing probed shapes or variants is
// governed by expand-and-contract migration discipline and cannot be detected
// from the ledger alone.
//
// The probe runs a small set of fixed SELECT statements in one read-only,
// repeatable-read transaction that it always rolls back. It uses the OID
// forms of the privilege functions, so a role missing a privilege yields a
// finding rather than a permission error, and it reads the ledger only when
// the catalog shows the role can. The sequence statement runs only when a
// row names a sequence, and the function statement once per distinct
// function signature a row names. It logs nothing; the caller bounds ctx.
//
// Input refused before any SQL returns an error matching
// ErrSchemaProbeInput. A driver failure returns an error with fixed text
// whose cause stays reachable through errors.Is and errors.As. A probe that
// ran returns a report and a nil error whatever its verdict.
func ProbeSchema(ctx context.Context, db *sql.DB, grants []Grant) (SchemaReport, error) {
	probed, err := probeInput(db, grants)
	if err != nil {
		return SchemaReport{}, err
	}
	cat, err := readCatalog(ctx, db, probed)
	if err != nil {
		return SchemaReport{}, err
	}
	return evaluate(probed, cat, expectedMigrations()), nil
}

// probeInput validates the caller's rows and returns a copy with
// SchemaProbeGrants appended.
func probeInput(db *sql.DB, grants []Grant) ([]Grant, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: db is nil", ErrSchemaProbeInput)
	}
	if len(grants) == 0 {
		return nil, fmt.Errorf("%w: no grant rows", ErrSchemaProbeInput)
	}
	probed := append(cloneGrants(grants), cloneGrants(schemaProbeGrants)...)
	for i, g := range probed {
		// validate needs a role name; the probe checks the session role.
		if err := g.validate("probe"); err != nil {
			return nil, fmt.Errorf("%w: row %d (%s on %s %q): %v",
				ErrSchemaProbeInput, i, g.Privilege, g.Kind, g.objectName(), err)
		}
		if g.Kind != ObjectTable {
			continue
		}
		for _, c := range g.Columns {
			if _, ok := shapeType(g.Schema, g.Table, c); !ok {
				return nil, fmt.Errorf("%w: row %d: no expected shape for %s.%s(%s)",
					ErrSchemaProbeInput, i, g.Schema, g.Table, c)
			}
		}
	}
	return probed, nil
}
