// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestReadmeDocumentsExpandAndContractCompatibility ensures go/coreserve/README.md
// (enrolled in specs/ci-docs-lockstep-paths.txt) stays aligned with go.mod's
// pinned parent pseudo-version and documents expand-and-contract minimum-version
// compatibility plus the explicit incompatible_floor marker without asserting
// exact migration row counts.
func TestReadmeDocumentsExpandAndContractCompatibility(t *testing.T) {
	goModRaw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	wantPin, err := standaloneParentPseudoVersion(string(goModRaw))
	if err != nil {
		t.Fatal(err)
	}
	readmeRaw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	if err := checkReadmeCompatibilityContract(string(readmeRaw), wantPin); err != nil {
		t.Fatal(err)
	}

	const validReadme = `## Expand-and-contract migration compatibility

ProbeAdminMutationSchema enforces minimum-version compatibility and fails closed
on any unembedded incompatible_floor marker.

## Versioning

1. This module's parent require pins main commit ` + "`9f4dc03f254b`" + `
   (` + "`v0.0.0-20261207234405-9f4dc03f254b`" + `).
`
	cases := []struct {
		name    string
		readme  string
		wantErr bool
	}{
		{"valid expand-and-contract README", validReadme, false},
		{"missing expand-and-contract section", strings.Replace(validReadme, "## Expand-and-contract migration compatibility", "## Other", 1), true},
		{"missing incompatible_floor marker doc", strings.Replace(validReadme, "incompatible_floor", "other", 1), true},
		{"stale Versioning pin rejected", strings.Replace(validReadme, "v0.0.0-20261207234405-9f4dc03f254b", "v0.0.0-20261207193737-b0ace498de8c", 1), true},
		{"stale Versioning commit rejected", strings.Replace(validReadme, "pins main commit `9f4dc03f254b`", "pins main commit `b0ace498de8c`", 1), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkReadmeCompatibilityContract(tc.readme, "v0.0.0-20261207234405-9f4dc03f254b")
			if (err != nil) != tc.wantErr {
				t.Fatalf("%q: err=%v wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func checkReadmeCompatibilityContract(readmeText, wantPin string) error {
	const compatHeader = "## Expand-and-contract migration compatibility"
	if n := strings.Count(readmeText, compatHeader); n != 1 {
		return fmt.Errorf("README.md has %d %q headings, want 1", n, compatHeader)
	}
	_, compatSec, _ := strings.Cut(readmeText, compatHeader)
	if nextSec, _, ok := strings.Cut(compatSec, "\n## "); ok {
		compatSec = nextSec
	}
	if !strings.Contains(compatSec, coreserve.AdminMutationIncompatibleFloorVariant) {
		return fmt.Errorf("README.md %q section missing %q marker documentation", compatHeader, coreserve.AdminMutationIncompatibleFloorVariant)
	}

	const verHeader = "## Versioning"
	if n := strings.Count(readmeText, verHeader); n != 1 {
		return fmt.Errorf("README.md has %d %q headings, want 1", n, verHeader)
	}
	_, verSec, _ := strings.Cut(readmeText, verHeader)
	if nextSec, _, ok := strings.Cut(verSec, "\n## "); ok {
		verSec = nextSec
	}
	wantSHA := wantPin[strings.LastIndex(wantPin, "-")+1:]
	wantPinPhrase := fmt.Sprintf("pins main commit `%s`", wantSHA)
	if !strings.Contains(verSec, wantPinPhrase) {
		return fmt.Errorf("README.md Versioning section missing %q", wantPinPhrase)
	}
	if !strings.Contains(verSec, fmt.Sprintf("(`%s`)", wantPin)) {
		return fmt.Errorf("README.md Versioning section missing parent pseudo-version (`%s`)", wantPin)
	}
	return nil
}

// TestProbeAdminMutationSchemaCompatibilityLive proves ProbeAdminMutationSchema
// against a live PostgreSQL 18 database bootstrapped at the pinned parent
// commit across all four expand-and-contract migration states:
//   - exact DB passes
//   - older DB (missing required migration) fails closed
//   - newer additive DB (extra newer additive migrations) passes
//   - breaking-floor DB (incompatible_floor marker above ceiling) fails closed
//   - breaking-floor DB satisfied by an embedded migration passes
func TestProbeAdminMutationSchemaCompatibilityLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	grants := coreserve.GovernanceAuditAppendGrants()
	pool := c.rolePool(t, grants)

	var (
		latestPath     string
		latestVariant  string
		latestChecksum string
		latestApplied  time.Time
	)
	if err := c.admin.QueryRowContext(ctx,
		`SELECT path, variant, checksum_sha256, applied_at
FROM public.eshu_schema_migrations
WHERE variant = 'full'
ORDER BY path DESC
LIMIT 1`,
	).Scan(&latestPath, &latestVariant, &latestChecksum, &latestApplied); err != nil {
		t.Fatalf("read latest applied migration: %v", err)
	}

	t.Run("exact DB passes", func(t *testing.T) {
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaCompatible)
		if !report.LedgerRead || report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 0 || len(report.Findings) != 0 {
			t.Fatalf("exact DB report = %+v; want clean compatible report", report)
		}
	})

	t.Run("older DB missing required migration fails closed", func(t *testing.T) {
		if _, err := c.admin.ExecContext(ctx,
			`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = $2`,
			latestPath, latestVariant,
		); err != nil {
			t.Fatalf("delete required migration row: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4) ON CONFLICT (path, variant) DO NOTHING`,
				latestPath, latestVariant, latestChecksum, latestApplied,
			); err != nil {
				t.Errorf("restore required migration row: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaIncompatible)
		if !hasFinding(report, coreserve.AdminMutationFindingMigrationMissing) || report.MigrationsMissing != 1 {
			t.Fatalf("older DB report = %+v; want 1 migration_missing finding", report)
		}
	})

	t.Run("newer additive DB passes", func(t *testing.T) {
		const (
			additive1 = "go/internal/storage/postgres/migrations/998_coreserve_probe_additive_1.sql"
			additive2 = "go/internal/storage/postgres/migrations/999_coreserve_probe_additive_2.sql"
		)
		for _, p := range []string{additive1, additive2} {
			if _, err := c.admin.ExecContext(ctx,
				`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'full', 'additive')`,
				p,
			); err != nil {
				t.Fatalf("insert additive migration %s: %v", p, err)
			}
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path IN ($1, $2)`,
				additive1, additive2,
			); err != nil {
				t.Errorf("delete additive migrations: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaCompatible)
		if len(report.Findings) != 0 || report.MigrationsMissing != 0 || report.MigrationsUnrecognized != 2 {
			t.Fatalf("newer additive DB report = %+v; want compatible with 0 findings and 2 unrecognized observational count", report)
		}
	})

	t.Run("breaking floor DB fails closed", func(t *testing.T) {
		const breaking = "go/internal/storage/postgres/migrations/999_coreserve_probe_breaking_floor.sql"
		if _, err := c.admin.ExecContext(ctx,
			`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, $2, 'breaking-ddl')`,
			breaking, coreserve.AdminMutationIncompatibleFloorVariant,
		); err != nil {
			t.Fatalf("insert incompatible_floor marker: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = $2`,
				breaking, coreserve.AdminMutationIncompatibleFloorVariant,
			); err != nil {
				t.Errorf("delete incompatible_floor marker: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaIncompatible)
		if !hasFinding(report, coreserve.AdminMutationFindingIncompatibleFloor) {
			t.Fatalf("breaking-floor DB report = %+v; want incompatible_floor finding", report)
		}
	})

	t.Run("breaking floor satisfied by embedded migration passes", func(t *testing.T) {
		if _, err := c.admin.ExecContext(ctx,
			`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, $2, 'breaking-ddl')`,
			latestPath, coreserve.AdminMutationIncompatibleFloorVariant,
		); err != nil {
			t.Fatalf("insert satisfied incompatible_floor marker: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = $2`,
				latestPath, coreserve.AdminMutationIncompatibleFloorVariant,
			); err != nil {
				t.Errorf("delete satisfied incompatible_floor marker: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaCompatible)
		if len(report.Findings) != 0 {
			t.Fatalf("satisfied breaking-floor DB report = %+v; want 0 findings", report)
		}
	})

	t.Run("deferred variant satisfies required migration receipt", func(t *testing.T) {
		if _, err := c.admin.ExecContext(ctx,
			`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = $2`,
			latestPath, latestVariant,
		); err != nil {
			t.Fatalf("delete required migration row: %v", err)
		}
		if _, err := c.admin.ExecContext(ctx,
			`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'deferred', 'deferred-sha')`,
			latestPath,
		); err != nil {
			t.Fatalf("insert deferred migration row: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = 'deferred'`,
				latestPath,
			); err != nil {
				t.Errorf("delete deferred migration row: %v", err)
			}
			if _, err := c.admin.ExecContext(cleanupCtx,
				`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4) ON CONFLICT (path, variant) DO NOTHING`,
				latestPath, latestVariant, latestChecksum, latestApplied,
			); err != nil {
				t.Errorf("restore required migration row: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaCompatible)
		if len(report.Findings) != 0 || report.MigrationsMissing != 0 {
			t.Fatalf("deferred receipt DB report = %+v; want compatible with 0 findings", report)
		}
	})

	t.Run("unknown variant on unembedded path fails closed", func(t *testing.T) {
		const typoPath = "go/internal/storage/postgres/migrations/999_coreserve_probe_unknown_variant.sql"
		if _, err := c.admin.ExecContext(ctx,
			`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'incompatible_floro', 'x')`,
			typoPath,
		); err != nil {
			t.Fatalf("insert unknown variant row: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = 'incompatible_floro'`,
				typoPath,
			); err != nil {
				t.Errorf("delete unknown variant row: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaUnknown)
		if !hasFinding(report, coreserve.AdminMutationFindingMigrationUnrecognized) {
			t.Fatalf("unknown-variant DB report = %+v; want migration_unrecognized finding", report)
		}
	})

	t.Run("unknown variant does not satisfy required migration receipt", func(t *testing.T) {
		if _, err := c.admin.ExecContext(ctx,
			`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = $2`,
			latestPath, latestVariant,
		); err != nil {
			t.Fatalf("delete required migration row: %v", err)
		}
		if _, err := c.admin.ExecContext(ctx,
			`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'unknown_variant', 'x')`,
			latestPath,
		); err != nil {
			t.Fatalf("insert unknown variant row: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.admin.ExecContext(cleanupCtx,
				`DELETE FROM public.eshu_schema_migrations WHERE path = $1 AND variant = 'unknown_variant'`,
				latestPath,
			); err != nil {
				t.Errorf("delete unknown variant row: %v", err)
			}
			if _, err := c.admin.ExecContext(cleanupCtx,
				`INSERT INTO public.eshu_schema_migrations (path, variant, checksum_sha256, applied_at) VALUES ($1, $2, $3, $4) ON CONFLICT (path, variant) DO NOTHING`,
				latestPath, latestVariant, latestChecksum, latestApplied,
			); err != nil {
				t.Errorf("restore required migration row: %v", err)
			}
		})
		report := requireVerdict(ctx, t, pool, grants, coreserve.AdminMutationSchemaIncompatible)
		if !hasFinding(report, coreserve.AdminMutationFindingMigrationMissing) ||
			!hasFinding(report, coreserve.AdminMutationFindingMigrationUnrecognized) ||
			report.MigrationsMissing != 1 {
			t.Fatalf("unknown-variant embedded DB report = %+v; want migration_missing + migration_unrecognized", report)
		}
	})
}
