// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const maxSummaryGroups = 200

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
       sum(CASE WHEN is_deduped THEN 1 ELSE 0 END) AS cross_tool_deduped_count,
       sum(CASE WHEN exploit_populated THEN 1 ELSE 0 END) AS exploit_populated_count,
       sum(CASE WHEN fix_populated THEN 1 ELSE 0 END) AS fix_populated_count
ORDER BY count DESC, key ASC
LIMIT $max_groups`

func buildCloudSecurityFindingsSummaryQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsSummaryQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{Filters: pq.Filters})
	params["max_groups"] = maxSummaryGroups + 1
	whereClause := strings.Join(predicates, " AND ")

	if pq.GroupBy == summaryGroupByResourceType {
		cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + whereClause + "\n" +
			"OPTIONAL MATCH (f)-[rel:AFFECTS]->(r:CloudResource)\n" +
			"WITH DISTINCT coalesce(rel.resource_type, r.resource_type, 'unattributed') AS group_key,\n" +
			"     f.uid AS fuid,\n" +
			"     coalesce(f.severity_label, 'UNKNOWN') AS sev,\n" +
			"     coalesce(f.exploit_available, false) AS has_exploit,\n" +
			"     coalesce(f.fix_available, false) AS has_fix,\n" +
			"     (f.exploit_available IS NOT NULL) AS exploit_populated,\n" +
			"     (f.fix_available IS NOT NULL) AS fix_populated,\n" +
			"     (size(coalesce(f.source_services, [])) > 1) AS is_deduped\n" +
			summaryReturnAggregates
		return cypher, params
	}

	groupExpr := summaryGroupKeyExpr(pq.GroupBy)
	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + whereClause + "\n" +
		"WITH " + groupExpr + " AS group_key,\n" +
		"     coalesce(f.severity_label, 'UNKNOWN') AS sev,\n" +
		"     coalesce(f.exploit_available, false) AS has_exploit,\n" +
		"     coalesce(f.fix_available, false) AS has_fix,\n" +
		"     (f.exploit_available IS NOT NULL) AS exploit_populated,\n" +
		"     (f.fix_available IS NOT NULL) AS fix_populated,\n" +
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

type decodedSummaryAggregate struct {
	Groups                []SecurityFindingsSummaryGroup
	TotalFindings         int
	Totals                SecurityFindingsSummaryTotals
	ExploitPopulatedCount int
	FixPopulatedCount     int
	Truncated             bool
}

func decodeSummaryRows(rows []map[string]any) decodedSummaryAggregate {
	out := decodedSummaryAggregate{
		Groups: make([]SecurityFindingsSummaryGroup, 0, min(len(rows), maxSummaryGroups)),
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

		exploitCnt := intValue(row["exploit_available_count"])
		fixCnt := intValue(row["fix_available_count"])
		dedupCnt := intValue(row["cross_tool_deduped_count"])

		out.Groups = append(out.Groups, SecurityFindingsSummaryGroup{
			Key:                   stringValue(row["key"]),
			Count:                 cnt,
			BySeverity:            bySev,
			ExploitAvailableCount: exploitCnt,
			FixAvailableCount:     fixCnt,
			CrossToolDedupedCount: dedupCnt,
		})
		out.TotalFindings += cnt
		out.Totals.ExploitAvailable += exploitCnt
		out.Totals.FixAvailable += fixCnt
		out.Totals.CrossToolDeduped += dedupCnt
		out.ExploitPopulatedCount += intValue(row["exploit_populated_count"])
		out.FixPopulatedCount += intValue(row["fix_populated_count"])
	}
	return out
}
