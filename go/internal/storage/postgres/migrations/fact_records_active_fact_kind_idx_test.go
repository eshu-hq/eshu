// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestFactRecordsActiveFactKindIndexMigrations pins the #13745 split: a
// metadata-only parent, eight bare concurrent leaf builds that
// coordination.ConcurrentIndexBuildPlan recognizes, and a current_schema()
// qualified attach.
func TestFactRecordsActiveFactKindIndexMigrations(t *testing.T) {
	t.Parallel()

	parent := definitionSQLBySuffix(t, "008_fact_records_active_fact_kind_idx_parent.sql")
	if !containsSQLForTest(parent, "CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx") {
		t.Fatal("008 parent migration missing parent index")
	}
	if !containsSQLForTest(parent, "ON ONLY fact_records") {
		t.Fatal("008 parent migration must create the partitioned parent ON ONLY")
	}
	strippedParent := strings.ToUpper(sqlLineCommentPattern.ReplaceAllString(parent, ""))
	if strings.Contains(strippedParent, "CONCURRENTLY") {
		t.Fatal("008 parent migration must not use CONCURRENTLY on a partitioned parent")
	}

	leaves := []string{
		"009_fact_records_cloud_infra_active_fact_kind_idx.sql",
		"010_fact_records_code_active_fact_kind_idx.sql",
		"011_fact_records_documentation_active_fact_kind_idx.sql",
		"012_fact_records_identity_secrets_active_fact_kind_idx.sql",
		"013_fact_records_kubernetes_runtime_active_fact_kind_idx.sql",
		"014_fact_records_operations_active_fact_kind_idx.sql",
		"015_fact_records_reducer_derived_active_fact_kind_idx.sql",
		"016_fact_records_supply_chain_active_fact_kind_idx.sql",
	}
	for _, name := range leaves {
		sql := definitionSQLBySuffix(t, name)
		if !coordination.IsSoleConcurrentIndexStatement(sql) {
			t.Fatalf("%s is not a bare CREATE INDEX CONCURRENTLY statement:\n%s", name, sql)
		}
		if _, concurrent := coordination.ConcurrentIndexBuildPlan(sql, 1); !concurrent {
			t.Fatalf("%s is not recognized as a concurrent index build", name)
		}
	}

	attach := definitionSQLBySuffix(t, "017_fact_records_active_fact_kind_idx_attach.sql")
	if strings.Contains(attach, "'::regclass") {
		t.Fatal("017 attach migration must not cast unqualified index names to regclass")
	}
	if !containsSQLForTest(attach, "to_regclass(format('%I.%I', current_schema()") {
		t.Fatal("017 attach migration must qualify catalog lookups with current_schema()")
	}
	if strings.Count(attach, "ATTACH PARTITION") != 8 {
		t.Fatalf("017 attach migration ATTACH PARTITION count = %d, want 8", strings.Count(attach, "ATTACH PARTITION"))
	}
	strippedAttach := sqlLineCommentPattern.ReplaceAllString(attach, "")
	if strings.Count(strippedAttach, "RAISE EXCEPTION") != 16 {
		t.Fatalf("017 attach migration RAISE EXCEPTION count = %d, want 16 (missing parent and missing leaf guards across 8 partitions)", strings.Count(strippedAttach, "RAISE EXCEPTION"))
	}
}
