// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// incompleteCoverageLimit bounds one coverage read. A verdict exists per
// (scope, alert kind, provider), so the rows a caller can observe are
// already narrow; the limit keeps an unscoped production read bounded.
const incompleteCoverageLimit = 50

const coverageColumns = `scope_id, alert_kind, provider, generation_id, coverage_state,
       truncated, incomplete_reasons, observed_at`

func coverageAlertJoin(repoPred string) string {
	return "EXISTS (SELECT 1 FROM security_scanning_alerts_current AS a " +
		"WHERE a.scope_id = security_scanning_alert_coverage_current.scope_id " +
		"AND a.alert_kind = security_scanning_alert_coverage_current.alert_kind " +
		"AND a.provider = security_scanning_alert_coverage_current.provider " +
		"AND " + repoPred + ")"
}

// coverageAlertGrantPredicate scopes a correlated security_scanning_alerts_current
// alias `a` to the caller's grant, mirroring alertGrantPredicate so a caller
// observes a repository's coverage verdict only when it may see that
// repository's alerts under the grant.
func coverageAlertGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "a.scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "a.repository_id = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+")")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// coverageGrantPredicate scopes an unscoped-repository coverage read to the
// caller's grant. Coverage rows carry no repository_id, so a repository grant
// resolves through the scopes that hold alerts for an allowed repository.
func coverageGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+")")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, coverageAlertJoin("a.repository_id = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+")"))
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// coverageRepositoryGrantPredicate binds both an explicit repository filter and
// the caller's grant inside a single correlated EXISTS over
// security_scanning_alerts_current so neither unrelated allowed scopes nor
// other repositories sharing the same scope can bypass repository isolation.
func coverageRepositoryGrantPredicate(repositoryID string, g Grant, args *sqlArgs) string {
	if g.Empty() {
		return "FALSE"
	}
	cond := "a.repository_id = " + args.add(repositoryID)
	if gp := coverageAlertGrantPredicate(g, args); gp != "" {
		cond += " AND " + gp
	}
	return coverageAlertJoin(cond)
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
	if m.RepositoryID != "" {
		preds = append(preds, coverageRepositoryGrantPredicate(m.RepositoryID, f.Grant, args))
	} else if gp := coverageGrantPredicate(f.Grant, args); gp != "" {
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
// Both repoID and the caller's grant are enforced unconditionally inside the
// correlated alert lookup so unrelated allowed scopes never leak
// coverage_incomplete into another repository's posture.
func buildPostureCoverageQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := []string{
		"(coverage_state = 'incomplete' OR truncated)",
		coverageRepositoryGrantPredicate(repoID, grant, args),
	}
	query := "SELECT DISTINCT alert_kind\nFROM security_scanning_alert_coverage_current" +
		whereClause(preds) + "\nLIMIT " + args.add(incompleteCoverageLimit)
	return query, args.values
}
