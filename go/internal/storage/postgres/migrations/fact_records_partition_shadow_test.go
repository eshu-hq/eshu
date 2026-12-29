// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// Wave 2A squash: migrations 517/517b (shadow staging + delta capture)
// are retired; the v1 baseline ships fact_records LIST-partitioned by
// domain_family with the 8 fixed family leaves directly.
func TestBaselineFactRecordsPartitionLeaves(t *testing.T) {
	t.Parallel()

	sql := baselineSQLForTest()
	for _, family := range []string{
		"code", "documentation", "cloud_infra", "identity_secrets",
		"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
	} {
		if !strings.Contains(sql, "FOR VALUES IN ('"+family+"')") {
			t.Fatalf("baseline fact_records lacks the %q LIST leaf", family)
		}
	}
	if strings.Contains(sql, "fact_records_partition_shadow") {
		t.Fatal("baseline still carries the retired partition shadow staging table")
	}
}
