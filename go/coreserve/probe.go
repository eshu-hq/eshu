// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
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
	// and minimum required migration is present and no incompatible_floor
	// marker exceeds the pinned parent commit's embedded migrations. Newer
	// additive migrations beyond the pinned set are compatible.
	AdminMutationSchemaCompatible = mutation.SchemaCompatible
	// AdminMutationSchemaUnknown means an embedded migration's recorded
	// checksum differs from the expected checksum and accepted aliases.
	AdminMutationSchemaUnknown = mutation.SchemaUnknown
	// AdminMutationSchemaIncompatible means an object, privilege, or
	// required migration is missing, or the ledger carries an explicit
	// incompatible_floor marker above the pinned parent commit.
	AdminMutationSchemaIncompatible = mutation.SchemaIncompatible
)

// AdminMutationIncompatibleFloorVariant is the eshu_schema_migrations.variant
// value that records an explicit breaking-schema floor for rare destructive
// DDL bumps. Any consumer whose embedded migration set does not include the
// marker's path fails closed with AdminMutationFindingIncompatibleFloor.
const AdminMutationIncompatibleFloorVariant = "incompatible_floor"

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
	// AdminMutationFindingIncompatibleFloor is an explicit breaking-schema
	// floor marker in eshu_schema_migrations whose path is not embedded at
	// the pinned parent commit.
	AdminMutationFindingIncompatibleFloor AdminMutationSchemaFindingKind = "incompatible_floor"
	// AdminMutationFindingMigrationChanged is a ledger row whose checksum
	// is neither current nor an accepted alias.
	AdminMutationFindingMigrationChanged = mutation.FindingMigrationChanged
	// AdminMutationFindingMigrationUnrecognized is the legacy finding kind
	// for an unembedded ledger path. Newer additive migrations no longer
	// emit this finding; kept for wire-value stability.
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
// of only those columns, the migration ledger holds every minimum required
// migration embedded at the pinned parent commit, and no explicit
// incompatible_floor marker names an unembedded path. Newer additive
// migrations beyond the pinned parent commit remain compatible.
//
// It runs read-only, repeatable-read transactions that it always rolls back,
// and it logs nothing; the caller bounds ctx. Input refused before any SQL
// returns an error matching ErrAdminMutationSchemaProbeInput. A probe that
// ran returns a report and a nil error whatever its verdict.
func ProbeAdminMutationSchema(ctx context.Context, db *sql.DB, grants []AdminMutationGrant) (AdminMutationSchemaReport, error) {
	report, err := mutation.ProbeSchema(ctx, db, grants)
	if err != nil {
		return AdminMutationSchemaReport{}, err //nolint:wrapcheck // identity forwarder: callers get core's error unchanged (#13259).
	}
	if !report.LedgerRead {
		return report, nil
	}
	floors, err := readIncompatibleFloors(ctx, db)
	if err != nil {
		return AdminMutationSchemaReport{}, err
	}
	return applyFloorCompatibility(report, floors, embeddedMigrationPaths()), nil
}

const (
	// probeIncompatibleFloorQuery reads explicit breaking-schema floor markers
	// alongside whether each path also carries a non-marker applied receipt.
	// Uses only the path and variant columns granted by SchemaProbeGrants.
	probeIncompatibleFloorQuery = `SELECT path, bool_or(variant <> $1)
FROM public.eshu_schema_migrations
WHERE path IN (
	SELECT path FROM public.eshu_schema_migrations WHERE variant = $1
)
GROUP BY path
ORDER BY path`

	maxFloorFindings = 16
)

type incompatibleFloorRow struct {
	path       string
	hasApplied bool
}

var embeddedMigrationPaths = sync.OnceValue(func() map[string]bool {
	defs := migrations.BootstrapDefinitions()
	out := make(map[string]bool, len(defs))
	for _, d := range defs {
		out[d.Path] = true
	}
	return out
})

var floorFindingOrder = []AdminMutationSchemaFindingKind{
	AdminMutationFindingSchemaMissing,
	AdminMutationFindingRelationMissing,
	AdminMutationFindingColumnMissing,
	AdminMutationFindingColumnType,
	AdminMutationFindingColumnRequired,
	AdminMutationFindingPrivilegeMissing,
	AdminMutationFindingMigrationMissing,
	AdminMutationFindingIncompatibleFloor,
	AdminMutationFindingMigrationChanged,
	AdminMutationFindingMigrationUnrecognized,
}

func readIncompatibleFloors(ctx context.Context, db *sql.DB) ([]incompatibleFloorRow, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("schema probe: begin floor check transaction: %w", boundederr.Wrap(err))
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, probeIncompatibleFloorQuery, AdminMutationIncompatibleFloorVariant)
	if err != nil {
		return nil, fmt.Errorf("schema probe: read incompatible floors: %w", boundederr.Wrap(err))
	}
	var out []incompatibleFloorRow
	for rows.Next() {
		var r incompatibleFloorRow
		if err := rows.Scan(&r.path, &r.hasApplied); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("schema probe: scan incompatible floors: %w", boundederr.Wrap(err))
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("schema probe: read incompatible floors: %w", boundederr.Wrap(err))
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("schema probe: read incompatible floors: %w", boundederr.Wrap(err))
	}
	return out, nil
}

// applyFloorCompatibility reconciles a ProbeSchema report to minimum-version
// plus explicit incompatible-floor compatibility. It is idempotent whether the
// pinned parent commit predates or already includes #13259.
func applyFloorCompatibility(
	report AdminMutationSchemaReport,
	floors []incompatibleFloorRow,
	embedded map[string]bool,
) AdminMutationSchemaReport {
	found := make(map[AdminMutationSchemaFinding]struct{}, len(report.Findings))
	hadUnrecognizedFinding := false
	floorCount := 0
	missingCount := 0
	for _, f := range report.Findings {
		if f.Kind == AdminMutationFindingMigrationUnrecognized {
			hadUnrecognizedFinding = true
			continue
		}
		if _, exists := found[f]; exists {
			continue
		}
		found[f] = struct{}{}
		switch f.Kind {
		case AdminMutationFindingIncompatibleFloor:
			floorCount++
		case AdminMutationFindingMigrationMissing:
			missingCount++
		default:
			// Other finding kinds are preserved as-is without cap tracking.
		}
	}

	sortedFloors := slices.Clone(floors)
	slices.SortFunc(sortedFloors, func(a, b incompatibleFloorRow) int {
		return cmp.Compare(a.path, b.path)
	})
	for _, fl := range sortedFloors {
		if fl.path == "" || !embedded[fl.path] {
			f := AdminMutationSchemaFinding{Kind: AdminMutationFindingIncompatibleFloor, Migration: fl.path}
			if _, exists := found[f]; !exists && floorCount < maxFloorFindings {
				found[f] = struct{}{}
				floorCount++
			}
			if !fl.hasApplied && hadUnrecognizedFinding && report.MigrationsUnrecognized > 0 {
				report.MigrationsUnrecognized--
			}
			continue
		}
		if !fl.hasApplied {
			f := AdminMutationSchemaFinding{Kind: AdminMutationFindingMigrationMissing, Migration: fl.path}
			if _, exists := found[f]; !exists {
				report.MigrationsMissing++
				if missingCount < maxFloorFindings {
					found[f] = struct{}{}
					missingCount++
				}
			}
		}
	}

	if len(found) == 0 {
		report.Findings = nil
		return report
	}
	out := make([]AdminMutationSchemaFinding, 0, len(found))
	for f := range found {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b AdminMutationSchemaFinding) int {
		return cmp.Or(
			cmp.Compare(floorKindRank(a.Kind), floorKindRank(b.Kind)),
			cmp.Compare(a.Schema, b.Schema),
			cmp.Compare(a.Relation, b.Relation),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Privilege, b.Privilege),
			cmp.Compare(a.Migration, b.Migration),
			cmp.Compare(a.Expected, b.Expected),
			cmp.Compare(a.Actual, b.Actual),
		)
	})
	report.Findings = out
	return report
}

func floorKindRank(k AdminMutationSchemaFindingKind) int {
	if i := slices.Index(floorFindingOrder, k); i >= 0 {
		return i
	}
	return len(floorFindingOrder)
}
