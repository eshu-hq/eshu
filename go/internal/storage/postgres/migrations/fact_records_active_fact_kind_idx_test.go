// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func hasAllDomainFamiliesPartialPredicate(sql string) bool {
	stripped := sqlLineCommentPattern.ReplaceAllString(sql, "")
	compact := strings.Join(strings.Fields(stripped), "")
	want := "WHEREis_tombstone=FALSEANDdomain_familyIN(" + pgshared.AllDomainFamiliesPredicateLiteral + ")"
	return strings.Contains(compact, want)
}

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

// TestFactRecordsActiveFactKindIndexV2Migrations pins the #13789 rebuild:
// current_schema()-qualified guarded drop of v1 (018), metadata-only v2 parent
// without leading constant domain_family (019), eight bare concurrent leaf
// builds (020-027), and a current_schema()-qualified attach (028).
func TestFactRecordsActiveFactKindIndexV2Migrations(t *testing.T) {
	t.Parallel()

	dropV1 := definitionSQLBySuffix(t, "018_fact_records_active_fact_kind_idx_drop_v1.sql")
	if !containsSQLForTest(dropV1, "to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))") {
		t.Fatal("018 drop migration must qualify catalog lookup with current_schema()")
	}
	if !containsSQLForTest(dropV1, "pg_get_indexdef(parent_idx) LIKE '%(domain_family,%'") {
		t.Fatal("018 drop migration must guard DROP INDEX on v1 leading domain_family so replaying on v2 is a no-op")
	}
	if !containsSQLForTest(dropV1, "pg_get_indexdef(leaf_idx) LIKE '%(domain_family,%'") {
		t.Fatal("018 drop migration must sweep detached v1 leaf indexes with the same leading domain_family guard")
	}
	for _, leafName := range []string{
		"fact_records_cloud_infra_active_fact_kind_idx",
		"fact_records_code_active_fact_kind_idx",
		"fact_records_documentation_active_fact_kind_idx",
		"fact_records_identity_secrets_active_fact_kind_idx",
		"fact_records_kubernetes_runtime_active_fact_kind_idx",
		"fact_records_operations_active_fact_kind_idx",
		"fact_records_reducer_derived_active_fact_kind_idx",
		"fact_records_supply_chain_active_fact_kind_idx",
	} {
		if !containsSQLForTest(dropV1, "'"+leafName+"'") {
			t.Fatalf("018 drop migration missing detached-leaf cleanup entry for %s", leafName)
		}
	}

	parent := definitionSQLBySuffix(t, "019_fact_records_active_fact_kind_idx_v2_parent.sql")
	if !containsSQLForTest(parent, "CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx") {
		t.Fatal("019 parent migration missing parent index")
	}
	if !containsSQLForTest(parent, "ON ONLY fact_records (fact_kind, scope_id, generation_id, observed_at, fact_id)") {
		t.Fatal("019 parent migration must lead on (fact_kind, scope_id, generation_id, observed_at, fact_id) without domain_family")
	}
	if !hasAllDomainFamiliesPartialPredicate(parent) {
		t.Fatalf("019 parent migration partial predicate does not match pgshared.AllDomainFamiliesPredicateLiteral (%s)", pgshared.AllDomainFamiliesPredicateLiteral)
	}
	if hasAllDomainFamiliesPartialPredicate(strings.Replace(parent, "'operations', ", "", 1)) {
		t.Fatal("seeded-RED: dropping a family from 019 must fail the predicate parity check")
	}
	strippedParent := strings.ToUpper(sqlLineCommentPattern.ReplaceAllString(parent, ""))
	if strings.Contains(strippedParent, "CONCURRENTLY") {
		t.Fatal("019 parent migration must not use CONCURRENTLY on a partitioned parent")
	}
	if strings.Contains(strippedParent, "(DOMAIN_FAMILY,") {
		t.Fatal("019 parent migration key columns must not lead on domain_family")
	}

	leaves := []struct {
		file  string
		index string
		table string
	}{
		{"020_fact_records_cloud_infra_active_fact_kind_idx_v2.sql", "fact_records_cloud_infra_active_fact_kind_idx", "fact_records_cloud_infra"},
		{"021_fact_records_code_active_fact_kind_idx_v2.sql", "fact_records_code_active_fact_kind_idx", "fact_records_code"},
		{"022_fact_records_documentation_active_fact_kind_idx_v2.sql", "fact_records_documentation_active_fact_kind_idx", "fact_records_documentation"},
		{"023_fact_records_identity_secrets_active_fact_kind_idx_v2.sql", "fact_records_identity_secrets_active_fact_kind_idx", "fact_records_identity_secrets"},
		{"024_fact_records_kubernetes_runtime_active_fact_kind_idx_v2.sql", "fact_records_kubernetes_runtime_active_fact_kind_idx", "fact_records_kubernetes_runtime"},
		{"025_fact_records_operations_active_fact_kind_idx_v2.sql", "fact_records_operations_active_fact_kind_idx", "fact_records_operations"},
		{"026_fact_records_reducer_derived_active_fact_kind_idx_v2.sql", "fact_records_reducer_derived_active_fact_kind_idx", "fact_records_reducer_derived"},
		{"027_fact_records_supply_chain_active_fact_kind_idx_v2.sql", "fact_records_supply_chain_active_fact_kind_idx", "fact_records_supply_chain"},
	}
	for _, leaf := range leaves {
		sql := definitionSQLBySuffix(t, leaf.file)
		if !coordination.IsSoleConcurrentIndexStatement(sql) {
			t.Fatalf("%s is not a bare CREATE INDEX CONCURRENTLY statement:\n%s", leaf.file, sql)
		}
		if _, concurrent := coordination.ConcurrentIndexBuildPlan(sql, 1); !concurrent {
			t.Fatalf("%s is not recognized as a concurrent index build", leaf.file)
		}
		strippedLeaf := strings.ToUpper(sqlLineCommentPattern.ReplaceAllString(sql, ""))
		if strings.Contains(strippedLeaf, "(DOMAIN_FAMILY,") {
			t.Fatalf("%s key columns must not lead on domain_family:\n%s", leaf.file, sql)
		}
		if !containsSQLForTest(sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+leaf.index) {
			t.Fatalf("%s missing expected index name %s:\n%s", leaf.file, leaf.index, sql)
		}
		wantTarget := "ON " + leaf.table + " (fact_kind, scope_id, generation_id, observed_at, fact_id)"
		if !containsSQLForTest(sql, wantTarget) {
			t.Fatalf("%s must target %q:\n%s", leaf.file, wantTarget, sql)
		}
		if !hasAllDomainFamiliesPartialPredicate(sql) {
			t.Fatalf("%s partial predicate does not match pgshared.AllDomainFamiliesPredicateLiteral (%s):\n%s", leaf.file, pgshared.AllDomainFamiliesPredicateLiteral, sql)
		}
	}
	supplyChainLeaf := definitionSQLBySuffix(t, "027_fact_records_supply_chain_active_fact_kind_idx_v2.sql")
	if containsSQLForTest(strings.Replace(supplyChainLeaf, "ON fact_records_supply_chain", "ON fact_records_operations", 1), "ON fact_records_supply_chain (fact_kind, scope_id, generation_id, observed_at, fact_id)") {
		t.Fatal("seeded-RED: retargeting 027 to a sibling partition must fail the leaf-to-partition pin")
	}

	attach := definitionSQLBySuffix(t, "028_fact_records_active_fact_kind_idx_v2_attach.sql")
	if strings.Contains(attach, "'::regclass") {
		t.Fatal("028 attach migration must not cast unqualified index names to regclass")
	}
	if !containsSQLForTest(attach, "to_regclass(format('%I.%I', current_schema()") {
		t.Fatal("028 attach migration must qualify catalog lookups with current_schema()")
	}
	if strings.Count(attach, "ATTACH PARTITION") != 8 {
		t.Fatalf("028 attach migration ATTACH PARTITION count = %d, want 8", strings.Count(attach, "ATTACH PARTITION"))
	}
	if !containsSQLForTest(attach, "SELECT indisvalid INTO parent_valid FROM pg_index WHERE indexrelid = parent_idx") {
		t.Fatal("028 attach migration must verify indisvalid on the partitioned parent after attaching all leaves")
	}
	strippedAttach := sqlLineCommentPattern.ReplaceAllString(attach, "")
	if strings.Count(strippedAttach, "RAISE EXCEPTION") != 18 {
		t.Fatalf("028 attach migration RAISE EXCEPTION count = %d, want 18 (missing parent/leaf guards across 8 partitions plus final indisvalid verification)", strings.Count(strippedAttach, "RAISE EXCEPTION"))
	}
}
