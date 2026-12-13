// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultRemediationResourcesLimit is the default page size for
	// GET /api/v0/security/remediation/resources.
	DefaultRemediationResourcesLimit = 25
	// MaxRemediationResourcesLimit is the maximum page size for
	// GET /api/v0/security/remediation/resources.
	MaxRemediationResourcesLimit = 100
	// collectorFindingCap is the per-account/service collector finding ceiling.
	collectorFindingCap = 500
)

// RemediationResourcesFilters echoes validated filters for
// GET /api/v0/security/remediation/resources.
type RemediationResourcesFilters struct {
	AccountID    string `json:"account_id,omitempty"`
	Region       string `json:"region,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	Severity     string `json:"severity,omitempty"`
}

// CappedAccountFeed identifies an account + source_service pair that reached
// the 500-finding collector cap.
type CappedAccountFeed struct {
	AccountID     string `json:"account_id"`
	AccountName   string `json:"account_name,omitempty"`
	SourceService string `json:"source_service"`
	ObservedCount int    `json:"observed_count"`
}

// RemediationResourceItem summarizes per-resource findings, ownership, and
// toxic combination exposure for GET /api/v0/security/remediation/resources.
type RemediationResourceItem struct {
	ResourceUID           string         `json:"resource_uid"`
	ResourceARN           string         `json:"resource_arn,omitempty"`
	ResourceID            string         `json:"resource_id,omitempty"`
	ResourceType          string         `json:"resource_type,omitempty"`
	ResourceName          string         `json:"resource_name,omitempty"`
	AccountID             string         `json:"account_id,omitempty"`
	AccountName           string         `json:"account_name,omitempty"`
	Region                string         `json:"region,omitempty"`
	TotalFindings         int            `json:"total_findings"`
	Inspector2Count       int            `json:"inspector2_count"`
	GuardDutyCount        int            `json:"guardduty_count"`
	SecurityHubCount      int            `json:"securityhub_count"`
	OtherFindingsCount    int            `json:"other_findings_count,omitempty"`
	BySeverity            map[string]int `json:"by_severity"`
	ExploitAvailableCount int            `json:"exploit_available_count"`
	FixAvailableCount     int            `json:"fix_available_count"`
	RepoID                string         `json:"repo_id,omitempty"`
	RepoSlug              string         `json:"repo_slug,omitempty"`
	EffectiveOwner        string         `json:"effective_owner,omitempty"`
	TerraformStateAddress string         `json:"terraform_state_address,omitempty"`
	ToxicRiskScore        int            `json:"toxic_risk_score"`
	CollectorCapReached   bool           `json:"collector_cap_reached"`
}

// RemediationResourcesResponse is the data payload returned by
// GET /api/v0/security/remediation/resources.
type RemediationResourcesResponse struct {
	Resources           []RemediationResourceItem   `json:"resources"`
	Count               int                         `json:"count"`
	Limit               int                         `json:"limit"`
	Offset              int                         `json:"offset"`
	NextOffset          *int                        `json:"next_offset"`
	Truncated           bool                        `json:"truncated"`
	Pagination          pagination.Metadata         `json:"pagination"`
	CollectorCapReached bool                        `json:"collector_cap_reached"`
	CappedAccounts      []CappedAccountFeed         `json:"capped_accounts,omitempty"`
	Filters             RemediationResourcesFilters `json:"filters"`
	Scoped              bool                        `json:"scoped,omitempty"`
}

type parsedRemediationResourcesQuery struct {
	Filters RemediationResourcesFilters
	Limit   int
	Offset  int
}

func parseRemediationResourcesParams(r *http.Request) (parsedRemediationResourcesQuery, error) {
	q := r.URL.Query()
	pq := parsedRemediationResourcesQuery{
		Limit:  DefaultRemediationResourcesLimit,
		Offset: 0,
	}
	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.AccountID = v
	}
	if q.Has("region") {
		v := strings.TrimSpace(q.Get("region"))
		if v == "" || len(v) > 64 {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("region must be 1..64 characters")
		}
		pq.Filters.Region = v
	}
	if q.Has("resource_type") {
		v := strings.TrimSpace(q.Get("resource_type"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("resource_type must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.ResourceType = v
	}
	if q.Has("severity") {
		v := strings.ToUpper(strings.TrimSpace(q.Get("severity")))
		if _, ok := allowedFindingSeverities[v]; !ok {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("severity must be one of CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL")
		}
		pq.Filters.Severity = v
	}
	if q.Has("limit") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || v < 1 || v > MaxRemediationResourcesLimit {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxRemediationResourcesLimit)
		}
		pq.Limit = v
	}
	if q.Has("offset") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
		if err != nil || v < 0 || v > maxOffset {
			return parsedRemediationResourcesQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", maxOffset)
		}
		pq.Offset = v
	}
	return pq, nil
}

func buildRemediationResourcesRollupQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedRemediationResourcesQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{
		Filters: SecurityFindingsFilters{
			AccountID: pq.Filters.AccountID,
			Region:    pq.Filters.Region,
			Severity:  pq.Filters.Severity,
			Status:    "ACTIVE",
		},
	})
	params["offset"] = pq.Offset
	params["limit_plus_one"] = pq.Limit + 1

	var resourceWhere string
	if pq.Filters.ResourceType != "" {
		params["resource_type"] = pq.Filters.ResourceType
		resourceWhere = "\n  AND r.resource_type = $resource_type"
	}

	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + strings.Join(predicates, " AND ") + "\n" +
		delegatedAdminDedupClause + "\n" +
		"MATCH (f)-[:AFFECTS]->(r:CloudResource)\n" +
		"WHERE r.uid IS NOT NULL" + resourceWhere + "\n" +
		"WITH DISTINCT r, f\n" +
		"RETURN r.uid AS resource_uid,\n" +
		"       coalesce(r.arn, '') AS resource_arn,\n" +
		"       coalesce(r.resource_id, '') AS resource_id,\n" +
		"       coalesce(r.resource_type, '') AS resource_type,\n" +
		"       coalesce(r.name, '') AS resource_name,\n" +
		"       coalesce(min(r.account_id), min(f.account_id), '') AS account_id,\n" +
		"       coalesce(min(r.region), min(f.region), '') AS region,\n" +
		"       coalesce(r.owning_repo_id, '') AS owning_repo_id,\n" +
		"       count(DISTINCT f.uid) AS total_findings,\n" +
		"       sum(CASE WHEN toLower(coalesce(f.source_service, '')) = 'inspector2' OR 'inspector2' IN coalesce(f.source_services, []) THEN 1 ELSE 0 END) AS inspector2_count,\n" +
		"       sum(CASE WHEN toLower(coalesce(f.source_service, '')) = 'guardduty' OR 'guardduty' IN coalesce(f.source_services, []) THEN 1 ELSE 0 END) AS guardduty_count,\n" +
		"       sum(CASE WHEN toLower(coalesce(f.source_service, '')) = 'securityhub' OR 'securityhub' IN coalesce(f.source_services, []) THEN 1 ELSE 0 END) AS securityhub_count,\n" +
		"       sum(CASE WHEN coalesce(f.severity_label, '') = 'CRITICAL' THEN 1 ELSE 0 END) AS critical_count,\n" +
		"       sum(CASE WHEN coalesce(f.severity_label, '') = 'HIGH' THEN 1 ELSE 0 END) AS high_count,\n" +
		"       sum(CASE WHEN coalesce(f.severity_label, '') = 'MEDIUM' THEN 1 ELSE 0 END) AS medium_count,\n" +
		"       sum(CASE WHEN coalesce(f.severity_label, '') = 'LOW' THEN 1 ELSE 0 END) AS low_count,\n" +
		"       sum(CASE WHEN coalesce(f.severity_label, '') = 'INFORMATIONAL' THEN 1 ELSE 0 END) AS informational_count,\n" +
		"       sum(CASE WHEN coalesce(f.exploit_available, false) THEN 1 ELSE 0 END) AS exploit_available_count,\n" +
		"       sum(CASE WHEN coalesce(f.fix_available, false) THEN 1 ELSE 0 END) AS fix_available_count,\n" +
		"       max(coalesce(f.severity_rank, 0)) AS max_severity_rank\n" +
		"ORDER BY critical_count DESC, high_count DESC, total_findings DESC, max_severity_rank DESC, resource_uid ASC\n" +
		"SKIP $offset LIMIT $limit_plus_one"

	return cypher, params
}

func buildCollectorCapProbeQuery(
	access querycontract.RepositoryAccessFilter,
	accountID string,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, parsedFindingsQuery{
		Filters: SecurityFindingsFilters{
			AccountID: accountID,
			Status:    "ACTIVE",
		},
	})
	params["cap_threshold"] = collectorFindingCap
	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " + strings.Join(predicates, " AND ") + "\n" +
		"WITH coalesce(f.account_id, '') AS account_id,\n" +
		"     toLower(coalesce(f.source_service, 'unknown')) AS source_service,\n" +
		"     count(f) AS observed_count\n" +
		"WHERE account_id <> '' AND observed_count >= $cap_threshold\n" +
		"RETURN account_id, source_service, observed_count\n" +
		"ORDER BY account_id ASC, source_service ASC\n" +
		"LIMIT 100"
	return cypher, params
}

// buildRemediationResourceTFStateQuery hydrates Terraform state addresses for a
// page of resources via CloudResource(uid) unique index seeks, enforcing
// allowed_scope_ids when the caller is scoped.
func buildRemediationResourceTFStateQuery(
	access querycontract.RepositoryAccessFilter,
	resourceUIDs []string,
) (string, map[string]any) {
	params := map[string]any{
		"resource_uids": resourceUIDs,
	}
	scopeFilter := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeFilter = "\nWHERE tsr.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $resource_uids AS target_uid\n" +
		"MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(r:CloudResource {uid: target_uid})" + scopeFilter + "\n" +
		"RETURN target_uid AS resource_uid,\n" +
		"       coalesce(tsr.address, tsr.name, '') AS terraform_state_address\n" +
		"ORDER BY target_uid ASC, terraform_state_address ASC"
	return cypher, params
}

// remediationResourceTFRepoCypher resolves owning repository IDs from matched
// Terraform HCL declarations for resources lacking r.owning_repo_id.
const remediationResourceTFRepoCypher = `UNWIND $resource_uids AS target_uid
MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(r:CloudResource {uid: target_uid})
MATCH (tr:TerraformResource)-[:MATCHES_STATE]->(tsr)
WHERE trim(coalesce(tr.repo_id, '')) <> ''
RETURN target_uid AS resource_uid,
       tr.repo_id AS repo_id
ORDER BY target_uid ASC, repo_id ASC`

// remediationResourceReposCypher hydrates repository slugs and last-match-wins
// CODEOWNERS effective_owner for owning repositories.
const remediationResourceReposCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (repo:Repository {id: target_repo_id})
RETURN repo.id AS repo_id,
       coalesce(repo.name, '') AS repo_slug,
       coalesce(repo.remote_url, '') AS remote_url
ORDER BY repo.id ASC`

// remediationResourceCodeownersCypher reads last-match-wins CODEOWNERS teams
// for owning repositories.
const remediationResourceCodeownersCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (repo:Repository {id: target_repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
RETURN repo.id AS repo_id,
       coalesce(team.ref, team.name, '') AS owner_ref,
       coalesce(rel.order_index, 0) AS order_index
ORDER BY repo.id ASC, order_index DESC, owner_ref ASC`

// remediationResourceToxicScoreCypher reads peak toxic risk score per resource
// via the toxic_combination_finding_host_uid index.
func buildRemediationResourceToxicScoreQuery(
	access querycontract.RepositoryAccessFilter,
	resourceUIDs []string,
) (string, map[string]any) {
	params := map[string]any{
		"resource_uids": resourceUIDs,
	}
	scopeFilter := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeFilter = "\nWHERE t.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $resource_uids AS target_uid\n" +
		"MATCH (t:ToxicCombinationFinding {host_uid: target_uid})" + scopeFilter + "\n" +
		"RETURN target_uid AS resource_uid,\n" +
		"       max(coalesce(t.risk_score, 0)) AS toxic_risk_score\n" +
		"ORDER BY target_uid ASC"
	return cypher, params
}
