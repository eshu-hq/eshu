// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestFactRecordsDomainFamilyNotNullNotValidMigrationShape pins migration
// 515 (#11944 Stage 2B PR3): a guarded idempotent DO block that installs
// fact_records_domain_family_not_null as NOT VALID, so new NULL writes
// fail closed with SQLSTATE 23502 while pre-existing NULL rows are never
// scanned. It must never contain VALIDATE CONSTRAINT (that is 516's
// separate committed transaction) and must not be a sole concurrent
// index statement.
func TestFactRecordsDomainFamilyNotNullNotValidMigrationShape(t *testing.T) {
	t.Parallel()

	def := domainFamilyUniqueIdxDefinition(t, "fact_records_domain_family_not_null_not_valid")
	upper := strings.ToUpper(normalizedMigrationSQL(def.SQL))

	for _, want := range []string{"NOT NULL DOMAIN_FAMILY NOT VALID", "FACT_RECORDS_DOMAIN_FAMILY_NOT_NULL"} {
		if !strings.Contains(upper, want) {
			t.Fatalf("515 migration must contain %q in:\n%s", want, def.SQL)
		}
	}
	for _, forbidden := range []string{"VALIDATE CONSTRAINT", "SET NOT NULL"} {
		if strings.Contains(upper, forbidden) {
			t.Fatalf("515 migration must not contain %q in:\n%s", forbidden, def.SQL)
		}
	}
	// Idempotent guard: skip when the column is already attnotnull (PR4's
	// partitioned fact_records declares domain_family TEXT NOT NULL) or
	// when the constraint row already exists.
	for _, want := range []string{"PG_ATTRIBUTE", "ATTNOTNULL", "PG_CONSTRAINT", "NOT EXISTS"} {
		if !strings.Contains(upper, want) {
			t.Fatalf("515 migration must contain idempotent guard %q in:\n%s", want, def.SQL)
		}
	}
	if coordination.IsSoleConcurrentIndexStatement(def.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(515) = true, want false: ADD CONSTRAINT keeps the caller's lock_timeout")
	}
}

// TestFactRecordsDomainFamilyNotNullValidateMigrationShape pins migration
// 516 (#11944 Stage 2B PR3): a guarded fail-closed DO block that runs
// VALIDATE CONSTRAINT on fact_records_domain_family_not_null only while
// the constraint row exists and is not yet validated. It must never
// contain ADD CONSTRAINT (that is 515's separate committed transaction)
// and must not be a sole concurrent index statement.
func TestFactRecordsDomainFamilyNotNullValidateMigrationShape(t *testing.T) {
	t.Parallel()

	def := domainFamilyUniqueIdxDefinition(t, "fact_records_domain_family_not_null_validate")
	upper := strings.ToUpper(normalizedMigrationSQL(def.SQL))

	const want = "VALIDATE CONSTRAINT FACT_RECORDS_DOMAIN_FAMILY_NOT_NULL"
	if !strings.Contains(upper, want) {
		t.Fatalf("516 migration must contain %q in:\n%s", want, def.SQL)
	}
	for _, forbidden := range []string{"ADD CONSTRAINT", "NOT VALID"} {
		if strings.Contains(upper, forbidden) {
			t.Fatalf("516 migration must not contain %q in:\n%s", forbidden, def.SQL)
		}
	}
	// Fail-closed guard: validate only when an unvalidated constraint
	// row exists; a no-op once validated or when 515 never applied.
	for _, want := range []string{"PG_CONSTRAINT", "NOT CONVALIDATED", "EXISTS"} {
		if !strings.Contains(upper, want) {
			t.Fatalf("516 migration must contain guard %q in:\n%s", want, def.SQL)
		}
	}
	if coordination.IsSoleConcurrentIndexStatement(def.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(516) = true, want false: VALIDATE CONSTRAINT keeps the caller's lock_timeout")
	}
}
