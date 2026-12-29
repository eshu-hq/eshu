// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// Wave 2A squash: migrations 511 (composite unique index), 512 (matches-
// kind VALIDATE), and 514 (drop of 511) are retired; the v1 baseline
// ships the final state directly: PRIMARY KEY (domain_family, fact_id)
// on the partitioned table and the matches-kind check constraint, with
// no standalone 511 unique index.
func TestBaselineFactRecordsDomainFamilyPKAndCheck(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	if !strings.Contains(sql, "PRIMARY KEY (domain_family, fact_id)") {
		t.Fatal("baseline lacks PRIMARY KEY (domain_family, fact_id) on fact_records")
	}
	if !strings.Contains(sql, "fact_records_domain_family_matches_kind_chk") {
		t.Fatal("baseline lacks the domain_family matches-kind check constraint")
	}
	if strings.Contains(sql, "CREATE UNIQUE INDEX IF NOT EXISTS fact_records_domain_family_fact_id_uniq") ||
		strings.Contains(sql, "CREATE UNIQUE INDEX IF NOT EXISTS fact_records_domain_family_fact_id_uniq") {
		t.Fatal("baseline still creates the retired 511 standalone unique index")
	}
}
