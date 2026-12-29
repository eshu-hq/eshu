// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// Wave 2A squash: migration 524 (the in-place LIST-partition cutover DO
// block) is retired; the v1 baseline ships fact_records partitioned by
// domain_family directly, with no shadow/delta scaffolding.
func TestBaselineFactRecordsPartitioned(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	if !strings.Contains(sql, "PARTITION BY LIST (domain_family)") {
		t.Fatal("baseline fact_records is not LIST-partitioned by domain_family")
	}
	if strings.Contains(sql, "fact_records_partition_shadow") {
		t.Fatal("baseline still carries the retired partition shadow scaffolding")
	}
	if strings.Contains(sql, "524_fact_records_partition_cutover") {
		t.Fatal("baseline still names the retired 524 cutover migration")
	}
}
