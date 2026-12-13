// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	routeSecurityRemediationTopActions = "/api/v0/security/remediation/top-actions"
	// DefaultRemediationLimit is the default top-N remediation count.
	DefaultRemediationLimit = 10
	// MaxRemediationLimit is the maximum top-N remediation count.
	MaxRemediationLimit = 50
	// MaxRemediationOffset is the maximum pagination offset for top remediation actions.
	MaxRemediationOffset = 1000

	remediationMaxCodeFindings    = 250
	remediationMaxCloudFindings   = 250
	remediationMaxToxicFindings   = 200
	remediationMaxSecretSample    = 100
	remediationMaxEvidenceHandles = 20
)

type parsedRemediationQuery struct {
	Limit   int
	Offset  int
	Filters SecurityPostureFilters
}

func parseRemediationQueryParams(r *http.Request) (parsedRemediationQuery, error) {
	postureQ, err := parsePostureQueryParams(r)
	if err != nil {
		return parsedRemediationQuery{}, err
	}
	out := parsedRemediationQuery{
		Limit:   DefaultRemediationLimit,
		Offset:  0,
		Filters: postureQ.Filters,
	}
	q := r.URL.Query()
	if q.Has("limit") {
		raw := strings.TrimSpace(q.Get("limit"))
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > MaxRemediationLimit {
			return parsedRemediationQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxRemediationLimit)
		}
		out.Limit = v
	}
	if q.Has("offset") {
		raw := strings.TrimSpace(q.Get("offset"))
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > MaxRemediationOffset {
			return parsedRemediationQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", MaxRemediationOffset)
		}
		out.Offset = v
	}
	return out, nil
}

// buildRemediationCloudFindingsQuery reads bounded active :CloudSecurityFinding
// nodes ordered by severity_rank DESC via strictly indexed predicates.
func buildRemediationCloudFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	accountID string,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{
		Filters: SecurityFindingsFilters{
			AccountID: accountID,
			Status:    "ACTIVE",
		},
	})
	params["limit"] = remediationMaxCloudFindings
	var b strings.Builder
	b.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	b.WriteString(strings.Join(predicates, " AND "))
	b.WriteString("\nRETURN f.uid AS uid,\n")
	b.WriteString("       coalesce(f.source_service, '') AS source_service,\n")
	b.WriteString("       coalesce(f.account_id, '') AS account_id,\n")
	b.WriteString("       coalesce(f.finding_type, '') AS finding_type,\n")
	b.WriteString("       coalesce(f.category, '') AS category,\n")
	b.WriteString("       coalesce(f.title, '') AS title,\n")
	b.WriteString("       coalesce(f.severity_label, 'UNKNOWN') AS severity_label,\n")
	b.WriteString("       coalesce(f.severity_rank, 0) AS severity_rank,\n")
	b.WriteString("       coalesce(f.cve_id, '') AS cve_id,\n")
	b.WriteString("       f.exploit_available AS exploit_available,\n")
	b.WriteString("       f.fix_available AS fix_available\n")
	b.WriteString("ORDER BY coalesce(f.severity_rank, 0) DESC, f.uid ASC\n")
	b.WriteString("LIMIT $limit")
	return b.String(), params
}

// buildRemediationToxicFindingsQuery reads bounded active :ToxicCombinationFinding
// nodes ordered by risk_score DESC via strictly indexed predicates.
func buildRemediationToxicFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	accountID string,
	environment string,
) (string, map[string]any) {
	predicates, params := buildToxicCombinationPredicates(access, parsedQuery{
		Filters: Filters{
			Account:     accountID,
			Environment: environment,
		},
	})
	params["limit"] = remediationMaxToxicFindings
	var b strings.Builder
	b.WriteString("MATCH (f:ToxicCombinationFinding)\nWHERE ")
	b.WriteString(strings.Join(predicates, " AND "))
	b.WriteString("\nRETURN f.uid AS uid,\n")
	b.WriteString("       coalesce(f.rule_id, '') AS rule_id,\n")
	b.WriteString("       coalesce(f.title, '') AS title,\n")
	b.WriteString("       coalesce(f.severity, '') AS severity,\n")
	b.WriteString("       coalesce(f.risk_score, 0) AS risk_score,\n")
	b.WriteString("       coalesce(f.factor_count, 0) AS factor_count,\n")
	b.WriteString("       coalesce(f.host_uid, '') AS host_uid,\n")
	b.WriteString("       coalesce(f.account_id, '') AS account_id,\n")
	b.WriteString("       coalesce(f.environment, '') AS environment\n")
	b.WriteString("ORDER BY coalesce(f.risk_score, 0) DESC, coalesce(f.factor_count, 0) DESC, f.uid ASC\n")
	b.WriteString("LIMIT $limit")
	return b.String(), params
}

func extractFindingCVEID(row map[string]any) string {
	if cve := strings.ToUpper(strings.TrimSpace(stringValue(row["cve_id"]))); strings.HasPrefix(cve, "CVE-") {
		return cve
	}
	ft := strings.TrimSpace(stringValue(row["finding_type"]))
	if idx := strings.Index(strings.ToUpper(ft), "CVE-"); idx >= 0 {
		cand := strings.ToUpper(strings.TrimSpace(ft[idx:]))
		if slash := strings.IndexAny(cand, "/ \t"); slash > 0 {
			cand = cand[:slash]
		}
		if strings.HasPrefix(cand, "CVE-") {
			return cand
		}
	}
	return ""
}
