// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL proof of the admin mutation schema probe: every manifest probes compatible as its own least-privilege role; each removed privilege unit, an altered column type, a renamed column or table, a required column on an inserted table, a missing, changed or unknown ledger row and a renamed ledger each give exactly their finding with no SQL error; a canceled context and eight concurrent probes on a four-connection pool behave; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// probePool opens a pool running as a fresh role that holds exactly
// roleGrants. Open it before a schema change: a column grant needs the
// column to exist.
func (db *liveDatabase) probePool(t *testing.T, roleGrants []mutation.Grant) *sql.DB {
	t.Helper()
	return db.rolePool(t, db.createRole(t, roleGrants), "auto")
}

// probe runs ProbeSchema for manifest on pool and fails on any error.
func (db *liveDatabase) probe(t *testing.T, pool *sql.DB, manifest []mutation.Grant) mutation.SchemaReport {
	t.Helper()
	report, err := mutation.ProbeSchema(db.ctx, pool, manifest)
	if err != nil {
		t.Fatalf("ProbeSchema: %v", err)
	}
	return report
}

// probeAs probes manifest as a fresh role that holds exactly roleGrants.
func (db *liveDatabase) probeAs(t *testing.T, roleGrants, manifest []mutation.Grant) mutation.SchemaReport {
	t.Helper()
	return db.probe(t, db.probePool(t, roleGrants), manifest)
}

// withoutPrivilegeUnit removes one unit from every row that grants the same
// privilege on the same object, so a USAGE row repeated by
// SchemaProbeGrants is removed everywhere.
func withoutPrivilegeUnit(grants []mutation.Grant, target mutation.Grant, column string) []mutation.Grant {
	out := make([]mutation.Grant, 0, len(grants))
	for _, g := range grants {
		g.Columns = slices.Clone(g.Columns)
		if g.Kind == target.Kind && g.Schema == target.Schema && g.Table == target.Table && g.Privilege == target.Privilege {
			if g.Kind == mutation.ObjectSchema {
				continue
			}
			g.Columns = slices.DeleteFunc(g.Columns, func(c string) bool { return c == column })
			if len(g.Columns) == 0 {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

// TestSchemaProbeLive runs the probe as least-privilege roles against one
// bootstrapped database. Subtests run in order and restore what they change.
func TestSchemaProbeLive(t *testing.T) {
	db := openLiveDatabase(t)
	expected := len(migrations.BootstrapDefinitions())
	retire := operationGrants(t, mutation.WorkflowRetireUnclaimed)
	audit := mutation.AuditAppendGrants()
	manifests := map[string][]mutation.Grant{"audit": audit, "collector_failure_read": mutation.CollectorFailureReadGrants()}
	for _, op := range mutation.Operations() {
		manifests[string(op.ID)] = op.Grants
	}
	ledgerPath := migrations.BootstrapDefinitions()[expected-1].Path

	for name, manifest := range manifests {
		t.Run("compatible/"+name, func(t *testing.T) {
			report := db.probeAs(t, probedGrants(manifest), manifest)
			requireFindings(t, report, mutation.SchemaCompatible)
			if !report.LedgerRead || report.MigrationsExpected != expected || report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 0 {
				t.Fatalf("report %+v, want the ledger read with %d migrations and none missing", report, expected)
			}
		})
	}

	for name, manifest := range manifests {
		probed := probedGrants(manifest)
		for _, unit := range columnUnits(probed) {
			g := probed[unit.row]
			t.Run("unit removed/"+name+"/"+unit.label(probed), func(t *testing.T) {
				want := mutation.SchemaFinding{Kind: mutation.FindingPrivilegeMissing, Schema: g.Schema, Privilege: g.Privilege}
				if g.Kind != mutation.ObjectSchema {
					want.Relation, want.Column = g.Table, unit.column
				}
				report := db.probeAs(t, withoutPrivilegeUnit(probed, g, unit.column), manifest)
				requireFindings(t, report, mutation.SchemaIncompatible, want)
			})
		}
	}

	t.Run("role with no grants", func(t *testing.T) {
		report := db.probeAs(t, nil, retire)
		if report.LedgerRead || report.Verdict() != mutation.SchemaIncompatible {
			t.Fatalf("report %+v: want an unread ledger and incompatible", report)
		}
		if n := len(report.Findings); n != len(columnUnits(probedGrants(retire)))-1 {
			t.Fatalf("no-grant role has %d findings, want one per privilege unit: %+v", n, report.Findings)
		}
	})

	t.Run("sequence row", func(t *testing.T) {
		manifest := []mutation.Grant{{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage}, sequenceRow()}
		requireFindings(t, db.probeAs(t, probedGrants(manifest), manifest), mutation.SchemaCompatible)
		requireFindings(t, db.probeAs(t, mutation.SchemaProbeGrants(), manifest), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: epochSequence, Privilege: mutation.PrivilegeUsage,
		})
		// A table is not a sequence, whatever the role holds on it.
		asTable := sequenceRow()
		asTable.Table = ledgerTable
		requireFindings(t, db.probeAs(t, probedGrants(manifest), []mutation.Grant{manifest[0], asTable}), mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingRelationMissing, Schema: "public", Relation: ledgerTable})
	})

	t.Run("table-level grants pass", func(t *testing.T) {
		role := db.createRole(t, nil)
		db.exec(`GRANT USAGE ON SCHEMA public TO "` + role + `"`)
		db.exec(`GRANT SELECT, UPDATE ON workflow_work_items, collector_instances, scanner_advisory_public_registrations,
    scanner_image_target_attempts TO "` + role + `"`)
		db.exec(`GRANT SELECT ON eshu_schema_migrations TO "` + role + `"`)
		report, err := mutation.ProbeSchema(db.ctx, db.rolePool(t, role, "auto"), retire)
		if err != nil {
			t.Fatalf("ProbeSchema: %v", err)
		}
		requireFindings(t, report, mutation.SchemaCompatible)
	})

	// schemaChange applies change as the admin and restores it when the
	// subtest ends.
	schemaChange := func(t *testing.T, change, restore string) {
		t.Helper()
		if _, err := db.admin.ExecContext(db.ctx, change); err != nil {
			t.Fatalf("schema change %q: %v", change, err)
		}
		t.Cleanup(func() {
			if _, err := db.admin.ExecContext(context.Background(), restore); err != nil {
				t.Errorf("restore %q: %v", restore, err)
			}
		})
	}
	retireRole := probedGrants(retire)
	auditRole := probedGrants(audit)

	t.Run("altered column type", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t, `ALTER TABLE collector_instances ALTER COLUMN collector_kind TYPE varchar(64)`,
			`ALTER TABLE collector_instances ALTER COLUMN collector_kind TYPE text`)
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingColumnType, Schema: "public", Relation: "collector_instances", Column: "collector_kind",
			Expected: "pg_catalog.text", Actual: "pg_catalog.varchar/typmod=68",
		})
	})
	t.Run("renamed column", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t, `ALTER TABLE scanner_advisory_public_registrations RENAME COLUMN active TO active_moved`,
			`ALTER TABLE scanner_advisory_public_registrations RENAME COLUMN active_moved TO active`)
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingColumnMissing, Schema: "public", Relation: "scanner_advisory_public_registrations", Column: "active",
		})
	})
	t.Run("renamed table", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t, `ALTER TABLE scanner_image_target_attempts RENAME TO scanner_image_target_attempts_moved`,
			`ALTER TABLE scanner_image_target_attempts_moved RENAME TO scanner_image_target_attempts`)
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingRelationMissing, Schema: "public", Relation: "scanner_image_target_attempts",
		})
	})
	t.Run("required column on the inserted table", func(t *testing.T) {
		pool := db.probePool(t, auditRole)
		schemaChange(t, `ALTER TABLE governance_audit_events ADD COLUMN probe_required text NOT NULL`,
			`ALTER TABLE governance_audit_events DROP COLUMN probe_required`)
		requireFindings(t, db.probe(t, pool, audit), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingColumnRequired, Schema: "public", Relation: "governance_audit_events", Column: "probe_required",
		})
		db.exec(`ALTER TABLE governance_audit_events ALTER COLUMN probe_required SET DEFAULT ''`)
		requireFindings(t, db.probe(t, pool, audit), mutation.SchemaCompatible)
	})
	t.Run("extra nullable column", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t, `ALTER TABLE workflow_work_items ADD COLUMN probe_extra text`,
			`ALTER TABLE workflow_work_items DROP COLUMN probe_extra`)
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaCompatible)
	})

	t.Run("missing migration", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		var variant, checksum string
		var appliedAt time.Time
		if err := db.admin.QueryRowContext(db.ctx,
			`DELETE FROM eshu_schema_migrations WHERE path = $1 RETURNING variant, checksum_sha256, applied_at`, ledgerPath,
		).Scan(&variant, &checksum, &appliedAt); err != nil {
			t.Fatalf("delete latest ledger row: %v", err)
		}
		t.Cleanup(func() {
			db.exec(`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4)`,
				ledgerPath, variant, checksum, appliedAt)
		})
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaIncompatible, mutation.SchemaFinding{Kind: mutation.FindingMigrationMissing, Migration: ledgerPath})
		if report.MigrationsMissing != 1 {
			t.Fatalf("MigrationsMissing = %d, want 1", report.MigrationsMissing)
		}
	})
	t.Run("newer additive migration passes", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		const future = "go/internal/storage/postgres/migrations/999_probe_future_additive.sql"
		schemaChange(t, `INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ('`+future+`', 'full', 'x')`,
			`DELETE FROM eshu_schema_migrations WHERE path = '`+future+`'`)
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaCompatible)
		if report.MigrationsUnrecognized != 1 {
			t.Fatalf("MigrationsUnrecognized = %d, want 1", report.MigrationsUnrecognized)
		}
	})
	t.Run("breaking floor above ceiling fails closed", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		const breaking = "go/internal/storage/postgres/migrations/999_probe_breaking_floor.sql"
		schemaChange(t,
			`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ('`+breaking+`', '`+mutation.IncompatibleFloorVariant+`', 'breaking-ddl')`,
			`DELETE FROM eshu_schema_migrations WHERE path = '`+breaking+`' AND variant = '`+mutation.IncompatibleFloorVariant+`'`)
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaIncompatible, mutation.SchemaFinding{Kind: mutation.FindingIncompatibleFloor, Migration: breaking})
	})
	t.Run("breaking floor satisfied by embedded migration passes", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t,
			`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ('`+ledgerPath+`', '`+mutation.IncompatibleFloorVariant+`', 'breaking-ddl')`,
			`DELETE FROM eshu_schema_migrations WHERE path = '`+ledgerPath+`' AND variant = '`+mutation.IncompatibleFloorVariant+`'`)
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaCompatible)
	})
	t.Run("deferred variant satisfies embedded receipt", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		var variant, checksum string
		var appliedAt time.Time
		if err := db.admin.QueryRowContext(db.ctx,
			`DELETE FROM eshu_schema_migrations WHERE path = $1 RETURNING variant, checksum_sha256, applied_at`, ledgerPath,
		).Scan(&variant, &checksum, &appliedAt); err != nil {
			t.Fatalf("delete latest ledger row: %v", err)
		}
		db.exec(`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'deferred', 'deferred-sha')`, ledgerPath)
		t.Cleanup(func() {
			db.exec(`DELETE FROM eshu_schema_migrations WHERE path = $1 AND variant = 'deferred'`, ledgerPath)
			db.exec(`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4)`,
				ledgerPath, variant, checksum, appliedAt)
		})
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaCompatible)
	})
	t.Run("unknown variant on unembedded path fails closed", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		const bogus = "go/internal/storage/postgres/migrations/999_probe_unknown_variant.sql"
		schemaChange(t,
			`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ('`+bogus+`', 'incompatible_floro', 'x')`,
			`DELETE FROM eshu_schema_migrations WHERE path = '`+bogus+`' AND variant = 'incompatible_floro'`)
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaUnknown, mutation.SchemaFinding{Kind: mutation.FindingMigrationUnrecognized, Migration: bogus})
		if report.MigrationsUnrecognized != 1 {
			t.Fatalf("MigrationsUnrecognized = %d, want 1", report.MigrationsUnrecognized)
		}
	})
	t.Run("unknown variant does not satisfy embedded receipt", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		var variant, checksum string
		var appliedAt time.Time
		if err := db.admin.QueryRowContext(db.ctx,
			`DELETE FROM eshu_schema_migrations WHERE path = $1 RETURNING variant, checksum_sha256, applied_at`, ledgerPath,
		).Scan(&variant, &checksum, &appliedAt); err != nil {
			t.Fatalf("delete latest ledger row: %v", err)
		}
		db.exec(`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'unknown_variant', 'x')`, ledgerPath)
		t.Cleanup(func() {
			db.exec(`DELETE FROM eshu_schema_migrations WHERE path = $1 AND variant = 'unknown_variant'`, ledgerPath)
			db.exec(`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4)`,
				ledgerPath, variant, checksum, appliedAt)
		})
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingMigrationMissing, Migration: ledgerPath},
			mutation.SchemaFinding{Kind: mutation.FindingMigrationUnrecognized, Migration: ledgerPath},
		)
		if report.MigrationsMissing != 1 || report.MigrationsUnrecognized != 1 {
			t.Fatalf("totals missing=%d unrecognized=%d, want 1 each", report.MigrationsMissing, report.MigrationsUnrecognized)
		}
	})
	t.Run("changed migration checksum", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		var checksum string
		if err := db.admin.QueryRowContext(db.ctx,
			`SELECT checksum_sha256 FROM eshu_schema_migrations WHERE path = $1 AND variant = 'full'`, ledgerPath,
		).Scan(&checksum); err != nil {
			t.Fatalf("read latest checksum: %v", err)
		}
		db.exec(`UPDATE eshu_schema_migrations SET checksum_sha256 = 'edited' WHERE path = $1 AND variant = 'full'`, ledgerPath)
		t.Cleanup(func() {
			db.exec(`UPDATE eshu_schema_migrations SET checksum_sha256 = $2 WHERE path = $1 AND variant = 'full'`, ledgerPath, checksum)
		})
		requireFindings(t, db.probe(t, pool, retire), mutation.SchemaUnknown,
			mutation.SchemaFinding{Kind: mutation.FindingMigrationChanged, Migration: ledgerPath})
	})
	t.Run("renamed ledger", func(t *testing.T) {
		pool := db.probePool(t, retireRole)
		schemaChange(t, `ALTER TABLE eshu_schema_migrations RENAME TO eshu_schema_migrations_moved`,
			`ALTER TABLE eshu_schema_migrations_moved RENAME TO eshu_schema_migrations`)
		report := db.probe(t, pool, retire)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingRelationMissing, Schema: "public", Relation: ledgerTable})
		if report.LedgerRead {
			t.Fatal("probe read a ledger that is not there")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		pool := db.rolePool(t, db.createRole(t, retireRole), "auto")
		ctx, cancel := context.WithCancel(db.ctx)
		cancel()
		_, err := mutation.ProbeSchema(ctx, pool, retire)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ProbeSchema with a canceled context = %v, want context.Canceled", err)
		}
		if !strings.HasPrefix(err.Error(), "schema probe: ") || strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("canceled probe text %q is not fixed", err)
		}
	})

	t.Run("concurrent probes on a small pool", func(t *testing.T) {
		pool := db.rolePool(t, db.createRole(t, retireRole), "auto")
		if got := pool.Stats().MaxOpenConnections; got != 4 {
			t.Fatalf("pool allows %d connections, want 4", got)
		}
		reports := make([]mutation.SchemaReport, 8)
		errs := make([]error, len(reports))
		var wg sync.WaitGroup
		for i := range reports {
			wg.Go(func() { reports[i], errs[i] = mutation.ProbeSchema(db.ctx, pool, retire) })
		}
		wg.Wait()
		for i := range reports {
			if errs[i] != nil {
				t.Fatalf("probe %d: %v", i, errs[i])
			}
			if reports[i].Verdict() != mutation.SchemaCompatible || !reflect.DeepEqual(reports[i], reports[0]) {
				t.Fatalf("probe %d report %+v differs from %+v", i, reports[i], reports[0])
			}
		}
		requireIdle(t, pool)
	})
}

// requireIdle fails when a probe left a connection in use, which would mean
// a transaction or result set was not closed.
func requireIdle(t *testing.T, pool *sql.DB) {
	t.Helper()
	if inUse := pool.Stats().InUse; inUse != 0 {
		t.Fatalf("%d connections still in use after the probes", inUse)
	}
}
