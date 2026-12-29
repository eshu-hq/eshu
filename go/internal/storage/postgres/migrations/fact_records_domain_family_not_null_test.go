// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// Wave 2A squash: migrations 515/516 (the staged NOT NULL + VALIDATE
// pair) are retired; the v1 baseline ships the final state directly.
// These tests pin that final state in 001_baseline.sql.
func TestBaselineFactRecordsDomainFamilyNotNull(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	if !strings.Contains(sql, "domain_family text NOT NULL") &&
		!strings.Contains(sql, "CONSTRAINT fact_records_domain_family_not_null NOT NULL") {
		t.Fatal("baseline fact_records.domain_family is not NOT NULL")
	}
	if !strings.Contains(sql, "fact_records_domain_family_not_null") {
		t.Fatal("baseline lacks the fact_records_domain_family_not_null constraint")
	}
}
