// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestObservabilityPagerDutyReadModelsMigrationShape pins migration 474
// (#12235): the observability_assets_current, pagerduty_entities_current, and
// incidents_current tables, their scope cascades, fencing columns, fleet
// search indexes, and redaction-by-construction column invariants.
func TestObservabilityPagerDutyReadModelsMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "observability_pagerduty_read_models" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no observability_pagerduty_read_models migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS observability_assets_current (",
		"PRIMARY KEY (scope_id, asset_id)",
		"ON observability_assets_current (scope_id, asset_kind, title, asset_id);",
		"ON observability_assets_current (asset_kind, provider, source_instance_id, title, asset_id);",
		"ON observability_assets_current (service_name, asset_kind, asset_id) WHERE service_name <> '';",
		"ON observability_assets_current (namespace, asset_kind, asset_id) WHERE namespace <> '';",
		"ON observability_assets_current (asset_kind, state, severity, asset_id) WHERE state <> '' OR severity <> '';",
		"ON observability_assets_current USING gin (labels jsonb_path_ops);",
		"CREATE TABLE IF NOT EXISTS pagerduty_entities_current (",
		"PRIMARY KEY (scope_id, entity_kind, entity_id)",
		"ON pagerduty_entities_current (scope_id, entity_kind, name, entity_id);",
		"ON pagerduty_entities_current (entity_kind, name, entity_id, scope_id);",
		"ON pagerduty_entities_current (service_id, entity_kind, entity_id) WHERE service_id <> '';",
		"ON pagerduty_entities_current (escalation_policy_id, entity_kind, entity_id) WHERE escalation_policy_id <> '';",
		"ON pagerduty_entities_current USING gin (team_ids);",
		"CREATE TABLE IF NOT EXISTS incidents_current (",
		"PRIMARY KEY (scope_id, provider, incident_id)",
		"ON incidents_current (scope_id, created_at DESC NULLS LAST, incident_id, provider);",
		"ON incidents_current (provider, status, severity, created_at DESC NULLS LAST, incident_id);",
		"ON incidents_current (service_id, status, created_at DESC NULLS LAST, incident_id) WHERE service_id <> '';",
		"ON incidents_current (service_name, status, created_at DESC NULLS LAST, incident_id) WHERE service_name <> '';",
		"ON incidents_current (scope_id, incident_updated_at DESC NULLS LAST, incident_id) WHERE incident_updated_at IS NOT NULL;",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration 474 SQL missing %q", want)
		}
	}

	// Redaction-by-construction: none of these columns may carry credentials,
	// secrets, raw telemetry bodies, or personal contact methods.
	for _, forbidden := range []string{"integration_key", "routing_key", "webhook_secret", "phone", "email", "log_body", "trace_payload", "password"} {
		if strings.Contains(strings.ToLower(code), forbidden) {
			t.Errorf("migration 474 SQL must not declare a %q column", forbidden)
		}
	}
	if strings.Contains(code, "CONCURRENTLY") {
		t.Error("migration 474 creates new tables in one transaction and must not use CONCURRENTLY")
	}
}
