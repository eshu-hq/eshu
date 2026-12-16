// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

func domainFamilyUniqueIdxDefinition(t *testing.T, name string) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name == name {
			return def
		}
	}
	t.Fatalf("BootstrapDefinitions() has no %s migration", name)
	return Definition{}
}

func normalizedMigrationSQL(sql string) string {
	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")
	return code
}

// TestFactRecordsDomainFamilyFactIDUniqMigrationShape pins migration 511
// (#11944 Stage 2B PR3a): a sole-statement concurrent unique index over
// fact_records (domain_family, fact_id) with no transaction-control or
// second statement, so #7004 lock_timeout handling applies.
func TestFactRecordsDomainFamilyFactIDUniqMigrationShape(t *testing.T) {
	t.Parallel()

	def := domainFamilyUniqueIdxDefinition(t, "fact_records_domain_family_fact_id_uniq")
	code := normalizedMigrationSQL(def.SQL)

	const want = `CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS fact_records_domain_family_fact_id_uniq ON fact_records (domain_family, fact_id)`
	if !strings.Contains(code, want) {
		t.Fatalf("migration SQL missing %q in %s", want, code)
	}
	for _, forbidden := range []string{"BEGIN;", "COMMIT;", "NOT NULL", "ADD CONSTRAINT", "VALIDATE CONSTRAINT"} {
		if strings.Contains(strings.ToUpper(code), forbidden) {
			t.Fatalf("511 migration must not contain %q in %s", forbidden, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("511 migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
	if !coordination.IsSoleConcurrentIndexStatement(def.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(511) = false, want true so ApplyBootstrap disables lock_timeout and runs it outside an explicit transaction")
	}
}

// TestFactRecordsDomainFamilyMatchesKindValidateMigrationShape pins
// migration 512 (#11944 Stage 2B PR3a): a lone VALIDATE CONSTRAINT on
// fact_records_domain_family_matches_kind_chk, separate from any ADD
// CONSTRAINT or NOT NULL change, and not a sole concurrent index
// statement.
func TestFactRecordsDomainFamilyMatchesKindValidateMigrationShape(t *testing.T) {
	t.Parallel()

	def := domainFamilyUniqueIdxDefinition(t, "fact_records_domain_family_matches_kind_validate")
	code := normalizedMigrationSQL(def.SQL)

	for _, needle := range []string{
		`ALTER TABLE fact_records VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk`,
	} {
		if !strings.Contains(code, needle) {
			t.Fatalf("migration SQL missing %q in %s", needle, code)
		}
	}
	for _, forbidden := range []string{"ADD CONSTRAINT", "NOT NULL", "SET NOT NULL", "CONCURRENTLY"} {
		if strings.Contains(strings.ToUpper(code), forbidden) {
			t.Fatalf("512 migration must not contain %q in %s", forbidden, code)
		}
	}
	if strings.Count(code, ";") != 1 {
		t.Fatalf("512 migration must hold exactly one statement, got %d semicolons", strings.Count(code, ";"))
	}
	if coordination.IsSoleConcurrentIndexStatement(def.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(512) = true, want false: VALIDATE CONSTRAINT keeps the caller's lock_timeout")
	}
}
