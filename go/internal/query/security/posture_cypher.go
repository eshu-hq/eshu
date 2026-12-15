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
	routeSecurityPosture            = "/api/v0/security/posture"
	postureMaxCloudGroups           = 200
	postureMaxHardcodedSecretSample = 200
)

type parsedPostureQuery struct {
	Filters SecurityPostureFilters
}

func parsePostureQueryParams(r *http.Request) (parsedPostureQuery, error) {
	q := r.URL.Query()
	var filters SecurityPostureFilters
	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedPostureQuery{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		if err := validateTextFilter("account_id", v); err != nil {
			return parsedPostureQuery{}, err
		}
		filters.AccountID = v
	}
	if q.Has("environment") {
		v := strings.TrimSpace(q.Get("environment"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedPostureQuery{}, fmt.Errorf("environment must be 1..%d characters", maxFilterValueLength)
		}
		if err := validateTextFilter("environment", v); err != nil {
			return parsedPostureQuery{}, err
		}
		filters.Environment = v
	}
	return parsedPostureQuery{Filters: filters}, nil
}

// buildPostureCloudFindingsQuery aggregates active non-sample
// :CloudSecurityFinding nodes by (source_service, severity_label) using the
// same indexed predicates as GET /api/v0/security/findings/summary (excluding
// synthetic sample findings with f.is_sample = true via buildFindingPredicates).
func buildPostureCloudFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	accountID string,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{
		Filters: SecurityFindingsFilters{
			AccountID: accountID,
			Status:    "ACTIVE",
		},
	})
	params["max_groups"] = postureMaxCloudGroups
	var b strings.Builder
	b.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	b.WriteString(strings.Join(predicates, " AND "))
	b.WriteString("\nRETURN coalesce(f.source_service, 'unknown') AS source_service,\n")
	b.WriteString("       coalesce(f.severity_label, 'UNKNOWN') AS severity,\n")
	b.WriteString("       count(f) AS count,\n")
	b.WriteString("       sum(CASE WHEN coalesce(f.exploit_available, false) THEN 1 ELSE 0 END) AS exploit_available_count,\n")
	b.WriteString("       sum(CASE WHEN coalesce(f.fix_available, false) THEN 1 ELSE 0 END) AS fix_available_count,\n")
	b.WriteString("       sum(CASE WHEN size(coalesce(f.source_services, [])) > 1 THEN 1 ELSE 0 END) AS cross_tool_deduped_count\n")
	b.WriteString("ORDER BY count DESC, source_service ASC, severity ASC\n")
	b.WriteString("LIMIT $max_groups")
	return b.String(), params
}

// buildPostureToxicHostsQuery aggregates active :ToxicCombinationFinding nodes
// into one exact summary row using strictly indexed predicates (scope_id,
// account_id, or closed severity vocabulary).
func buildPostureToxicHostsQuery(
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
	var b strings.Builder
	b.WriteString("MATCH (f:ToxicCombinationFinding)\nWHERE ")
	b.WriteString(strings.Join(predicates, " AND "))
	b.WriteString("\nRETURN count(f) AS total_findings,\n")
	b.WriteString("       count(DISTINCT f.host_uid) AS unique_hosts,\n")
	b.WriteString("       sum(CASE WHEN f.severity = 'critical' THEN 1 ELSE 0 END) AS critical_count,\n")
	b.WriteString("       sum(CASE WHEN f.severity = 'high' THEN 1 ELSE 0 END) AS high_count,\n")
	b.WriteString("       sum(CASE WHEN f.severity = 'medium' THEN 1 ELSE 0 END) AS medium_count,\n")
	b.WriteString("       sum(CASE WHEN f.severity = 'low' THEN 1 ELSE 0 END) AS low_count")
	return b.String(), params
}

// postureK8sCoverageCypher computes global KubernetesWorkload coverage for
// unscoped callers. total_workloads reads the Neo4j label count store;
// linked_workloads (the k8s_workload_linked_pct numerator) counts distinct
// workloads with an outgoing :RUNS_IMAGE edge. live_bound_workloads
// (:BINDS_LIVE_WORKLOAD, workload -> WorkloadInstance) and
// gitops_synced_workloads (:SYNCS_RESOURCE, KubernetesGitOpsApplication ->
// workload) are observed_counts breakdowns only; they never widen the headline
// percentage. Every subquery anchors on a relationship-type scan, so the plan
// carries no NodeByLabelScan or AllNodesScan (#12852).
const postureK8sCoverageCypher = `CALL {
  MATCH (w:KubernetesWorkload)
  RETURN count(w) AS total_workloads
}
CALL {
  MATCH (w:KubernetesWorkload)-[:RUNS_IMAGE]->()
  RETURN count(DISTINCT w) AS linked_workloads
}
CALL {
  MATCH (w:KubernetesWorkload)-[:BINDS_LIVE_WORKLOAD]->()
  RETURN count(DISTINCT w) AS live_bound_workloads
}
CALL {
  MATCH ()-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)
  RETURN count(DISTINCT w) AS gitops_synced_workloads
}
RETURN total_workloads, linked_workloads, live_bound_workloads, gitops_synced_workloads`

// postureIaCCoverageCypher computes global CloudResource IaC ownership
// coverage for unscoped callers. total_cloud reads the Neo4j label count
// store; owned_cloud (the iac_owned_pct numerator) counts distinct
// CloudResources with an exact-ARN :APPLIED_AS edge from a
// TerraformStateResource. tag_correlated_cloud (:TAG_CORRELATED_WITH, tag
// match with confidence below 0.80) and derived_owned_cloud
// (:DERIVED_OWNED_BY to a Repository, source_confidence = 'derived') are
// observed_counts breakdowns only. DISTINCT is required on DERIVED_OWNED_BY
// because one CloudResource can carry an edge per scope_id and
// evidence_source, and the CloudResource label is pinned because the edge also
// starts from OciRegistryRepository. The earlier owning_repo_id branch is gone:
// no writer stamps CloudResource.owning_repo_id (#12852).
const postureIaCCoverageCypher = `CALL {
  MATCH (c:CloudResource)
  RETURN count(c) AS total_cloud
}
CALL {
  MATCH (:TerraformStateResource)-[:APPLIED_AS]->(c:CloudResource)
  RETURN count(DISTINCT c) AS owned_cloud
}
CALL {
  MATCH (:TerraformStateResource)-[:TAG_CORRELATED_WITH]->(c:CloudResource)
  RETURN count(DISTINCT c) AS tag_correlated_cloud
}
CALL {
  MATCH (c:CloudResource)-[:DERIVED_OWNED_BY]->(:Repository)
  RETURN count(DISTINCT c) AS derived_owned_cloud
}
RETURN total_cloud, owned_cloud, tag_correlated_cloud, derived_owned_cloud`

func decodePostureCloudFindings(rows []map[string]any) PostureCloudFindings {
	out := PostureCloudFindings{
		BySourceService: map[string]int{},
		BySeverity:      map[string]int{},
		Available:       true,
	}
	for _, row := range rows {
		cnt := intValue(row["count"])
		if cnt <= 0 {
			continue
		}
		svc := stringValue(row["source_service"])
		if svc == "" {
			svc = "unknown"
		}
		sev := stringValue(row["severity"])
		if sev == "" {
			sev = "UNKNOWN"
		}
		out.TotalFindings += cnt
		out.BySourceService[svc] += cnt
		out.BySeverity[sev] += cnt
		out.ExploitAvailable += intValue(row["exploit_available_count"])
		out.FixAvailable += intValue(row["fix_available_count"])
		out.CrossToolDeduped += intValue(row["cross_tool_deduped_count"])
	}
	return out
}

func decodePostureToxicHosts(row map[string]any) PostureToxicHosts {
	out := PostureToxicHosts{
		BySeverity: map[string]int{},
		Available:  true,
	}
	if row == nil {
		return out
	}
	out.TotalFindings = intValue(row["total_findings"])
	out.UniqueHosts = intValue(row["unique_hosts"])
	if v := intValue(row["critical_count"]); v > 0 {
		out.BySeverity["critical"] = v
	}
	if v := intValue(row["high_count"]); v > 0 {
		out.BySeverity["high"] = v
	}
	if v := intValue(row["medium_count"]); v > 0 {
		out.BySeverity["medium"] = v
	}
	if v := intValue(row["low_count"]); v > 0 {
		out.BySeverity["low"] = v
	}
	return out
}
