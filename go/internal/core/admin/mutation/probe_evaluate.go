// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"cmp"
	"slices"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

const (
	// fullVariant is the ledger variant of a migration applied as embedded.
	fullVariant = "full"
	// deferredVariant is the ledger variant of a migration applied with
	// deferred search indexes.
	deferredVariant = "deferred"
)

// expectedMigration is one embedded migration as the ledger records it.
type expectedMigration struct {
	Path     string
	Checksum string
}

// expectedMigrations lists every migration this library embeds, in embed
// order, with the checksum the tracked bootstrap records. It is derived from
// the embed, never from a count or a literal path, so a migration added to
// core moves it without a code change here. Callers must not modify it.
var expectedMigrations = sync.OnceValue(func() []expectedMigration {
	defs := migrations.BootstrapDefinitions()
	out := make([]expectedMigration, len(defs))
	for i, d := range defs {
		out[i] = expectedMigration{Path: d.Path, Checksum: migrations.Checksum(d.SQL)}
	}
	return out
})

// findingKindOrder is the sort order of finding kinds: incompatible kinds
// first, in declaration order.
var findingKindOrder = []SchemaFindingKind{
	FindingSchemaMissing, FindingRelationMissing, FindingColumnMissing, FindingColumnType,
	FindingColumnRequired, FindingPrivilegeMissing, FindingMigrationMissing,
	FindingIncompatibleFloor, FindingMigrationChanged, FindingMigrationUnrecognized,
}

// relationKey identifies one table.
type relationKey struct {
	schema, relation string
}

// ledgerReadable reports whether the catalog shows the session role can run
// probeLedgerQuery: USAGE on the schema, and each ledger column present with
// its expected type and readable. readCatalog skips the ledger otherwise, so
// the probe never provokes a permission error; evaluate then reports why.
func ledgerReadable(cat catalog) bool {
	columns := indexColumns(cat.Columns)
	for _, g := range schemaProbeGrants {
		if g.Kind == ObjectSchema {
			if s := cat.Schemas[g.Schema]; !s.Present || !s.Usage {
				return false
			}
			continue
		}
		for _, name := range g.Columns {
			c, ok := columns[shapeKey{g.Schema, g.Table, name}]
			want, _ := shapeType(g.Schema, g.Table, name)
			if !ok || c.Type != want || !holds(c, g.Privilege) {
				return false
			}
		}
	}
	return true
}

// evaluate turns one catalog read into a report for grants (the caller's
// rows plus SchemaProbeGrants) against the expected migrations. It is pure.
func evaluate(grants []Grant, cat catalog, expected []expectedMigration) SchemaReport {
	found := map[SchemaFinding]struct{}{}
	add := func(f SchemaFinding) { found[f] = struct{}{} }

	columns := indexColumns(cat.Columns)
	present := map[relationKey][]catalogColumn{}
	for _, c := range cat.Columns {
		key := relationKey{c.Schema, c.Relation}
		present[key] = append(present[key], c)
	}
	inserted := map[relationKey]map[string]bool{}
	sequences := make(map[relationKey]catalogSequence, len(cat.Sequences))
	for _, s := range cat.Sequences {
		sequences[relationKey{s.Schema, s.Name}] = s
	}
	functions := make(map[relationKey]catalogFunction, len(cat.Functions))
	for _, f := range cat.Functions {
		functions[relationKey{f.Schema, f.Signature}] = f
	}

	for _, g := range grants {
		if g.Kind == ObjectSchema {
			switch s := cat.Schemas[g.Schema]; {
			case !s.Present:
				add(SchemaFinding{Kind: FindingSchemaMissing, Schema: g.Schema})
			case !s.Usage:
				add(SchemaFinding{Kind: FindingPrivilegeMissing, Schema: g.Schema, Privilege: g.Privilege})
			}
			continue
		}
		if g.Kind == ObjectFunction {
			// A function row is checked against the function read only,
			// keyed by its full signature: a table, a sequence, or another
			// overload of the same name is not the named function.
			signature := functionSignature(g)
			switch f, ok := functions[relationKey{g.Schema, signature}]; {
			case !ok:
				add(SchemaFinding{Kind: FindingRelationMissing, Schema: g.Schema, Relation: signature})
			case !f.Execute:
				add(SchemaFinding{Kind: FindingPrivilegeMissing, Schema: g.Schema, Relation: signature, Privilege: g.Privilege})
			}
			continue
		}
		rel := relationKey{g.Schema, g.Table}
		if g.Kind == ObjectSequence {
			// A sequence row is checked against the sequence read only: a
			// table of the same name is not the sequence.
			switch s, ok := sequences[rel]; {
			case !ok:
				add(SchemaFinding{Kind: FindingRelationMissing, Schema: g.Schema, Relation: g.Table})
			case !s.Usage:
				add(SchemaFinding{Kind: FindingPrivilegeMissing, Schema: g.Schema, Relation: g.Table, Privilege: g.Privilege})
			}
			continue
		}
		if _, ok := present[rel]; !ok {
			add(SchemaFinding{Kind: FindingRelationMissing, Schema: g.Schema, Relation: g.Table})
			continue
		}
		if g.Privilege == PrivilegeDelete {
			// A DELETE row names no columns: the table-level answer is on
			// every column the catalog returned for the relation.
			if !present[rel][0].Delete {
				add(SchemaFinding{Kind: FindingPrivilegeMissing, Schema: g.Schema, Relation: g.Table, Privilege: g.Privilege})
			}
			continue
		}
		if g.Privilege == PrivilegeInsert {
			if inserted[rel] == nil {
				inserted[rel] = map[string]bool{}
			}
			for _, name := range g.Columns {
				inserted[rel][name] = true
			}
		}
		for _, name := range g.Columns {
			base := SchemaFinding{Schema: g.Schema, Relation: g.Table, Column: name}
			c, ok := columns[shapeKey{g.Schema, g.Table, name}]
			if !ok {
				base.Kind = FindingColumnMissing
				add(base)
				continue
			}
			if want, _ := shapeType(g.Schema, g.Table, name); c.Type != want {
				typed := base
				typed.Kind, typed.Expected, typed.Actual = FindingColumnType, want, c.Type
				add(typed)
			}
			if !holds(c, g.Privilege) {
				denied := base
				denied.Kind, denied.Privilege = FindingPrivilegeMissing, g.Privilege
				add(denied)
			}
		}
	}
	for rel, names := range inserted {
		for _, c := range present[rel] {
			if c.Required && !names[c.Column] {
				add(SchemaFinding{Kind: FindingColumnRequired, Schema: c.Schema, Relation: c.Relation, Column: c.Column})
			}
		}
	}

	report := SchemaReport{LedgerRead: cat.LedgerRead, MigrationsExpected: len(expected)}
	if cat.LedgerRead {
		for _, f := range evaluateLedger(cat.Ledger, expected, &report) {
			add(f)
		}
	}
	report.Findings = sortedFindings(found)
	return report
}

// evaluateLedger enforces minimum-version migration compatibility, explicit
// breaking-DDL floors, and a closed ledger-variant allowlist. It sets the
// report's missing, changed, and unrecognized totals over the full ledger
// before any cap, and returns at most maxMigrationFindings findings per kind:
// missing and changed in embed order, incompatible-floor markers and
// unrecognized-variant paths in path order.
//
// Only ledger rows whose variant is in the closed applied allowlist
// ("full", "deferred") count as applied migration receipts; a full row must
// carry the current checksum or an accepted alias. Applied paths the library
// does not embed are newer additive migrations: they are counted in
// MigrationsUnrecognized for observability and remain compatible (emitting no
// finding). A row with variant == IncompatibleFloorVariant declares a
// breaking-schema floor: if its path is empty or not embedded by this binary,
// the probe fails closed with FindingIncompatibleFloor (SchemaIncompatible).
// Any row whose variant is outside {"full", "deferred", "incompatible_floor"}
// does not satisfy an applied receipt and fails closed with
// FindingMigrationUnrecognized (SchemaUnknown, or SchemaIncompatible when an
// embedded migration lacks a valid applied receipt).
func evaluateLedger(ledger []ledgerRow, expected []expectedMigration, report *SchemaReport) []SchemaFinding {
	applied := map[string]map[string]string{}
	floors := map[string]struct{}{}
	unknownVariants := map[string]struct{}{}
	for _, r := range ledger {
		switch r.Variant {
		case fullVariant, deferredVariant:
			if applied[r.Path] == nil {
				applied[r.Path] = map[string]string{}
			}
			applied[r.Path][r.Variant] = r.Checksum
		case IncompatibleFloorVariant:
			floors[r.Path] = struct{}{}
		default:
			unknownVariants[r.Path] = struct{}{}
		}
	}
	var missing, incompatibleFloors, changed, unrecognized []SchemaFinding
	embedded := make(map[string]bool, len(expected))
	for _, m := range expected {
		embedded[m.Path] = true
		variants, ok := applied[m.Path]
		if !ok {
			report.MigrationsMissing++
			missing = appendCapped(missing, SchemaFinding{Kind: FindingMigrationMissing, Migration: m.Path})
			continue
		}
		full, ok := variants[fullVariant]
		if ok && full != m.Checksum && !migrations.IsSupersededChecksum(m.Path, fullVariant, full, m.Checksum) {
			report.MigrationsChanged++
			changed = appendCapped(changed, SchemaFinding{Kind: FindingMigrationChanged, Migration: m.Path})
		}
	}
	var floorPaths []string
	for p := range floors {
		if p == "" || !embedded[p] {
			floorPaths = append(floorPaths, p)
		}
	}
	slices.Sort(floorPaths)
	for _, p := range floorPaths {
		incompatibleFloors = appendCapped(incompatibleFloors, SchemaFinding{Kind: FindingIncompatibleFloor, Migration: p})
	}
	var unknownPaths []string
	for p := range unknownVariants {
		unknownPaths = append(unknownPaths, p)
	}
	slices.Sort(unknownPaths)
	for _, p := range unknownPaths {
		unrecognized = appendCapped(unrecognized, SchemaFinding{Kind: FindingMigrationUnrecognized, Migration: p})
	}
	unrecognizedSet := make(map[string]struct{}, len(unknownVariants))
	for p := range applied {
		if !embedded[p] {
			unrecognizedSet[p] = struct{}{}
		}
	}
	for p := range unknownVariants {
		unrecognizedSet[p] = struct{}{}
	}
	report.MigrationsUnrecognized = len(unrecognizedSet)
	return slices.Concat(missing, incompatibleFloors, changed, unrecognized)
}

// appendCapped appends f unless findings already holds the cap.
func appendCapped(findings []SchemaFinding, f SchemaFinding) []SchemaFinding {
	if len(findings) >= maxMigrationFindings {
		return findings
	}
	return append(findings, f)
}

// holds reports whether a catalog column grants privilege to the session
// role. Only column privileges reach here; USAGE is a schema privilege and
// evaluate checks a DELETE row against the relation.
func holds(c catalogColumn, privilege Privilege) bool {
	switch privilege {
	case PrivilegeSelect:
		return c.Select
	case PrivilegeInsert:
		return c.Insert
	case PrivilegeUpdate:
		return c.Update
	default:
		return false
	}
}

// indexColumns keys catalog columns by schema, relation and column.
func indexColumns(columns []catalogColumn) map[shapeKey]catalogColumn {
	index := make(map[shapeKey]catalogColumn, len(columns))
	for _, c := range columns {
		index[shapeKey{c.Schema, c.Relation, c.Column}] = c
	}
	return index
}

// sortedFindings returns the findings in report order.
func sortedFindings(found map[SchemaFinding]struct{}) []SchemaFinding {
	if len(found) == 0 {
		return nil
	}
	out := make([]SchemaFinding, 0, len(found))
	for f := range found {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b SchemaFinding) int {
		return cmp.Or(
			cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)),
			cmp.Compare(a.Schema, b.Schema),
			cmp.Compare(a.Relation, b.Relation),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Privilege, b.Privilege),
			cmp.Compare(a.Migration, b.Migration),
			cmp.Compare(a.Expected, b.Expected),
			cmp.Compare(a.Actual, b.Actual),
		)
	})
	return out
}

// kindRank is a kind's position in findingKindOrder; an unlisted kind sorts
// last.
func kindRank(k SchemaFindingKind) int {
	if i := slices.Index(findingKindOrder, k); i >= 0 {
		return i
	}
	return len(findingKindOrder)
}
