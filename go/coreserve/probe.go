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
	// and minimum required migration is present under an allowed applied
	// variant ("full" or "deferred"), no incompatible_floor marker exceeds
	// the pinned parent commit's embedded migrations, and no ledger row
	// carries a variant outside {"full", "deferred", "incompatible_floor"}.
	// Newer additive migrations beyond the pinned set remain compatible.
	AdminMutationSchemaCompatible = mutation.SchemaCompatible
	// AdminMutationSchemaUnknown means an embedded migration's recorded
	// checksum differs from the expected checksum and accepted aliases, or
	// a ledger row carries an unrecognized variant outside {"full",
	// "deferred", "incompatible_floor"}.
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
	// AdminMutationFindingMigrationUnrecognized is emitted when a ledger
	// row carries an unrecognized variant outside {"full", "deferred",
	// "incompatible_floor"}. Unrecognized variants never satisfy applied
	// receipts and never return AdminMutationSchemaCompatible. Newer
	// additive migrations under "full" or "deferred" do not emit this
	// finding.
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
// of only those columns, the migration ledger holds an allowed applied
// receipt ("full" or "deferred") for every minimum required migration
// embedded at the pinned parent commit, no explicit incompatible_floor marker
// names an unembedded path, and no ledger row carries an unrecognized variant
// outside {"full", "deferred", "incompatible_floor"}. Newer additive
// migrations under "full" or "deferred" beyond the pinned parent commit
// remain compatible. Breaking DDL that omits an incompatible_floor marker
// without altering probed shapes or variants relies on expand-and-contract
// migration discipline and is not detectable from the ledger alone.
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
	nonApplied, err := readNonAppliedLedgerRows(ctx, db)
	if err != nil {
		return AdminMutationSchemaReport{}, err
	}
	return applyFloorCompatibility(report, nonApplied, embeddedMigrationPaths()), nil
}

const (
	probeFullVariant     = "full"
	probeDeferredVariant = "deferred"

	// probeNonAppliedLedgerQuery reads every path carrying any variant outside
	// the closed applied allowlist ("full", "deferred"), summarizing whether
	// that path also has an allowed applied receipt, an incompatible_floor
	// marker, or an unrecognized variant. Uses only the path and variant
	// columns already granted by SchemaProbeGrants.
	probeNonAppliedLedgerQuery = `SELECT path,
       bool_or(variant IN ($1, $2)),
       bool_or(variant = $3),
       bool_or(variant NOT IN ($1, $2, $3))
FROM public.eshu_schema_migrations
WHERE path IN (
	SELECT path FROM public.eshu_schema_migrations WHERE variant NOT IN ($1, $2)
)
GROUP BY path
ORDER BY path`

	maxFloorFindings = 16
)

type ledgerVariantRow struct {
	path              string
	hasApplied        bool
	hasFloor          bool
	hasUnknownVariant bool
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

func readNonAppliedLedgerRows(ctx context.Context, db *sql.DB) ([]ledgerVariantRow, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("schema probe: begin floor check transaction: %w", boundederr.Wrap(err))
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(
		ctx,
		probeNonAppliedLedgerQuery,
		probeFullVariant,
		probeDeferredVariant,
		AdminMutationIncompatibleFloorVariant,
	)
	if err != nil {
		return nil, fmt.Errorf("schema probe: read incompatible floors: %w", boundederr.Wrap(err))
	}
	var out []ledgerVariantRow
	for rows.Next() {
		var r ledgerVariantRow
		if err := rows.Scan(&r.path, &r.hasApplied, &r.hasFloor, &r.hasUnknownVariant); err != nil {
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
// compatibility, explicit incompatible-floor markers, and closed-allowlist
// ledger variant validation. It is idempotent whether the pinned parent commit
// predates or already includes #13259.
func applyFloorCompatibility(
	report AdminMutationSchemaReport,
	rows []ledgerVariantRow,
	embedded map[string]bool,
) AdminMutationSchemaReport {
	found := make(map[AdminMutationSchemaFinding]struct{}, len(report.Findings))
	parentUnrecognized := map[string]bool{}
	floorCount := 0
	missingCount := 0
	unrecognizedCount := 0
	for _, f := range report.Findings {
		if f.Kind == AdminMutationFindingMigrationUnrecognized {
			parentUnrecognized[f.Migration] = true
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

	sortedRows := slices.Clone(rows)
	slices.SortFunc(sortedRows, func(a, b ledgerVariantRow) int {
		return cmp.Compare(a.path, b.path)
	})
	for _, r := range sortedRows {
		if r.hasFloor {
			if r.path == "" || !embedded[r.path] {
				f := AdminMutationSchemaFinding{Kind: AdminMutationFindingIncompatibleFloor, Migration: r.path}
				if _, exists := found[f]; !exists && floorCount < maxFloorFindings {
					found[f] = struct{}{}
					floorCount++
				}
				if !r.hasApplied && !r.hasUnknownVariant && parentUnrecognized[r.path] && report.MigrationsUnrecognized > 0 {
					report.MigrationsUnrecognized--
				}
			}
		}
		if embedded[r.path] && !r.hasApplied {
			f := AdminMutationSchemaFinding{Kind: AdminMutationFindingMigrationMissing, Migration: r.path}
			if _, exists := found[f]; !exists {
				report.MigrationsMissing++
				if missingCount < maxFloorFindings {
					found[f] = struct{}{}
					missingCount++
				}
			}
		}
		if r.hasUnknownVariant {
			f := AdminMutationSchemaFinding{Kind: AdminMutationFindingMigrationUnrecognized, Migration: r.path}
			if _, exists := found[f]; !exists && unrecognizedCount < maxFloorFindings {
				found[f] = struct{}{}
				unrecognizedCount++
			}
			if embedded[r.path] && !parentUnrecognized[r.path] {
				report.MigrationsUnrecognized++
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
