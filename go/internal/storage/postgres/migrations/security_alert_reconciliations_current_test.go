// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func definitionSQLBySuffix(t *testing.T, suffix string) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, suffix) {
			return def.SQL
		}
	}
	t.Fatalf("BootstrapDefinitions() has no migration ending in %q", suffix)
	return ""
}

// TestSecurityAlertReconciliationsCurrentMigrationContract pins migration 004
// (#937): pure DDL creating security_alert_reconciliations_current with all
// scalar columns needed by /count and /inventory, ON DELETE CASCADE from
// ingestion_scopes, targeted indexes, and zero DML/triggers/fact_records locks.
func TestSecurityAlertReconciliationsCurrentMigrationContract(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "004_security_alert_reconciliations_current.sql")
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS security_alert_reconciliations_current",
		"scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE",
		"generation_id TEXT NOT NULL",
		"fact_id TEXT NOT NULL",
		"provider TEXT NOT NULL",
		"provider_alert_id TEXT NOT NULL DEFAULT ''",
		"provider_alert_number TEXT NOT NULL DEFAULT ''",
		"provider_repository_id TEXT NOT NULL DEFAULT ''",
		"payload_scope_id TEXT NOT NULL DEFAULT ''",
		"repository_id TEXT NOT NULL DEFAULT ''",
		"package_id TEXT NOT NULL DEFAULT ''",
		"provider_state TEXT NOT NULL DEFAULT ''",
		"reconciliation_status TEXT NOT NULL DEFAULT ''",
		"source_freshness TEXT NOT NULL DEFAULT ''",
		"collection_coverage_state TEXT NOT NULL DEFAULT ''",
		"cve_ids TEXT[] NOT NULL DEFAULT '{}'",
		"ghsa_ids TEXT[] NOT NULL DEFAULT '{}'",
		"observed_at TIMESTAMPTZ NOT NULL",
		"ingested_at TIMESTAMPTZ NOT NULL",
		"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
		"PRIMARY KEY (scope_id, generation_id, fact_id)",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_repository_idx",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_provider_repo_idx",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_package_idx",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_provider_status_idx",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_cve_ids_gin_idx",
		"CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_ghsa_ids_gin_idx",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("004 migration missing %q", want)
		}
	}

	stripped := strings.ToLower(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	for _, forbidden := range []string{
		"insert into",
		"update ",
		"delete from",
		"create trigger",
		"fact_records",
	} {
		if strings.Contains(stripped, forbidden) {
			t.Errorf("004 migration must be pure DDL without %q", forbidden)
		}
	}
}

// TestDNSRecordsCurrentProviderKeysetMigrationContract pins migration 005
// (#13544): a bare single-statement CREATE INDEX CONCURRENTLY IF NOT EXISTS
// covering provider-filtered keyset pagination without blocking writers.
func TestDNSRecordsCurrentProviderKeysetMigrationContract(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "005_dns_records_current_provider_keyset_idx.sql")
	stripped := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(sql, ""))
	if strings.Count(stripped, ";") > 1 {
		t.Fatalf("005 migration must be a single bare CONCURRENTLY statement, got:\n%s", stripped)
	}
	for _, want := range []string{
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS dns_records_current_provider_keyset_idx",
		"ON dns_records_current (provider, normalized_record_name, record_type, hosted_zone_id, record_uid)",
		"INCLUDE (scope_id, generation_id)",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("005 migration missing %q", want)
		}
	}
}

// TestBaselineAlreadyCarriesGraphNodeOwnerCloudResourcePageIndex pins the
// #13544 finding that graph_node_owner_cloud_resource_page_idx already ships
// in 001_baseline.sql so no duplicate index migration is added.
func TestBaselineAlreadyCarriesGraphNodeOwnerCloudResourcePageIndex(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "001_baseline.sql")
	if !containsSQLForTest(sql, "CREATE INDEX IF NOT EXISTS graph_node_owner_cloud_resource_page_idx ON graph_node_owner") {
		t.Fatal("001_baseline.sql missing graph_node_owner_cloud_resource_page_idx")
	}
}

// TestSecurityAlertReconciliationsCurrentBackfillMigrationContract pins
// migration 006 (#13618): per-scope advisory-locked, idempotent active-only
// backfill of security_alert reconciliation facts into
// security_alert_reconciliations_current using ON CONFLICT DO NOTHING,
// payload_scope_id fallback, and trimmed/unique-sorted array normalization.
func TestSecurityAlertReconciliationsCurrentBackfillMigrationContract(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "006_security_alert_reconciliations_current_backfill.sql")
	for _, want := range []string{
		"ORDER BY scope.scope_id",
		"PERFORM pg_advisory_xact_lock( hashtextextended('security_alert_reconciliations_current|' || v_scope_id, 0) )",
		"INSERT INTO security_alert_reconciliations_current",
		"COALESCE(NULLIF(BTRIM(fact.payload->>'scope_id'), ''), fact.scope_id)",
		"WHEN jsonb_typeof(fact.payload->'cve_ids') = 'array'",
		"FROM jsonb_array_elements_text(fact.payload->'cve_ids') AS elem",
		"WHEN jsonb_typeof(fact.payload->'ghsa_ids') = 'array'",
		"FROM jsonb_array_elements_text(fact.payload->'ghsa_ids') AS elem",
		"SELECT DISTINCT BTRIM(elem)",
		"WHERE BTRIM(elem) <> ''",
		"ORDER BY 1",
		"ELSE '{}'::text[]",
		"FROM ingestion_scopes AS scope",
		"JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id",
		"JOIN fact_records AS fact ON fact.scope_id = scope.scope_id AND fact.generation_id = scope.active_generation_id",
		"scope.scope_id = v_scope_id",
		"scope.active_generation_id IS NOT NULL",
		"(scope.scope_kind = 'security_alert' OR scope.collector_kind = 'security_alert')",
		"generation.status = 'active'",
		"fact.fact_kind = 'reducer_security_alert_reconciliation'",
		"fact.is_tombstone = FALSE",
		"fact.domain_family = 'reducer_derived'",
		"ON CONFLICT (scope_id, generation_id, fact_id) DO NOTHING",
	} {
		if !containsSQLForTest(sql, want) {
			t.Errorf("006 backfill migration missing %q", want)
		}
	}
}
