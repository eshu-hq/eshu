// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

const ledgerTable = "eshu_schema_migrations"

// probedGrants is what ProbeSchema checks for a manifest: its rows plus
// SchemaProbeGrants.
func probedGrants(grants []mutation.Grant) []mutation.Grant {
	return append(slices.Clone(grants), mutation.SchemaProbeGrants()...)
}

// compatibleCatalog is a catalog read that matches every shape, grants every
// privilege, and holds a full ledger row for every embedded migration.
func compatibleCatalog() mutation.Catalog {
	cat := mutation.Catalog{
		Schemas:    map[string]mutation.SchemaState{"public": {Present: true, Usage: true}},
		Sequences:  []mutation.CatalogSequence{{Schema: "public", Name: epochSequence, Usage: true}},
		LedgerRead: true,
	}
	for _, s := range mutation.RelationShapes() {
		cat.Columns = append(cat.Columns, mutation.CatalogColumn{
			Schema: s.Schema, Relation: s.Relation, Column: s.Column, Type: s.Type,
			Select: true, Insert: true, Update: true, Delete: true,
		})
	}
	for _, m := range mutation.ExpectedMigrations() {
		cat.Ledger = append(cat.Ledger, mutation.LedgerRow{Path: m.Path, Variant: "full", Checksum: m.Checksum})
	}
	return cat
}

// editColumn applies edit to one catalog column, failing when it is absent.
func editColumn(t *testing.T, cat *mutation.Catalog, relation, column string, edit func(*mutation.CatalogColumn)) {
	t.Helper()
	for i := range cat.Columns {
		if cat.Columns[i].Relation == relation && cat.Columns[i].Column == column {
			edit(&cat.Columns[i])
			return
		}
	}
	t.Fatalf("catalog has no %s(%s)", relation, column)
}

// dropColumns removes catalog columns that match.
func dropColumns(cat *mutation.Catalog, match func(mutation.CatalogColumn) bool) {
	cat.Columns = slices.DeleteFunc(slices.Clone(cat.Columns), match)
}

func retireGrants(t *testing.T) []mutation.Grant {
	return operationGrants(t, mutation.WorkflowRetireUnclaimed)
}

// requireFindings fails unless the report holds exactly want, in order.
func requireFindings(t *testing.T, report mutation.SchemaReport, verdict mutation.SchemaVerdict, want ...mutation.SchemaFinding) {
	t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(report.Findings, want) {
		t.Fatalf("findings:\n got  %+v\n want %+v", report.Findings, want)
	}
	if got := report.Verdict(); got != verdict {
		t.Fatalf("verdict = %q, want %q", got, verdict)
	}
}

func TestEvaluateCompatibleManifests(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	manifests := map[string][]mutation.Grant{"audit": mutation.AuditAppendGrants(), "collector_failure_read": mutation.CollectorFailureReadGrants()}
	for _, op := range mutation.Operations() {
		manifests[string(op.ID)] = op.Grants
	}
	for name, grants := range manifests {
		report := mutation.Evaluate(probedGrants(grants), compatibleCatalog(), expected)
		requireFindings(t, report, mutation.SchemaCompatible)
		if !report.LedgerRead || report.MigrationsExpected != len(expected) || report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 0 {
			t.Fatalf("%s: totals %+v, want ledger read with %d expected and nothing missing", name, report, len(expected))
		}
	}
	if len(expected) == 0 {
		t.Fatal("no embedded migrations: the ledger rule would pass vacuously")
	}
}

func TestEvaluateObjectFindings(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	for _, tc := range []struct {
		name    string
		edit    func(*testing.T, *mutation.Catalog)
		verdict mutation.SchemaVerdict
		want    []mutation.SchemaFinding
	}{
		{
			name: "schema missing",
			edit: func(_ *testing.T, cat *mutation.Catalog) {
				cat.Schemas = map[string]mutation.SchemaState{}
				cat.LedgerRead, cat.Ledger = false, nil
			},
			verdict: mutation.SchemaIncompatible,
			want:    []mutation.SchemaFinding{{Kind: mutation.FindingSchemaMissing, Schema: "public"}},
		},
		{
			name: "schema usage missing",
			edit: func(_ *testing.T, cat *mutation.Catalog) {
				cat.Schemas["public"] = mutation.SchemaState{Present: true}
				cat.LedgerRead, cat.Ledger = false, nil
			},
			verdict: mutation.SchemaIncompatible,
			want:    []mutation.SchemaFinding{{Kind: mutation.FindingPrivilegeMissing, Schema: "public", Privilege: mutation.PrivilegeUsage}},
		},
		{
			name: "relation missing reported once",
			edit: func(_ *testing.T, cat *mutation.Catalog) {
				dropColumns(cat, func(c mutation.CatalogColumn) bool { return c.Relation == "scanner_image_target_attempts" })
			},
			verdict: mutation.SchemaIncompatible,
			want:    []mutation.SchemaFinding{{Kind: mutation.FindingRelationMissing, Schema: "public", Relation: "scanner_image_target_attempts"}},
		},
		{
			name: "column missing deduplicated across SELECT and UPDATE rows",
			edit: func(_ *testing.T, cat *mutation.Catalog) {
				dropColumns(cat, func(c mutation.CatalogColumn) bool {
					return c.Relation == "workflow_work_items" && c.Column == "status"
				})
			},
			verdict: mutation.SchemaIncompatible,
			want: []mutation.SchemaFinding{{
				Kind: mutation.FindingColumnMissing, Schema: "public", Relation: "workflow_work_items", Column: "status",
			}},
		},
		{
			name: "column type deduplicated across SELECT and UPDATE rows",
			edit: func(t *testing.T, cat *mutation.Catalog) {
				editColumn(t, cat, "workflow_work_items", "updated_at", func(c *mutation.CatalogColumn) { c.Type = "pg_catalog.timestamp" })
			},
			verdict: mutation.SchemaIncompatible,
			want: []mutation.SchemaFinding{{
				Kind: mutation.FindingColumnType, Schema: "public", Relation: "workflow_work_items", Column: "updated_at",
				Expected: "pg_catalog.timestamptz", Actual: "pg_catalog.timestamp",
			}},
		},
		{
			name: "only the missing privilege of a column",
			edit: func(t *testing.T, cat *mutation.Catalog) {
				editColumn(t, cat, "workflow_work_items", "status", func(c *mutation.CatalogColumn) { c.Update = false })
			},
			verdict: mutation.SchemaIncompatible,
			want: []mutation.SchemaFinding{{
				Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: "workflow_work_items", Column: "status",
				Privilege: mutation.PrivilegeUpdate,
			}},
		},
		{
			name: "an unheld privilege (a NULL answer) and an ungranted one are both missing",
			edit: func(t *testing.T, cat *mutation.Catalog) {
				editColumn(t, cat, "collector_instances", "enabled", func(c *mutation.CatalogColumn) {
					*c = mutation.CatalogColumn{Schema: c.Schema, Relation: c.Relation, Column: c.Column, Type: c.Type}
				})
			},
			verdict: mutation.SchemaIncompatible,
			want: []mutation.SchemaFinding{{
				Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: "collector_instances", Column: "enabled",
				Privilege: mutation.PrivilegeSelect,
			}},
		},
		{
			name: "extra columns and privileges are ignored",
			edit: func(_ *testing.T, cat *mutation.Catalog) {
				cat.Columns = append(cat.Columns,
					mutation.CatalogColumn{Schema: "public", Relation: "workflow_work_items", Column: "brand_new", Type: "pg_catalog.text"},
					mutation.CatalogColumn{Schema: "public", Relation: "workflow_work_items", Column: "brand_new_required", Type: "pg_catalog.text", Required: true},
				)
			},
			verdict: mutation.SchemaCompatible,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := compatibleCatalog()
			tc.edit(t, &cat)
			requireFindings(t, mutation.Evaluate(probedGrants(retireGrants(t)), cat, expected), tc.verdict, tc.want...)
		})
	}
}

func TestEvaluateColumnRequiredOnlyForInsertRows(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	required := mutation.CatalogColumn{Schema: "public", Relation: "governance_audit_events", Column: "new_required", Type: "pg_catalog.text", Required: true}

	cat := compatibleCatalog()
	cat.Columns = append(cat.Columns, required)
	requireFindings(t, mutation.Evaluate(probedGrants(mutation.AuditAppendGrants()), cat, expected), mutation.SchemaIncompatible,
		mutation.SchemaFinding{Kind: mutation.FindingColumnRequired, Schema: "public", Relation: "governance_audit_events", Column: "new_required"})

	defaulted := required
	defaulted.Required = false
	cat = compatibleCatalog()
	cat.Columns = append(cat.Columns, defaulted)
	requireFindings(t, mutation.Evaluate(probedGrants(mutation.AuditAppendGrants()), cat, expected), mutation.SchemaCompatible)

	// The retire role updates but never inserts, so a required column on a
	// table it touches is no finding.
	onUpdated := required
	onUpdated.Relation = "workflow_work_items"
	cat = compatibleCatalog()
	cat.Columns = append(cat.Columns, onUpdated)
	requireFindings(t, mutation.Evaluate(probedGrants(retireGrants(t)), cat, expected), mutation.SchemaCompatible)
}

// TestEvaluateEveryPrivilegeUnit removes each privilege unit of every
// manifest from the catalog in turn and expects exactly that finding, so
// every Privilege constant a manifest uses is checked.
func TestEvaluateEveryPrivilegeUnit(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	manifests := [][]mutation.Grant{mutation.AuditAppendGrants(), mutation.CollectorFailureReadGrants()}
	for _, op := range mutation.Operations() {
		manifests = append(manifests, op.Grants)
	}
	seen := map[mutation.Privilege]bool{}
	for _, grants := range manifests {
		probed := probedGrants(grants)
		for _, unit := range columnUnits(probed) {
			g := probed[unit.row]
			seen[g.Privilege] = true
			t.Run(unit.label(probed), func(t *testing.T) {
				cat := compatibleCatalog()
				want := mutation.SchemaFinding{Kind: mutation.FindingPrivilegeMissing, Schema: g.Schema, Privilege: g.Privilege}
				switch {
				case g.Kind == mutation.ObjectSchema:
					cat.Schemas[g.Schema] = mutation.SchemaState{Present: true}
				case g.Kind == mutation.ObjectSequence:
					want.Relation = g.Table
					cat.Sequences = []mutation.CatalogSequence{{Schema: g.Schema, Name: g.Table}}
				case g.Privilege == mutation.PrivilegeDelete:
					want.Relation = g.Table
					revokeTableDelete(&cat, g.Table)
				default:
					want.Relation, want.Column = g.Table, unit.column
					editColumn(t, &cat, g.Table, unit.column, func(c *mutation.CatalogColumn) {
						switch g.Privilege {
						case mutation.PrivilegeSelect:
							c.Select = false
						case mutation.PrivilegeInsert:
							c.Insert = false
						case mutation.PrivilegeUpdate:
							c.Update = false
						default:
							t.Fatalf("no catalog flag for privilege %q", g.Privilege)
						}
					})
				}
				readable := mutation.LedgerReadable(cat)
				cat.LedgerRead = readable
				if !readable {
					cat.Ledger = nil
				}
				report := mutation.Evaluate(probed, cat, expected)
				requireFindings(t, report, mutation.SchemaIncompatible, want)
			})
		}
	}
	for _, p := range []mutation.Privilege{
		mutation.PrivilegeUsage, mutation.PrivilegeSelect, mutation.PrivilegeInsert, mutation.PrivilegeUpdate, mutation.PrivilegeDelete,
	} {
		if !seen[p] {
			t.Errorf("no manifest unit exercises privilege %s", p)
		}
	}
}

// TestLedgerUnreadableIsIncompatible proves each condition that keeps the
// probe from reading the ledger also leaves an incompatible finding naming
// it.
func TestLedgerUnreadableIsIncompatible(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	if !mutation.LedgerReadable(compatibleCatalog()) {
		t.Fatal("a compatible catalog must make the ledger readable")
	}
	for name, edit := range map[string]func(*testing.T, *mutation.Catalog){
		"no schema": func(_ *testing.T, c *mutation.Catalog) { delete(c.Schemas, "public") },
		"no usage":  func(_ *testing.T, c *mutation.Catalog) { c.Schemas["public"] = mutation.SchemaState{Present: true} },
		"no relation": func(_ *testing.T, c *mutation.Catalog) {
			dropColumns(c, func(x mutation.CatalogColumn) bool { return x.Relation == ledgerTable })
		},
		"no column": func(_ *testing.T, c *mutation.Catalog) {
			dropColumns(c, func(x mutation.CatalogColumn) bool { return x.Relation == ledgerTable && x.Column == "variant" })
		},
		"wrong type": func(t *testing.T, c *mutation.Catalog) {
			editColumn(t, c, ledgerTable, "path", func(x *mutation.CatalogColumn) { x.Type = "pg_catalog.int4" })
		},
		"no select": func(t *testing.T, c *mutation.Catalog) {
			editColumn(t, c, ledgerTable, "checksum_sha256", func(x *mutation.CatalogColumn) { x.Select = false })
		},
	} {
		t.Run(name, func(t *testing.T) {
			cat := compatibleCatalog()
			edit(t, &cat)
			if mutation.LedgerReadable(cat) {
				t.Fatal("ledger reads as readable")
			}
			cat.LedgerRead, cat.Ledger = false, nil
			report := mutation.Evaluate(probedGrants(mutation.AuditAppendGrants()), cat, expected)
			if report.LedgerRead || report.Verdict() != mutation.SchemaIncompatible {
				t.Fatalf("report %+v: want an unread ledger and an incompatible verdict", report)
			}
			if !slices.ContainsFunc(report.Findings, func(f mutation.SchemaFinding) bool { return f.Verdict() == mutation.SchemaIncompatible }) {
				t.Fatalf("no incompatible finding explains the unread ledger: %+v", report.Findings)
			}
		})
	}
}

func TestEvaluateLedger(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	last := expected[len(expected)-1]
	grants := probedGrants(mutation.AuditAppendGrants())
	ledgerIndex := func(t *testing.T, cat *mutation.Catalog, path string) int {
		t.Helper()
		i := slices.IndexFunc(cat.Ledger, func(r mutation.LedgerRow) bool { return r.Path == path })
		if i < 0 {
			t.Fatalf("ledger has no row for %s", path)
		}
		return i
	}

	t.Run("missing migration", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = slices.Delete(cat.Ledger, ledgerIndex(t, &cat, last.Path), ledgerIndex(t, &cat, last.Path)+1)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible, mutation.SchemaFinding{Kind: mutation.FindingMigrationMissing, Migration: last.Path})
		if report.MigrationsMissing != 1 {
			t.Fatalf("MigrationsMissing = %d, want 1", report.MigrationsMissing)
		}
	})
	t.Run("non-full variant only counts as applied", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger[ledgerIndex(t, &cat, last.Path)] = mutation.LedgerRow{Path: last.Path, Variant: "deferred", Checksum: "other"}
		requireFindings(t, mutation.Evaluate(grants, cat, expected), mutation.SchemaCompatible)
	})
	t.Run("changed full checksum is unknown", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger[ledgerIndex(t, &cat, last.Path)].Checksum = "edited"
		requireFindings(t, mutation.Evaluate(grants, cat, expected), mutation.SchemaUnknown,
			mutation.SchemaFinding{Kind: mutation.FindingMigrationChanged, Migration: last.Path})
	})
	t.Run("superseded checksum alias is accepted", func(t *testing.T) {
		const path = "go/internal/storage/postgres/migrations/093_cross_scope_completion_queue.sql"
		const alias = "6cdb3e58545d3cbf13649402549ee7c1e577f99666bc2a5e0e87c1b9d0735e50"
		cat := compatibleCatalog()
		i := ledgerIndex(t, &cat, path)
		if !migrations.IsSupersededChecksum(path, "full", alias, cat.Ledger[i].Checksum) {
			t.Fatalf("fixture alias is no longer accepted for %s; pick a current entry of the alias table", path)
		}
		cat.Ledger[i].Checksum = alias
		requireFindings(t, mutation.Evaluate(grants, cat, expected), mutation.SchemaCompatible)
	})
	t.Run("newer additive path is compatible", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger, mutation.LedgerRow{Path: "go/internal/storage/postgres/migrations/999_future.sql", Variant: "full", Checksum: "x"})
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaCompatible)
		if report.MigrationsUnrecognized != 1 {
			t.Fatalf("MigrationsUnrecognized = %d, want 1", report.MigrationsUnrecognized)
		}
	})
	t.Run("caps missing and floor findings per kind and keeps full totals", func(t *testing.T) {
		const n = 20
		cat := compatibleCatalog()
		cat.Ledger = cat.Ledger[n:]
		for i := range n {
			cat.Ledger = append(cat.Ledger,
				mutation.LedgerRow{Path: fmt.Sprintf("future/%03d.sql", i), Variant: "full", Checksum: "x"},
				mutation.LedgerRow{Path: fmt.Sprintf("breaking/%03d.sql", i), Variant: mutation.IncompatibleFloorVariant, Checksum: "brk"},
			)
		}
		report := mutation.Evaluate(grants, cat, expected)
		if report.MigrationsMissing != n || report.MigrationsUnrecognized != n {
			t.Fatalf("totals missing=%d unrecognized=%d, want %d each", report.MigrationsMissing, report.MigrationsUnrecognized, n)
		}
		var missing, floors []string
		for _, f := range report.Findings {
			switch f.Kind {
			case mutation.FindingMigrationMissing:
				missing = append(missing, f.Migration)
			case mutation.FindingIncompatibleFloor:
				floors = append(floors, f.Migration)
			}
		}
		if len(missing) != mutation.MaxMigrationFindings || len(floors) != mutation.MaxMigrationFindings {
			t.Fatalf("findings missing=%d floors=%d, want %d each", len(missing), len(floors), mutation.MaxMigrationFindings)
		}
		for i := range missing {
			if missing[i] != expected[i].Path {
				t.Fatalf("missing finding %d = %s, want embed order %s", i, missing[i], expected[i].Path)
			}
		}
		if report.Verdict() != mutation.SchemaIncompatible {
			t.Fatalf("verdict = %q, want incompatible", report.Verdict())
		}
	})
}

func TestEvaluateLedgerCapsChangedFindingsAndKeepsFullTotal(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	const n = 20
	if len(expected) <= n {
		t.Fatalf("fixture needs more than %d embedded migrations, have %d", n, len(expected))
	}
	cat := compatibleCatalog()
	changed := map[string]bool{}
	for i := range cat.Ledger {
		if i < n && cat.Ledger[i].Variant == "full" {
			cat.Ledger[i].Checksum = "edited"
			changed[cat.Ledger[i].Path] = true
		}
	}
	if len(changed) != n {
		t.Fatalf("fixture changed %d checksums, want %d", len(changed), n)
	}
	report := mutation.Evaluate(probedGrants(mutation.AuditAppendGrants()), cat, expected)
	if report.MigrationsChanged != n {
		t.Fatalf("MigrationsChanged = %d, want the full total %d", report.MigrationsChanged, n)
	}
	got := 0
	for _, f := range report.Findings {
		if f.Kind == mutation.FindingMigrationChanged {
			got++
		}
	}
	if got != mutation.MaxMigrationFindings {
		t.Fatalf("changed findings = %d, want the cap %d", got, mutation.MaxMigrationFindings)
	}
	if report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 0 {
		t.Fatalf("totals missing=%d unrecognized=%d, want 0 each", report.MigrationsMissing, report.MigrationsUnrecognized)
	}
	if report.Verdict() != mutation.SchemaUnknown {
		t.Fatalf("verdict = %q, want unknown", report.Verdict())
	}
}

func TestEvaluateIsDeterministic(t *testing.T) {
	cat := compatibleCatalog()
	dropColumns(&cat, func(c mutation.CatalogColumn) bool { return c.Relation == "collector_instances" })
	editColumn(t, &cat, "workflow_work_items", "status", func(c *mutation.CatalogColumn) { c.Select, c.Update = false, false })
	editColumn(t, &cat, "workflow_work_items", "attempt_count", func(c *mutation.CatalogColumn) { c.Type = "pg_catalog.int8" })
	cat.Ledger = append(cat.Ledger,
		mutation.LedgerRow{Path: "future/b.sql", Variant: mutation.IncompatibleFloorVariant, Checksum: "brk"},
		mutation.LedgerRow{Path: "future/a.sql", Variant: mutation.IncompatibleFloorVariant, Checksum: "brk"},
	)
	first := mutation.Evaluate(probedGrants(retireGrants(t)), cat, mutation.ExpectedMigrations())
	for range 20 {
		again := mutation.Evaluate(probedGrants(retireGrants(t)), cat, mutation.ExpectedMigrations())
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("reports differ:\n%+v\n%+v", first, again)
		}
	}
	kinds := []mutation.SchemaFindingKind{}
	for _, f := range first.Findings {
		kinds = append(kinds, f.Kind)
	}
	want := []mutation.SchemaFindingKind{
		mutation.FindingRelationMissing, mutation.FindingColumnType, mutation.FindingPrivilegeMissing,
		mutation.FindingPrivilegeMissing, mutation.FindingIncompatibleFloor, mutation.FindingIncompatibleFloor,
	}
	if !slices.Equal(kinds, want) {
		t.Fatalf("finding kinds in order %v, want %v", kinds, want)
	}
	if first.Findings[4].Migration != "future/a.sql" {
		t.Fatalf("incompatible floor paths are not sorted: %+v", first.Findings[4:])
	}
}
