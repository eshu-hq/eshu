// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// TestEvaluateMinimumVersionAndIncompatibleFloor proves the four core
// expand-and-contract compatibility outcomes of ProbeSchema's ledger evaluator:
// older DB fails closed, exact DB passes, newer additive DB passes, and a DB
// carrying an incompatible_floor marker above the consumer's embedded ceiling
// fails closed (while a satisfied floor marker passes).
func TestEvaluateMinimumVersionAndIncompatibleFloor(t *testing.T) {
	expected := mutation.ExpectedMigrations()
	if len(expected) < 2 {
		t.Fatalf("need at least 2 embedded migrations, got %d", len(expected))
	}
	last := expected[len(expected)-1]
	grants := probedGrants(mutation.AuditAppendGrants())

	const (
		additiveA = "go/internal/storage/postgres/migrations/998_future_additive_index.sql"
		additiveB = "go/internal/storage/postgres/migrations/999_future_additive_column.sql"
		breakingA = "go/internal/storage/postgres/migrations/995_breaking_drop_column.sql"
		breakingB = "go/internal/storage/postgres/migrations/996_breaking_rewrite.sql"
	)

	t.Run("older DB missing required migration fails closed", func(t *testing.T) {
		cat := compatibleCatalog()
		idx := slices.IndexFunc(cat.Ledger, func(r mutation.LedgerRow) bool { return r.Path == last.Path })
		cat.Ledger = slices.Delete(cat.Ledger, idx, idx+1)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingMigrationMissing, Migration: last.Path})
		if report.MigrationsMissing != 1 {
			t.Fatalf("MigrationsMissing = %d, want 1", report.MigrationsMissing)
		}
	})

	t.Run("exact DB passes", func(t *testing.T) {
		report := mutation.Evaluate(grants, compatibleCatalog(), expected)
		requireFindings(t, report, mutation.SchemaCompatible)
		if report.MigrationsExpected != len(expected) || report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 0 {
			t.Fatalf("unexpected totals: %+v", report)
		}
	})

	t.Run("newer additive DB passes", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger,
			mutation.LedgerRow{Path: additiveA, Variant: "full", Checksum: "aaa"},
			mutation.LedgerRow{Path: additiveB, Variant: "full", Checksum: "bbb"},
		)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaCompatible)
		if report.MigrationsMissing != 0 || report.MigrationsChanged != 0 {
			t.Fatalf("unexpected missing/changed totals: %+v", report)
		}
		if report.MigrationsUnrecognized != 2 {
			t.Fatalf("MigrationsUnrecognized = %d, want 2", report.MigrationsUnrecognized)
		}
	})

	t.Run("breaking floor above consumer ceiling fails closed", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger,
			mutation.LedgerRow{Path: additiveA, Variant: "full", Checksum: "aaa"},
			mutation.LedgerRow{Path: breakingA, Variant: "full", Checksum: "brk"},
			mutation.LedgerRow{Path: breakingA, Variant: mutation.IncompatibleFloorVariant, Checksum: "breaking-ddl"},
		)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingIncompatibleFloor, Migration: breakingA})
		if report.MigrationsUnrecognized != 2 {
			t.Fatalf("MigrationsUnrecognized = %d, want 2 (additiveA and breakingA applied rows)", report.MigrationsUnrecognized)
		}
	})

	t.Run("breaking floor marker alone without full row still fails closed", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger,
			mutation.LedgerRow{Path: breakingB, Variant: mutation.IncompatibleFloorVariant, Checksum: "breaking-ddl"},
		)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingIncompatibleFloor, Migration: breakingB})
		if report.MigrationsUnrecognized != 0 {
			t.Fatalf("MigrationsUnrecognized = %d, want 0 (floor marker is not an applied migration receipt)", report.MigrationsUnrecognized)
		}
	})

	t.Run("empty breaking floor marker fails closed", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger,
			mutation.LedgerRow{Path: "", Variant: mutation.IncompatibleFloorVariant, Checksum: "breaking-ddl"},
		)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingIncompatibleFloor, Migration: ""})
	})

	t.Run("breaking floor satisfied by embedded migration passes", func(t *testing.T) {
		cat := compatibleCatalog()
		cat.Ledger = append(cat.Ledger,
			mutation.LedgerRow{Path: last.Path, Variant: mutation.IncompatibleFloorVariant, Checksum: "breaking-ddl"},
			mutation.LedgerRow{Path: additiveA, Variant: "full", Checksum: "aaa"},
		)
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaCompatible)
		if report.MigrationsUnrecognized != 1 {
			t.Fatalf("MigrationsUnrecognized = %d, want 1", report.MigrationsUnrecognized)
		}
	})

	t.Run("floor marker for embedded migration does not satisfy missing receipt", func(t *testing.T) {
		cat := compatibleCatalog()
		idx := slices.IndexFunc(cat.Ledger, func(r mutation.LedgerRow) bool { return r.Path == last.Path })
		cat.Ledger[idx] = mutation.LedgerRow{Path: last.Path, Variant: mutation.IncompatibleFloorVariant, Checksum: "breaking-ddl"}
		report := mutation.Evaluate(grants, cat, expected)
		requireFindings(t, report, mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingMigrationMissing, Migration: last.Path})
		if report.MigrationsMissing != 1 {
			t.Fatalf("MigrationsMissing = %d, want 1", report.MigrationsMissing)
		}
	})

	t.Run("incompatible floor findings are sorted and capped", func(t *testing.T) {
		const n = 20
		cat := compatibleCatalog()
		for i := n - 1; i >= 0; i-- {
			cat.Ledger = append(cat.Ledger, mutation.LedgerRow{
				Path:     fmt.Sprintf("go/internal/storage/postgres/migrations/%03d_breaking.sql", 900+i),
				Variant:  mutation.IncompatibleFloorVariant,
				Checksum: "breaking-ddl",
			})
		}
		report := mutation.Evaluate(grants, cat, expected)
		if report.Verdict() != mutation.SchemaIncompatible {
			t.Fatalf("verdict = %q, want incompatible", report.Verdict())
		}
		if len(report.Findings) != mutation.MaxMigrationFindings {
			t.Fatalf("findings = %d, want cap %d", len(report.Findings), mutation.MaxMigrationFindings)
		}
		for i, f := range report.Findings {
			wantPath := fmt.Sprintf("go/internal/storage/postgres/migrations/%03d_breaking.sql", 900+i)
			if f.Kind != mutation.FindingIncompatibleFloor || f.Migration != wantPath {
				t.Fatalf("finding %d = %+v, want incompatible_floor %s", i, f, wantPath)
			}
		}
	})
}
