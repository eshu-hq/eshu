// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	maxSummaryGroups        = 200
	maxSummaryResponseBytes = 4096
)

const summaryResourceTypeExpr = "CASE WHEN trim(coalesce(rel.resource_type, '')) <> '' THEN rel.resource_type WHEN trim(coalesce(r.resource_type, '')) <> '' THEN r.resource_type ELSE 'unattributed' END"

type summaryGroupBy string

const (
	summaryGroupByAccountID     summaryGroupBy = "account_id"
	summaryGroupBySourceService summaryGroupBy = "source_service"
	summaryGroupBySeverity      summaryGroupBy = "severity"
	summaryGroupByFindingType   summaryGroupBy = "finding_type"
	summaryGroupByResourceType  summaryGroupBy = "resource_type"
	summaryGroupByCategory      summaryGroupBy = "category"
)

type parsedFindingsSummaryQuery struct {
	GroupBy summaryGroupBy
	Filters SecurityFindingsFilters
}

func parseFindingsSummaryQueryParams(r *http.Request) (parsedFindingsSummaryQuery, error) {
	filters, err := parseSharedFindingFilters(r)
	if err != nil {
		return parsedFindingsSummaryQuery{}, err
	}
	groupBy := summaryGroupByAccountID
	if q := r.URL.Query(); q.Has("group_by") {
		raw := strings.ToLower(strings.TrimSpace(q.Get("group_by")))
		switch summaryGroupBy(raw) {
		case summaryGroupByAccountID,
			summaryGroupBySourceService,
			summaryGroupBySeverity,
			summaryGroupByFindingType,
			summaryGroupByResourceType,
			summaryGroupByCategory:
			groupBy = summaryGroupBy(raw)
		default:
			return parsedFindingsSummaryQuery{}, fmt.Errorf(
				"group_by must be one of account_id, source_service, severity, finding_type, resource_type, category",
			)
		}
	}
	return parsedFindingsSummaryQuery{
		GroupBy: groupBy,
		Filters: filters,
	}, nil
}

const summaryReturnAggregates = `RETURN group_key AS key,
       count(*) AS count,
       sum(CASE WHEN sev = 'CRITICAL' THEN 1 ELSE 0 END) AS critical_count,
       sum(CASE WHEN sev = 'HIGH' THEN 1 ELSE 0 END) AS high_count,
       sum(CASE WHEN sev = 'MEDIUM' THEN 1 ELSE 0 END) AS medium_count,
       sum(CASE WHEN sev = 'LOW' THEN 1 ELSE 0 END) AS low_count,
       sum(CASE WHEN sev = 'INFORMATIONAL' THEN 1 ELSE 0 END) AS informational_count,
       sum(CASE WHEN has_exploit THEN 1 ELSE 0 END) AS exploit_available_count,
       sum(CASE WHEN has_fix THEN 1 ELSE 0 END) AS fix_available_count,
       sum(CASE WHEN is_deduped THEN 1 ELSE 0 END) AS cross_tool_deduped_count
ORDER BY count DESC, key ASC
LIMIT $max_groups`

// buildCloudSecurityFindingsSummaryTotalsQuery computes exact ungrouped
// distinct-finding totals and total distinct group count before any
// resource_type fan-out or group/byte-budget truncation.
func buildCloudSecurityFindingsSummaryTotalsQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsSummaryQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{Filters: pq.Filters})
	whereClause := strings.Join(predicates, " AND ")
	dedupClause := ""
	if pq.Filters.dedupDelegatedAdminEnabled() {
		dedupClause = "\n" + delegatedAdminDedupClause
	}

	if pq.GroupBy == summaryGroupByResourceType {
		cypher := "CALL {\n" +
			"  MATCH (f:CloudSecurityFinding)\n" +
			"  WHERE " + whereClause + dedupClause + "\n" +
			"  RETURN count(f) AS total_findings,\n" +
			"         sum(CASE WHEN coalesce(f.exploit_available, false) THEN 1 ELSE 0 END) AS exploit_available_count,\n" +
			"         sum(CASE WHEN coalesce(f.fix_available, false) THEN 1 ELSE 0 END) AS fix_available_count,\n" +
			"         sum(CASE WHEN size(coalesce(f.source_services, [])) > 1 THEN 1 ELSE 0 END) AS cross_tool_deduped_count,\n" +
			"         sum(CASE WHEN f.exploit_available IS NOT NULL THEN 1 ELSE 0 END) AS exploit_populated_count,\n" +
			"         sum(CASE WHEN f.fix_available IS NOT NULL THEN 1 ELSE 0 END) AS fix_populated_count\n" +
			"}\n" +
			"CALL {\n" +
			"  MATCH (f:CloudSecurityFinding)\n" +
			"  WHERE " + whereClause + dedupClause + "\n" +
			"  OPTIONAL MATCH (f)-[rel:AFFECTS]->(r:CloudResource)\n" +
			"  RETURN count(DISTINCT " + summaryResourceTypeExpr + ") AS total_groups\n" +
			"}\n" +
			"RETURN total_findings,\n" +
			"       exploit_available_count,\n" +
			"       fix_available_count,\n" +
			"       cross_tool_deduped_count,\n" +
			"       exploit_populated_count,\n" +
			"       fix_populated_count,\n" +
			"       total_groups"
		return cypher, params
	}

	groupExpr := summaryGroupKeyExpr(pq.GroupBy)
	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + whereClause + dedupClause + "\n" +
		"RETURN count(f) AS total_findings,\n" +
		"       sum(CASE WHEN coalesce(f.exploit_available, false) THEN 1 ELSE 0 END) AS exploit_available_count,\n" +
		"       sum(CASE WHEN coalesce(f.fix_available, false) THEN 1 ELSE 0 END) AS fix_available_count,\n" +
		"       sum(CASE WHEN size(coalesce(f.source_services, [])) > 1 THEN 1 ELSE 0 END) AS cross_tool_deduped_count,\n" +
		"       sum(CASE WHEN f.exploit_available IS NOT NULL THEN 1 ELSE 0 END) AS exploit_populated_count,\n" +
		"       sum(CASE WHEN f.fix_available IS NOT NULL THEN 1 ELSE 0 END) AS fix_populated_count,\n" +
		"       count(DISTINCT " + groupExpr + ") AS total_groups"
	return cypher, params
}

func buildCloudSecurityFindingsSummaryQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsSummaryQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{Filters: pq.Filters})
	params["max_groups"] = maxSummaryGroups + 1
	whereClause := strings.Join(predicates, " AND ")
	dedupClause := ""
	if pq.Filters.dedupDelegatedAdminEnabled() {
		dedupClause = "\n" + delegatedAdminDedupClause
	}

	if pq.GroupBy == summaryGroupByResourceType {
		cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + whereClause + dedupClause + "\n" +
			"OPTIONAL MATCH (f)-[rel:AFFECTS]->(r:CloudResource)\n" +
			"WITH DISTINCT " + summaryResourceTypeExpr + " AS group_key,\n" +
			"     f.uid AS fuid,\n" +
			"     coalesce(f.severity_label, 'UNKNOWN') AS sev,\n" +
			"     coalesce(f.exploit_available, false) AS has_exploit,\n" +
			"     coalesce(f.fix_available, false) AS has_fix,\n" +
			"     (size(coalesce(f.source_services, [])) > 1) AS is_deduped\n" +
			summaryReturnAggregates
		return cypher, params
	}

	groupExpr := summaryGroupKeyExpr(pq.GroupBy)
	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + whereClause + dedupClause + "\n" +
		"WITH " + groupExpr + " AS group_key,\n" +
		"     coalesce(f.severity_label, 'UNKNOWN') AS sev,\n" +
		"     coalesce(f.exploit_available, false) AS has_exploit,\n" +
		"     coalesce(f.fix_available, false) AS has_fix,\n" +
		"     (size(coalesce(f.source_services, [])) > 1) AS is_deduped\n" +
		summaryReturnAggregates
	return cypher, params
}

func summaryGroupKeyExpr(groupBy summaryGroupBy) string {
	switch groupBy {
	case summaryGroupByAccountID:
		return "coalesce(f.account_id, 'unknown')"
	case summaryGroupBySourceService:
		return "coalesce(f.source_service, 'unknown')"
	case summaryGroupBySeverity:
		return "coalesce(f.severity_label, 'UNKNOWN')"
	case summaryGroupByFindingType:
		return "coalesce(f.finding_type, 'unknown')"
	case summaryGroupByCategory:
		return "coalesce(f.category, 'uncategorized')"
	case summaryGroupByResourceType:
		return "'unattributed'"
	default:
		return "coalesce(f.account_id, 'unknown')"
	}
}

type decodedSummaryTotals struct {
	TotalFindings         int
	Totals                SecurityFindingsSummaryTotals
	ExploitPopulatedCount int
	FixPopulatedCount     int
	TotalGroups           int
}

type decodedSummaryAggregate struct {
	Groups                []SecurityFindingsSummaryGroup
	TotalFindings         int
	Totals                SecurityFindingsSummaryTotals
	ExploitPopulatedCount int
	FixPopulatedCount     int
	TotalGroups           int
	Truncated             bool
}

func decodeSummaryTotals(row map[string]any) decodedSummaryTotals {
	if row == nil {
		return decodedSummaryTotals{}
	}
	return decodedSummaryTotals{
		TotalFindings: intValue(row["total_findings"]),
		Totals: SecurityFindingsSummaryTotals{
			ExploitAvailable: intValue(row["exploit_available_count"]),
			FixAvailable:     intValue(row["fix_available_count"]),
			CrossToolDeduped: intValue(row["cross_tool_deduped_count"]),
		},
		ExploitPopulatedCount: intValue(row["exploit_populated_count"]),
		FixPopulatedCount:     intValue(row["fix_populated_count"]),
		TotalGroups:           intValue(row["total_groups"]),
	}
}

func decodeSummaryRows(totals decodedSummaryTotals, rows []map[string]any) decodedSummaryAggregate {
	out := decodedSummaryAggregate{
		Groups:                make([]SecurityFindingsSummaryGroup, 0, min(len(rows), maxSummaryGroups)),
		TotalFindings:         totals.TotalFindings,
		Totals:                totals.Totals,
		ExploitPopulatedCount: totals.ExploitPopulatedCount,
		FixPopulatedCount:     totals.FixPopulatedCount,
		TotalGroups:           totals.TotalGroups,
	}
	if len(rows) > maxSummaryGroups {
		out.Truncated = true
		rows = rows[:maxSummaryGroups]
	}
	for _, row := range rows {
		cnt := intValue(row["count"])
		crit := intValue(row["critical_count"])
		high := intValue(row["high_count"])
		med := intValue(row["medium_count"])
		low := intValue(row["low_count"])
		info := intValue(row["informational_count"])
		bySev := make(map[string]int, 5)
		if crit > 0 {
			bySev["CRITICAL"] = crit
		}
		if high > 0 {
			bySev["HIGH"] = high
		}
		if med > 0 {
			bySev["MEDIUM"] = med
		}
		if low > 0 {
			bySev["LOW"] = low
		}
		if info > 0 {
			bySev["INFORMATIONAL"] = info
		}
		knownSum := crit + high + med + low + info
		if cnt > knownSum {
			bySev["UNKNOWN"] = cnt - knownSum
		}

		out.Groups = append(out.Groups, SecurityFindingsSummaryGroup{
			Key:                   stringValue(row["key"]),
			Count:                 cnt,
			BySeverity:            bySev,
			ExploitAvailableCount: intValue(row["exploit_available_count"]),
			FixAvailableCount:     intValue(row["fix_available_count"]),
			CrossToolDedupedCount: intValue(row["cross_tool_deduped_count"]),
		})
	}
	if out.TotalGroups < len(out.Groups) {
		out.TotalGroups = len(out.Groups)
	}
	if out.TotalGroups > len(out.Groups) {
		out.Truncated = true
	}
	return out
}
