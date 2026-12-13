// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const sbomComponentColumns = `scope_id, document_id, component_key, fact_id, component_id,
       purl, package_name, ecosystem, version, licenses,
       package_id, cpe, component_type, dependency_scope, supplier_name,
       subject_digest, repository_ids, workload_ids, observed_at`

const codeScanningAlertColumns = `scope_id, provider, repository_id, repository_name, alert_key,
       fact_id, provider_repository_id, provider_alert_id, provider_alert_number,
       state, severity, rule_id, rule_name, rule_severity,
       cwes, tool_name, tool_version, category, dismissed_reason,
       file_path, start_line, end_line, commit_sha, ref,
       source_url, provider_created_at, provider_updated_at, closed_at, observed_at`

// secretScanningAlertColumns enforces the metadata-only security invariant at
// the SQL projection layer: no raw secret, snippet, SARIF message, or comment
// column exists or may ever be selected.
// #nosec G101 -- SQL column projection list for metadata-only secret-scanning alerts, not a credential
const secretScanningAlertColumns = `scope_id, provider, repository_id, repository_name, alert_key,
       fact_id, provider_repository_id, provider_alert_id, provider_alert_number,
       state, secret_type, secret_type_display_name, validity, resolution,
       push_protection_bypassed, publicly_leaked, multi_repo, location_type,
       file_path, start_line, end_line, commit_sha, ref,
       source_url, provider_created_at, provider_updated_at, closed_at, observed_at`

type sqlArgs struct{ values []any }

func (a *sqlArgs) add(v any) string {
	a.values = append(a.values, v)
	return fmt.Sprintf("$%d", len(a.values))
}

func whereClause(preds []string) string {
	if len(preds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(preds, "\n  AND ")
}

func sbomGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "repository_ids && "+args.add(array.Of(g.AllowedRepositoryIDs)))
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

func alertGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "repository_id = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+")")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// BuildListSBOMComponentsQuery returns the exact SQL statement and bound
// arguments executed against sbom_components_current. Partial index guards
// (`col <> ”`) are repeated alongside each equality predicate so Postgres
// proves partial-index eligibility under every plan mode.
func BuildListSBOMComponentsQuery(f SBOMComponentFilter) (string, []any) {
	args := &sqlArgs{}
	var preds []string
	m := f.Match
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.PURL != "" {
		preds = append(preds, "purl = "+args.add(m.PURL)+" AND purl <> ''")
	}
	if m.Ecosystem != "" {
		preds = append(preds, "ecosystem = "+args.add(m.Ecosystem)+" AND ecosystem <> ''")
	}
	if m.PackageName != "" {
		preds = append(preds, "package_name = "+args.add(m.PackageName)+" AND package_name <> ''")
	}
	if m.Version != "" {
		preds = append(preds, "version = "+args.add(m.Version)+" AND version <> ''")
	}
	if m.SubjectDigest != "" {
		preds = append(preds, "subject_digest = "+args.add(m.SubjectDigest)+" AND subject_digest <> ''")
	}
	if m.License != "" {
		preds = append(preds, "licenses @> ARRAY["+args.add(m.License)+"]::text[]")
	}
	if m.RepositoryID != "" {
		preds = append(preds, "repository_ids @> ARRAY["+args.add(m.RepositoryID)+"]::text[]")
	}
	if m.WorkloadID != "" {
		preds = append(preds, "workload_ids @> ARRAY["+args.add(m.WorkloadID)+"]::text[]")
	}
	if gp := sbomGrantPredicate(f.Grant, args); gp != "" {
		preds = append(preds, gp)
	}
	if f.After != nil {
		preds = append(preds, fmt.Sprintf("(scope_id, document_id, component_key) > (%s, %s, %s)",
			args.add(f.After.ScopeID), args.add(f.After.DocumentID), args.add(f.After.ComponentKey)))
	}
	query := "SELECT " + sbomComponentColumns +
		"\nFROM sbom_components_current" +
		whereClause(preds) +
		"\nORDER BY scope_id ASC, document_id ASC, component_key ASC\nLIMIT " + args.add(f.Limit)
	return query, args.values
}

// BuildListScanningAlertsQuery returns the exact SQL statement and bound
// arguments executed against security_scanning_alerts_current. Order is
// (provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC),
// matching security_scanning_alerts_current_kind_severity_idx and
// security_scanning_alerts_current_kind_updated_idx.
func BuildListScanningAlertsQuery(f ScanningAlertFilter) (string, []any) {
	cols := codeScanningAlertColumns
	if f.Match.AlertKind == AlertKindSecretScanning {
		cols = secretScanningAlertColumns
	}
	args := &sqlArgs{}
	m := f.Match
	preds := []string{"alert_kind = " + args.add(m.AlertKind)}
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Provider != "" {
		preds = append(preds, "provider = "+args.add(m.Provider))
	}
	if m.RepositoryID != "" {
		preds = append(preds, "repository_id = "+args.add(m.RepositoryID))
	}
	if m.State != "" {
		preds = append(preds, "state = "+args.add(m.State))
	}
	if m.Severity != "" {
		preds = append(preds, "severity = "+args.add(m.Severity)+" AND severity <> ''")
	}
	if m.RuleID != "" {
		preds = append(preds, "rule_id = "+args.add(m.RuleID)+" AND rule_id <> ''")
	}
	if m.SecretType != "" {
		preds = append(preds, "secret_type = "+args.add(m.SecretType)+" AND secret_type <> ''")
	}
	if m.Validity != "" {
		preds = append(preds, "validity = "+args.add(m.Validity))
	}
	if m.Resolution != "" {
		preds = append(preds, "resolution = "+args.add(m.Resolution))
	}
	if gp := alertGrantPredicate(f.Grant, args); gp != "" {
		preds = append(preds, gp)
	}
	if f.After != nil {
		preds = append(preds, alertCursorPredicate(f.After, args))
	}
	query := "SELECT " + cols +
		"\nFROM security_scanning_alerts_current" +
		whereClause(preds) +
		"\nORDER BY provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC\nLIMIT " + args.add(f.Limit)
	return query, args.values
}

// alertCursorPredicate seeks strictly past the last row under Postgres's
// default DESC (NULLS FIRST) ordering on provider_updated_at followed by the
// ascending tiebreak tuple.
func alertCursorPredicate(after *ScanningAlertKeyset, args *sqlArgs) string {
	keyP := args.add(after.AlertKey)
	scopeP := args.add(after.ScopeID)
	provP := args.add(after.Provider)
	repoP := args.add(after.RepositoryID)
	tie := fmt.Sprintf("(alert_key, scope_id, provider, repository_id) > (%s, %s, %s, %s)", keyP, scopeP, provP, repoP)
	if after.ProviderUpdatedAt == nil {
		return "(provider_updated_at IS NOT NULL OR (provider_updated_at IS NULL AND " + tie + "))"
	}
	tsP := args.add(after.ProviderUpdatedAt.UTC())
	return fmt.Sprintf("(provider_updated_at <= %s AND (provider_updated_at < %s OR (provider_updated_at = %s AND %s)))", tsP, tsP, tsP, tie)
}
