// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

type parsedFindingsQuery struct {
	Filters SecurityFindingsFilters
	View    string // full (default) or compact; list endpoint only
	Limit   int
	Offset  int
}

var allowedFindingSeverities = map[string]struct{}{
	"CRITICAL":      {},
	"HIGH":          {},
	"MEDIUM":        {},
	"LOW":           {},
	"INFORMATIONAL": {},
}

var allowedFindingStatuses = map[string][]string{
	"ACTIVE":   {"ACTIVE"},
	"ARCHIVED": {"ARCHIVED"},
	"ALL":      {"ACTIVE", "ARCHIVED"},
}

var allowedFindingSorts = map[string]string{
	"severity":         "ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC",
	"last_seen_desc":   "ORDER BY coalesce(f.last_seen_at, '') DESC, coalesce(f.severity_rank, 0) DESC, f.uid ASC",
	"event_count_desc": "ORDER BY coalesce(f.event_count, 0) DESC, coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC",
}

func parseSharedFindingFilters(r *http.Request) (SecurityFindingsFilters, error) {
	q := r.URL.Query()
	filters := SecurityFindingsFilters{
		Status: "ACTIVE",
	}
	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return SecurityFindingsFilters{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		filters.AccountID = v
	}
	if q.Has("region") {
		v := strings.TrimSpace(q.Get("region"))
		if v == "" || len(v) > 64 {
			return SecurityFindingsFilters{}, fmt.Errorf("region must be 1..64 characters")
		}
		filters.Region = v
	}
	if q.Has("source_service") {
		v := strings.ToLower(strings.TrimSpace(q.Get("source_service")))
		if v == "" || len(v) > 64 {
			return SecurityFindingsFilters{}, fmt.Errorf("source_service must be 1..64 characters")
		}
		filters.SourceService = v
	}
	if q.Has("category") {
		v := strings.ToLower(strings.TrimSpace(q.Get("category")))
		if v == "" || len(v) > 64 {
			return SecurityFindingsFilters{}, fmt.Errorf("category must be 1..64 characters")
		}
		filters.Category = v
	}
	if q.Has("finding_type") {
		v := strings.TrimSpace(q.Get("finding_type"))
		if v == "" || len(v) > maxFindingTypeFilterLength {
			return SecurityFindingsFilters{}, fmt.Errorf("finding_type must be 1..%d characters", maxFindingTypeFilterLength)
		}
		filters.FindingType = v
	}
	var (
		sinceTime, untilTime           time.Time
		hasSince, hasUntil             bool
		firstSinceTime, firstUntilTime time.Time
		hasFirstSince, hasFirstUntil   bool
	)
	for _, tf := range []struct {
		name string
		dst  *string
		ts   *time.Time
		seen *bool
	}{
		{"since", &filters.Since, &sinceTime, &hasSince},
		{"until", &filters.Until, &untilTime, &hasUntil},
		{"first_seen_since", &filters.FirstSeenSince, &firstSinceTime, &hasFirstSince},
		{"first_seen_until", &filters.FirstSeenUntil, &firstUntilTime, &hasFirstUntil},
	} {
		if q.Has(tf.name) {
			raw := strings.TrimSpace(q.Get(tf.name))
			parsed, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				return SecurityFindingsFilters{}, fmt.Errorf("%s must be a valid RFC 3339 timestamp", tf.name)
			}
			utc := parsed.UTC()
			*tf.dst = utc.Format(secfinding.CanonicalTimestampLayout)
			*tf.ts = utc
			*tf.seen = true
		}
	}
	if hasSince && hasUntil && sinceTime.After(untilTime) {
		return SecurityFindingsFilters{}, fmt.Errorf("since must be less than or equal to until")
	}
	if hasFirstSince && hasFirstUntil && firstSinceTime.After(firstUntilTime) {
		return SecurityFindingsFilters{}, fmt.Errorf("first_seen_since must be less than or equal to first_seen_until")
	}
	for _, af := range []struct {
		name   string
		maxLen int
		dst    *string
	}{
		{"remote_ip", maxFilterValueLength, &filters.RemoteIP},
		{"principal_arn", maxResourceFilterLength, &filters.PrincipalARN},
		{"access_key_id", maxFilterValueLength, &filters.AccessKeyID},
		{"role_session_name", maxFilterValueLength, &filters.RoleSessionName},
	} {
		if q.Has(af.name) {
			v := strings.TrimSpace(q.Get(af.name))
			if v == "" || len(v) > af.maxLen {
				return SecurityFindingsFilters{}, fmt.Errorf("%s must be 1..%d characters", af.name, af.maxLen)
			}
			*af.dst = v
		}
	}
	if q.Has("severity") {
		v := strings.ToUpper(strings.TrimSpace(q.Get("severity")))
		if _, ok := allowedFindingSeverities[v]; !ok {
			return SecurityFindingsFilters{}, fmt.Errorf("severity must be one of CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL")
		}
		filters.Severity = v
	}
	if q.Has("status") {
		v := strings.ToUpper(strings.TrimSpace(q.Get("status")))
		if _, ok := allowedFindingStatuses[v]; !ok {
			return SecurityFindingsFilters{}, fmt.Errorf("status must be one of ACTIVE, ARCHIVED, ALL")
		}
		filters.Status = v
	}
	for _, bf := range []struct {
		name string
		dst  **bool
	}{
		{"exploit_available", &filters.ExploitAvailable},
		{"fix_available", &filters.FixAvailable},
		{"deduped_only", &filters.DedupedOnly},
		{"dedup_delegated_admin", &filters.DedupDelegatedAdmin},
		{"include_samples", &filters.IncludeSamples},
	} {
		if q.Has(bf.name) {
			raw := strings.ToLower(strings.TrimSpace(q.Get(bf.name)))
			if raw != "true" && raw != "false" {
				return SecurityFindingsFilters{}, fmt.Errorf("%s must be true or false", bf.name)
			}
			val := raw == "true"
			*bf.dst = &val
		}
	}
	return filters, nil
}

func parseFindingsQueryParams(r *http.Request) (parsedFindingsQuery, error) {
	filters, err := parseSharedFindingFilters(r)
	if err != nil {
		return parsedFindingsQuery{}, err
	}
	q := r.URL.Query()
	pq := parsedFindingsQuery{
		Limit:   DefaultFindingsLimit,
		Offset:  0,
		View:    "full",
		Filters: filters,
	}
	if q.Has("view") {
		v := strings.ToLower(strings.TrimSpace(q.Get("view")))
		if v != "compact" && v != "full" {
			return parsedFindingsQuery{}, fmt.Errorf("view must be compact or full")
		}
		pq.View = v
		pq.Filters.View = v
	}
	if q.Has("resource") {
		v := strings.TrimSpace(q.Get("resource"))
		if v == "" || len(v) > maxResourceFilterLength {
			return parsedFindingsQuery{}, fmt.Errorf("resource must be 1..%d characters", maxResourceFilterLength)
		}
		pq.Filters.Resource = v
	}
	if q.Has("q") {
		v := strings.TrimSpace(q.Get("q"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedFindingsQuery{}, fmt.Errorf("q must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.Query = v
	}
	if q.Has("sort") {
		v := strings.ToLower(strings.TrimSpace(q.Get("sort")))
		if _, ok := allowedFindingSorts[v]; !ok {
			return parsedFindingsQuery{}, fmt.Errorf("sort must be one of severity, last_seen_desc, event_count_desc")
		}
		pq.Filters.Sort = v
	}
	if q.Has("limit") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || v < 1 || v > MaxFindingsLimit {
			return parsedFindingsQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxFindingsLimit)
		}
		pq.Limit = v
	}
	if q.Has("offset") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
		if err != nil || v < 0 || v > maxOffset {
			return parsedFindingsQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", maxOffset)
		}
		pq.Offset = v
	}
	return pq, nil
}

const cloudSecurityFindingReturnColumns = `       f.uid AS uid,
       coalesce(f.provider, '') AS provider,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.source_services, []) AS source_services,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.region, '') AS region,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.dedup_key, '') AS dedup_key,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.record_state, '') AS record_state,
       coalesce(f.product_name, '') AS product_name,
       coalesce(f.finding_arn, '') AS finding_arn,
       coalesce(f.detector_id, '') AS detector_id,
       coalesce(f.category, '') AS category,
       coalesce(f.title, '') AS title,
       f.severity_score AS severity_score,
       coalesce(f.workflow_status, '') AS workflow_status,
       coalesce(f.first_seen_at, '') AS first_seen_at,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       f.event_count AS event_count,
       coalesce(f.action_type, '') AS action_type,
       coalesce(f.action_summary_json, '') AS action_summary_json,
       coalesce(f.actor_summary_json, '') AS actor_summary_json,
       coalesce(f.affected_resources_json, '') AS affected_resources_json,
       coalesce(f.console_url, '') AS console_url,
       coalesce(f.cve_id, '') AS cve_id,
       f.exploit_available AS exploit_available,
       f.fix_available AS fix_available,
       f.is_sample AS is_sample`

const cloudSecurityFindingOrderClause = "ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC"

// cloudSecurityFindingAffectedResourcesCypher hydrates :AFFECTS targets in a
// separate single-clause UNWIND query so NornicDB never evaluates WITH ...
// OPTIONAL MATCH on the main findings read.
const cloudSecurityFindingAffectedResourcesCypher = `UNWIND $finding_uids AS target_finding_uid
MATCH (f:CloudSecurityFinding {uid: target_finding_uid})-[:AFFECTS]->(r:CloudResource)
RETURN f.uid AS finding_uid,
       r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.resource_type, '') AS resource_type
ORDER BY f.uid ASC, r.uid ASC`

func buildFindingPredicates(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) ([]string, map[string]any) {
	statuses := allowedFindingStatuses[pq.Filters.Status]
	if len(statuses) == 0 {
		statuses = []string{"ACTIVE"}
	}
	params := map[string]any{
		"record_states": statuses,
	}

	var predicates []string
	if access.Scoped() {
		predicates = append(predicates, "(f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))")
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
	}
	if pq.Filters.AccountID != "" {
		predicates = append(predicates, "f.account_id = $account_id")
		params["account_id"] = pq.Filters.AccountID
	}
	if pq.Filters.Severity != "" {
		predicates = append(predicates, "f.severity_label = $severity")
		params["severity"] = pq.Filters.Severity
	}
	if pq.Filters.Category != "" {
		predicates = append(predicates, "f.category = $category")
		params["category"] = pq.Filters.Category
	}
	if pq.Filters.FindingType != "" {
		predicates = append(predicates, "f.finding_type = $finding_type")
		params["finding_type"] = pq.Filters.FindingType
	}
	predicates = append(predicates, "f.record_state IN $record_states")
	if pq.Filters.IncludeSamples == nil || !*pq.Filters.IncludeSamples {
		predicates = append(predicates, "(f.is_sample IS NULL OR f.is_sample = false)")
	}
	if pq.Filters.Since != "" {
		predicates = append(predicates, "f.last_seen_at >= $since")
		params["since"] = secfinding.CanonicalizeTimestamp(pq.Filters.Since)
	}
	if pq.Filters.Until != "" {
		predicates = append(predicates, "f.last_seen_at <= $until")
		params["until"] = secfinding.CanonicalizeTimestamp(pq.Filters.Until)
	}
	if pq.Filters.FirstSeenSince != "" {
		predicates = append(predicates, "f.first_seen_at >= $first_seen_since")
		params["first_seen_since"] = secfinding.CanonicalizeTimestamp(pq.Filters.FirstSeenSince)
	}
	if pq.Filters.FirstSeenUntil != "" {
		predicates = append(predicates, "f.first_seen_at <= $first_seen_until")
		params["first_seen_until"] = secfinding.CanonicalizeTimestamp(pq.Filters.FirstSeenUntil)
	}
	if pq.Filters.RemoteIP != "" {
		predicates = append(predicates, "f.actor_remote_ip = $remote_ip")
		params["remote_ip"] = pq.Filters.RemoteIP
	}
	if pq.Filters.PrincipalARN != "" {
		predicates = append(predicates, "f.actor_principal_arn = $principal_arn")
		params["principal_arn"] = pq.Filters.PrincipalARN
	}
	if pq.Filters.AccessKeyID != "" {
		predicates = append(predicates, "f.actor_access_key_id = $access_key_id")
		params["access_key_id"] = pq.Filters.AccessKeyID
	}
	if pq.Filters.RoleSessionName != "" {
		predicates = append(predicates, "f.actor_role_session_name = $role_session_name")
		params["role_session_name"] = pq.Filters.RoleSessionName
	}
	if pq.Filters.Query != "" {
		predicates = append(predicates, "(toLower(coalesce(f.title, '')) CONTAINS $query_lower OR toLower(coalesce(f.finding_type, '')) CONTAINS $query_lower OR toLower(coalesce(f.cve_id, '')) CONTAINS $query_lower OR toLower(coalesce(f.finding_id, '')) CONTAINS $query_lower)")
		params["query_lower"] = strings.ToLower(pq.Filters.Query)
	}
	if pq.Filters.Region != "" {
		predicates = append(predicates, "f.region = $region")
		params["region"] = pq.Filters.Region
	}
	if pq.Filters.SourceService != "" {
		predicates = append(predicates, "(f.source_service = $source_service OR $source_service IN coalesce(f.source_services, []))")
		params["source_service"] = pq.Filters.SourceService
	}
	if pq.Filters.ExploitAvailable != nil {
		predicates = append(predicates, "f.exploit_available = $exploit_available")
		params["exploit_available"] = *pq.Filters.ExploitAvailable
	}
	if pq.Filters.FixAvailable != nil {
		predicates = append(predicates, "f.fix_available = $fix_available")
		params["fix_available"] = *pq.Filters.FixAvailable
	}
	if pq.Filters.DedupedOnly != nil {
		if *pq.Filters.DedupedOnly {
			predicates = append(predicates, "size(coalesce(f.source_services, [])) > 1")
		} else {
			predicates = append(predicates, "size(coalesce(f.source_services, [])) <= 1")
		}
	}
	return predicates, params
}

func findingsOrderClause(sortKey string) string {
	if clause, ok := allowedFindingSorts[sortKey]; ok {
		return clause
	}
	return cloudSecurityFindingOrderClause
}

func (f SecurityFindingsFilters) dedupDelegatedAdminEnabled() bool {
	return f.DedupDelegatedAdmin == nil || *f.DedupDelegatedAdmin
}

// delegatedAdminDedupClause collapses duplicate dedup_key nodes to one winner
// in Cypher (index-preserving: it only reorders already-filtered rows). Used
// by summary and remediation queries that only read the winning node f.
const delegatedAdminDedupClause = `WITH CASE WHEN trim(coalesce(f.dedup_key, '')) <> '' THEN f.dedup_key ELSE f.uid END AS effective_dedup_key,
     f
ORDER BY CASE WHEN trim(coalesce(f.affected_resources_json, '')) IN ['', '[]'] THEN 1 ELSE 0 END ASC,
         coalesce(f.severity_rank, 0) DESC,
         coalesce(f.last_seen_at, '') DESC,
         f.uid ASC
WITH effective_dedup_key, head(collect(f)) AS f`

// delegatedAdminDedupClauseWithServices is the list-query variant (#12853):
// after deterministic winner selection, it unions every copy's source_services
// and singular source_service in a single reduce pass (no UNWIND or extra sort)
// so a losing delegated-admin copy's feed is never dropped from list responses.
const delegatedAdminDedupClauseWithServices = `WITH CASE WHEN trim(coalesce(f.dedup_key, '')) <> '' THEN f.dedup_key ELSE f.uid END AS effective_dedup_key,
     f
ORDER BY CASE WHEN trim(coalesce(f.affected_resources_json, '')) IN ['', '[]'] THEN 1 ELSE 0 END ASC,
         coalesce(f.severity_rank, 0) DESC,
         coalesce(f.last_seen_at, '') DESC,
         f.uid ASC
WITH effective_dedup_key, collect(f) AS dedup_copies
WITH effective_dedup_key, head(dedup_copies) AS f,
     reduce(acc = [], s IN reduce(raw = [], copy IN dedup_copies | raw + coalesce(copy.source_services, []) + CASE WHEN trim(coalesce(copy.source_service, '')) <> '' THEN [copy.source_service] ELSE [] END) | CASE WHEN s IS NULL OR trim(s) = '' OR s IN acc THEN acc ELSE acc + [s] END) AS deduped_source_services`

// cloudSecurityFindingReturnColumnsFor returns the list RETURN columns,
// swapping in the dedup clause's unioned deduped_source_services when
// delegated-admin dedup ran (the variable only exists in that case).
// decodeCloudSecurityFindingRow then surfaces the union transparently as
// source_services.
func cloudSecurityFindingReturnColumnsFor(dedup bool) string {
	if !dedup {
		return cloudSecurityFindingReturnColumns
	}
	return strings.Replace(
		cloudSecurityFindingReturnColumns,
		"coalesce(f.source_services, []) AS source_services",
		"coalesce(deduped_source_services, coalesce(f.source_services, [])) AS source_services",
		1,
	)
}

// buildCloudSecurityFindingsQuery selects a strictly indexed :CloudSecurityFinding
// entry anchor in a single-clause Cypher read (zero WITH ... OPTIONAL MATCH).
func buildCloudSecurityFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, pq)
	params["offset"] = pq.Offset
	params["limit_plus_one"] = pq.Limit + 1

	dedup := pq.Filters.dedupDelegatedAdminEnabled()
	var cypher strings.Builder
	cypher.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	cypher.WriteString(strings.Join(predicates, " AND "))
	if dedup {
		cypher.WriteString("\n")
		cypher.WriteString(delegatedAdminDedupClauseWithServices)
	}
	cypher.WriteString("\nRETURN\n")
	cypher.WriteString(cloudSecurityFindingReturnColumnsFor(dedup))
	cypher.WriteString("\n")
	cypher.WriteString(findingsOrderClause(pq.Filters.Sort))
	cypher.WriteString("\nSKIP $offset LIMIT $limit_plus_one")
	return cypher.String(), params
}

// buildCloudSecurityFindingsCountQuery counts every matching
// :CloudSecurityFinding node using the exact same indexed predicates as
// buildCloudSecurityFindingsQuery.
func buildCloudSecurityFindingsCountQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, pq)
	var cypher strings.Builder
	cypher.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	cypher.WriteString(strings.Join(predicates, " AND "))
	if pq.Filters.dedupDelegatedAdminEnabled() {
		cypher.WriteString("\nRETURN count(DISTINCT CASE WHEN trim(coalesce(f.dedup_key, '')) <> '' THEN f.dedup_key ELSE f.uid END) AS total")
	} else {
		cypher.WriteString("\nRETURN count(f) AS total")
	}
	return cypher.String(), params
}

const maxResourceFetchLimit = 4 * (MaxFindingsLimit + 1)

func buildCloudSecurityFindingsResourceQueries(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, string, map[string]any, int) {
	predicates, params := buildFindingPredicates(access, pq)
	fetchLimit := min(max((pq.Offset+pq.Limit+1)*4, pq.Limit+1), maxResourceFetchLimit)
	params["resource"] = pq.Filters.Resource
	params["resource_fetch_limit"] = fetchLimit

	orderClause := findingsOrderClause(pq.Filters.Sort)
	baseWhere := strings.Join(predicates, " AND ")
	jsonQuery := "MATCH (f:CloudSecurityFinding)\nWHERE " + baseWhere +
		"\n  AND coalesce(f.affected_resources_json, '') CONTAINS $resource\nRETURN\n" +
		cloudSecurityFindingReturnColumns + "\n" +
		orderClause + "\nLIMIT $resource_fetch_limit"

	edgeQuery := "MATCH (f:CloudSecurityFinding)-[:AFFECTS]->(rf:CloudResource)\nWHERE " + baseWhere +
		"\n  AND (coalesce(rf.arn, '') CONTAINS $resource\n    OR coalesce(rf.resource_id, '') CONTAINS $resource\n    OR coalesce(rf.uid, '') = $resource)\nRETURN\n" +
		cloudSecurityFindingReturnColumns + "\n" +
		orderClause + "\nLIMIT $resource_fetch_limit"

	return jsonQuery, edgeQuery, params, fetchLimit
}
