// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// incompleteCoverageLimit bounds one coverage read. A verdict exists per
// (scope, alert kind, provider), so the rows a caller can observe are
// already narrow; the limit keeps an unscoped production read bounded.
const incompleteCoverageLimit = 50

const coverageColumns = `scope_id, alert_kind, provider, generation_id, coverage_state,
       truncated, incomplete_reasons, observed_at`

// coverageGrantPredicate scopes a coverage read to the caller's grant.
// Coverage rows carry no repository_id, so a repository grant (or an
// explicit repository filter) resolves through the scopes that hold alerts
// for an allowed repository: a caller learns a scope was page-capped only
// when it may already see that scope's alerts.
func coverageGrantPredicate(g Grant, repositoryID, alertKind string, args *sqlArgs) string {
	if g.AllScopes && repositoryID == "" {
		return ""
	}
	arms := make([]string, 0, 2)
	if !g.AllScopes && len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	repos := append([]string(nil), g.AllowedRepositoryIDs...)
	if repositoryID != "" {
		repos = []string{repositoryID}
	}
	if len(repos) > 0 {
		arms = append(arms, "EXISTS (SELECT 1 FROM security_scanning_alerts_current AS a "+
			"WHERE a.scope_id = security_scanning_alert_coverage_current.scope_id "+
			"AND a.alert_kind = "+args.add(alertKind)+
			" AND a.repository_id = ANY("+args.add(array.Of(repos))+"))")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// BuildListIncompleteScanningAlertCoverageQuery returns the exact SQL and
// arguments that list incomplete coverage verdicts for one alert kind: the
// scopes whose latest generation was bounded (#12785).
func BuildListIncompleteScanningAlertCoverageQuery(f ScanningAlertFilter) (string, []any) {
	args := &sqlArgs{}
	m := f.Match
	preds := []string{
		"alert_kind = " + args.add(m.AlertKind),
		// A verdict persisted as complete but truncated is still bounded
		// coverage; list it rather than trusting the state label alone.
		"(coverage_state = 'incomplete' OR truncated)",
	}
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Provider != "" {
		preds = append(preds, "provider = "+args.add(m.Provider))
	}
	if gp := coverageGrantPredicate(f.Grant, m.RepositoryID, m.AlertKind, args); gp != "" {
		preds = append(preds, gp)
	}
	query := "SELECT " + coverageColumns +
		"\nFROM security_scanning_alert_coverage_current" +
		whereClause(preds) +
		"\nORDER BY scope_id ASC, provider ASC\nLIMIT " + args.add(incompleteCoverageLimit)
	return query, args.values
}

// buildPostureCoverageQuery returns the alert kinds whose latest generation
// covering repoID was incomplete, for the service-story posture section.
// The repository resolves to coverage scopes through the alert rows the
// caller may already see, or through its allowed scopes.
func buildPostureCoverageQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := []string{"(coverage_state = 'incomplete' OR truncated)"}
	repoAllowed := grant.AllScopes || slices.Contains(grant.AllowedRepositoryIDs, repoID)
	arms := make([]string, 0, 2)
	if repoAllowed {
		arms = append(arms, "EXISTS (SELECT 1 FROM security_scanning_alerts_current AS a "+
			"WHERE a.scope_id = security_scanning_alert_coverage_current.scope_id "+
			"AND a.alert_kind = security_scanning_alert_coverage_current.alert_kind "+
			"AND a.repository_id = "+args.add(repoID)+")")
	}
	if !grant.AllScopes && len(grant.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(grant.AllowedScopeIDs))+")")
	}
	if len(arms) == 0 {
		preds = append(preds, "FALSE")
	} else {
		preds = append(preds, "("+joinOr(arms)+")")
	}
	query := "SELECT DISTINCT alert_kind\nFROM security_scanning_alert_coverage_current" +
		whereClause(preds) + "\nLIMIT " + args.add(incompleteCoverageLimit)
	return query, args.values
}
