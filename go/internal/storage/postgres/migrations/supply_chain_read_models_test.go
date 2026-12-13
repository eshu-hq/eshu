// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// supplyChainReadModelsSQL returns migration 497's SQL with comments removed
// and whitespace collapsed, or fails the test when the migration is absent.
func supplyChainReadModelsSQL(t *testing.T) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name != "supply_chain_read_models" {
			continue
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		return strings.ReplaceAll(code, " )", ")")
	}
	t.Fatal("BootstrapDefinitions() has no supply_chain_read_models migration")
	return ""
}

// TestSupplyChainReadModelsMigrationShape pins migration 497 (#12257): the
// four current-state tables, their scope cascade and fencing columns, and
// every read index the issue's filters name.
func TestSupplyChainReadModelsMigrationShape(t *testing.T) {
	t.Parallel()

	code := supplyChainReadModelsSQL(t)
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS sbom_components_current (",
		"CREATE TABLE IF NOT EXISTS security_scanning_alerts_current (",
		"CREATE TABLE IF NOT EXISTS cicd_runs_current (",
		"CREATE TABLE IF NOT EXISTS cicd_deployments_current (",
		"PRIMARY KEY (scope_id, document_id, component_key)",
		"PRIMARY KEY (scope_id, alert_kind, provider, repository_id, alert_key)",
		"PRIMARY KEY (scope_id, provider, run_id, run_attempt)",
		"PRIMARY KEY (scope_id, provider, deployment_id)",
		// sbom_components_current: purl, package_name, ecosystem, version,
		// license, subject_digest, repository_id, workload_id.
		"ON sbom_components_current (purl) WHERE purl <> '';",
		"ON sbom_components_current (package_name, version) WHERE package_name <> '';",
		"ON sbom_components_current (ecosystem, package_name, version) WHERE ecosystem <> '';",
		"ON sbom_components_current (version) WHERE version <> '';",
		"ON sbom_components_current (subject_digest) WHERE subject_digest <> '';",
		"ON sbom_components_current USING GIN (licenses);",
		"ON sbom_components_current USING GIN (repository_ids);",
		"ON sbom_components_current USING GIN (workload_ids);",
		// security_scanning_alerts_current: alert_kind, repository_id,
		// severity, rule_id, secret_type, state.
		"ON security_scanning_alerts_current (repository_id, alert_kind, state);",
		"ON security_scanning_alerts_current (alert_kind, state, severity);",
		"ON security_scanning_alerts_current (alert_kind, severity, provider_updated_at DESC, alert_key) WHERE severity <> '';",
		"ON security_scanning_alerts_current (rule_id) WHERE rule_id <> '';",
		"ON security_scanning_alerts_current (secret_type) WHERE secret_type <> '';",
		// cicd_runs_current / cicd_deployments_current: repository_id,
		// workflow_name, commit_sha, branch, environment, status.
		"ON cicd_runs_current (repository_id, started_at DESC) WHERE repository_id <> '';",
		"ON cicd_runs_current (workflow_name, repository_id) WHERE workflow_name <> '';",
		"ON cicd_runs_current (commit_sha) WHERE commit_sha <> '';",
		"ON cicd_runs_current (branch, repository_id) WHERE branch <> '';",
		"ON cicd_runs_current (environment) WHERE environment <> '';",
		"ON cicd_runs_current (status, started_at DESC);",
		"ON cicd_deployments_current (repository_id, environment, provider_created_at DESC) WHERE repository_id <> '';",
		"ON cicd_deployments_current (commit_sha) WHERE commit_sha <> '';",
		"ON cicd_deployments_current (branch) WHERE branch <> '';",
		"ON cicd_deployments_current (environment, status);",
		"ON cicd_deployments_current (status, provider_created_at DESC);",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration SQL missing %q", want)
		}
	}
	if got := strings.Count(code, "scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE"); got != 4 {
		t.Errorf("scope cascade columns = %d, want 4", got)
	}
	if got := strings.Count(code, "fencing_token BIGINT NOT NULL DEFAULT 0"); got != 4 {
		t.Errorf("fencing_token columns = %d, want 4", got)
	}
}

// TestSecurityScanningAlertsCurrentHasNoRawSecretColumn locks the
// metadata-only invariant: no column of security_scanning_alerts_current may
// be named for a raw secret value, a matched snippet, or free text.
func TestSecurityScanningAlertsCurrentHasNoRawSecretColumn(t *testing.T) {
	t.Parallel()

	code := supplyChainReadModelsSQL(t)
	start := strings.Index(code, "CREATE TABLE IF NOT EXISTS security_scanning_alerts_current (")
	if start < 0 {
		t.Fatal("security_scanning_alerts_current table missing")
	}
	end := strings.Index(code[start:], "PRIMARY KEY")
	table := strings.ToLower(code[start : start+end])
	for _, forbidden := range []string{
		" secret ", " secret_value ", " raw_secret ", " snippet ", " match ",
		" matched_secret ", " token ", " plaintext ", " value ", " resolution_comment ",
		" message ", " excerpt ", " context ",
	} {
		if strings.Contains(table, forbidden) {
			t.Errorf("security_scanning_alerts_current must not declare a %q column", strings.TrimSpace(forbidden))
		}
	}
	// Positive control: the metadata columns are present.
	for _, want := range []string{" secret_type text", " validity text", " resolution text"} {
		if !strings.Contains(table, want) {
			t.Errorf("security_scanning_alerts_current missing metadata column %q", strings.TrimSpace(want))
		}
	}
}
