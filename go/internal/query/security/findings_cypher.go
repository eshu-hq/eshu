// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type parsedFindingsQuery struct {
	Filters SecurityFindingsFilters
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
		Filters: filters,
	}
	if q.Has("resource") {
		v := strings.TrimSpace(q.Get("resource"))
		if v == "" || len(v) > maxResourceFilterLength {
			return parsedFindingsQuery{}, fmt.Errorf("resource must be 1..%d characters", maxResourceFilterLength)
		}
		pq.Filters.Resource = v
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
       f.fix_available AS fix_available`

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
	predicates = append(predicates, "f.record_state IN $record_states")
	if pq.Filters.Region != "" {
		predicates = append(predicates, "f.region = $region")
		params["region"] = pq.Filters.Region
	}
	if pq.Filters.SourceService != "" {
		predicates = append(predicates, "(f.source_service = $source_service OR $source_service IN coalesce(f.source_services, []))")
		params["source_service"] = pq.Filters.SourceService
	}
	if pq.Filters.ExploitAvailable != nil {
		predicates = append(predicates, "coalesce(f.exploit_available, false) = $exploit_available")
		params["exploit_available"] = *pq.Filters.ExploitAvailable
	}
	if pq.Filters.FixAvailable != nil {
		predicates = append(predicates, "coalesce(f.fix_available, false) = $fix_available")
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

// buildCloudSecurityFindingsQuery selects a strictly indexed :CloudSecurityFinding
// entry anchor in a single-clause Cypher read (zero WITH ... OPTIONAL MATCH).
func buildCloudSecurityFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, map[string]any) {
	predicates, params := buildFindingPredicates(access, pq)
	params["offset"] = pq.Offset
	params["limit_plus_one"] = pq.Limit + 1

	var cypher strings.Builder
	cypher.WriteString("MATCH (f:CloudSecurityFinding)\nWHERE ")
	cypher.WriteString(strings.Join(predicates, " AND "))
	cypher.WriteString("\nRETURN\n")
	cypher.WriteString(cloudSecurityFindingReturnColumns)
	cypher.WriteString("\n")
	cypher.WriteString(cloudSecurityFindingOrderClause)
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
	cypher := "MATCH (f:CloudSecurityFinding)\nWHERE " +
		strings.Join(predicates, " AND ") +
		"\nRETURN count(f) AS total"
	return cypher, params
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

	baseWhere := strings.Join(predicates, " AND ")
	jsonQuery := "MATCH (f:CloudSecurityFinding)\nWHERE " + baseWhere +
		"\n  AND coalesce(f.affected_resources_json, '') CONTAINS $resource\nRETURN\n" +
		cloudSecurityFindingReturnColumns + "\n" +
		cloudSecurityFindingOrderClause + "\nLIMIT $resource_fetch_limit"

	edgeQuery := "MATCH (f:CloudSecurityFinding)-[:AFFECTS]->(rf:CloudResource)\nWHERE " + baseWhere +
		"\n  AND (coalesce(rf.arn, '') CONTAINS $resource\n    OR coalesce(rf.resource_id, '') CONTAINS $resource\n    OR coalesce(rf.uid, '') = $resource)\nRETURN\n" +
		cloudSecurityFindingReturnColumns + "\n" +
		cloudSecurityFindingOrderClause + "\nLIMIT $resource_fetch_limit"

	return jsonQuery, edgeQuery, params, fetchLimit
}

func mergeAndPaginateFindingRows(rows []map[string]any, offset, limit int, hitFetchCap bool) ([]map[string]any, bool, int) {
	byUID := make(map[string]map[string]any, len(rows))
	ordered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		uid := stringValue(row["uid"])
		if uid == "" {
			continue
		}
		if _, dup := byUID[uid]; dup {
			continue
		}
		byUID[uid] = row
		ordered = append(ordered, row)
	}
	sort.Slice(ordered, func(i, j int) bool {
		ri, rj := intValue(ordered[i]["severity_rank"]), intValue(ordered[j]["severity_rank"])
		if ri != rj {
			return ri > rj
		}
		li, lj := stringValue(ordered[i]["last_seen_at"]), stringValue(ordered[j]["last_seen_at"])
		if li != lj {
			return li > lj
		}
		return stringValue(ordered[i]["uid"]) < stringValue(ordered[j]["uid"])
	})
	totalMatched := len(ordered)
	if offset >= len(ordered) {
		return nil, hitFetchCap, totalMatched
	}
	window := ordered[offset:]
	truncated := hitFetchCap
	if len(window) > limit {
		truncated = true
		window = window[:limit]
	}
	return window, truncated, totalMatched
}

func attachHydratedAffectedResources(rows []map[string]any, edgeRows []map[string]any) {
	byFindingUID := make(map[string][]map[string]any, len(rows))
	for _, er := range edgeRows {
		findingUID := stringValue(er["finding_uid"])
		if findingUID == "" {
			continue
		}
		byFindingUID[findingUID] = append(byFindingUID[findingUID], map[string]any{
			"uid":           stringValue(er["uid"]),
			"arn":           stringValue(er["arn"]),
			"resource_id":   stringValue(er["resource_id"]),
			"resource_type": stringValue(er["resource_type"]),
		})
	}
	for _, row := range rows {
		uid := stringValue(row["uid"])
		if linked := byFindingUID[uid]; len(linked) > 0 {
			row["linked_resources"] = linked
		}
	}
}

func decodeCloudSecurityFindingRow(row map[string]any) CloudSecurityFindingItem {
	item := CloudSecurityFindingItem{
		UID:               stringValue(row["uid"]),
		Provider:          stringValue(row["provider"]),
		SourceService:     stringValue(row["source_service"]),
		SourceServices:    capStringSlice(stringSliceValue(row["source_services"]), 16),
		AccountID:         stringValue(row["account_id"]),
		Region:            stringValue(row["region"]),
		FindingID:         stringValue(row["finding_id"]),
		DedupKey:          stringValue(row["dedup_key"]),
		FindingType:       stringValue(row["finding_type"]),
		SeverityLabel:     stringValue(row["severity_label"]),
		SeverityRank:      intValue(row["severity_rank"]),
		RecordState:       stringValue(row["record_state"]),
		ProductName:       stringValue(row["product_name"]),
		FindingARN:        stringValue(row["finding_arn"]),
		DetectorID:        stringValue(row["detector_id"]),
		Category:          stringValue(row["category"]),
		Title:             truncateText(stringValue(row["title"]), maxSummaryBytes),
		SeverityScore:     floatPtrValue(row["severity_score"]),
		WorkflowStatus:    stringValue(row["workflow_status"]),
		FirstSeenAt:       stringValue(row["first_seen_at"]),
		LastSeenAt:        stringValue(row["last_seen_at"]),
		EventCount:        int64PtrValue(row["event_count"]),
		ActionType:        stringValue(row["action_type"]),
		ActionSummary:     decodeActionSummaryJSON(stringValue(row["action_summary_json"])),
		ActorSummary:      decodeActorSummaryJSON(stringValue(row["actor_summary_json"])),
		AffectedResources: decodeAffectedResources(row["linked_resources"], stringValue(row["affected_resources_json"])),
		ConsoleURL:        stringValue(row["console_url"]),
		CVEID:             stringValue(row["cve_id"]),
		ExploitAvailable:  boolPtrValue(row["exploit_available"]),
		FixAvailable:      boolPtrValue(row["fix_available"]),
	}
	if len(item.SourceServices) == 0 && item.SourceService != "" {
		item.SourceServices = []string{item.SourceService}
	}
	return item
}

func decodeActionSummaryJSON(raw string) *ActionSummary {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out ActionSummary
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return &out
}

func decodeActorSummaryJSON(raw string) *ActorSummary {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out ActorSummary
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return &out
}

func decodeAffectedResources(linkedRaw any, fallbackJSON string) []AffectedResourceRef {
	seen := make(map[string]struct{})
	out := make([]AffectedResourceRef, 0, 4)

	addRef := func(ref AffectedResourceRef) {
		if ref.ResourceUID == "" && ref.ResourceARN == "" && ref.ResourceID == "" {
			return
		}
		key := ref.ResourceUID + "|" + ref.ResourceARN + "|" + ref.ResourceID
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		if len(out) < 25 {
			out = append(out, ref)
		}
	}

	switch typed := linkedRaw.(type) {
	case []map[string]any:
		for _, m := range typed {
			addRef(AffectedResourceRef{
				ResourceUID:  stringValue(m["uid"]),
				ResourceType: stringValue(m["resource_type"]),
				ResourceARN:  stringValue(m["arn"]),
				ResourceID:   stringValue(m["resource_id"]),
			})
		}
	case []any:
		for _, rawItem := range typed {
			if m, ok := rawItem.(map[string]any); ok {
				addRef(AffectedResourceRef{
					ResourceUID:  stringValue(m["uid"]),
					ResourceType: stringValue(m["resource_type"]),
					ResourceARN:  stringValue(m["arn"]),
					ResourceID:   stringValue(m["resource_id"]),
				})
			}
		}
	}

	if len(out) == 0 && strings.TrimSpace(fallbackJSON) != "" {
		var parsed []AffectedResourceRef
		if err := json.Unmarshal([]byte(fallbackJSON), &parsed); err == nil {
			for _, ref := range parsed {
				addRef(ref)
			}
		}
	}
	return out
}

func boolPtrValue(raw any) *bool {
	if v, ok := raw.(bool); ok {
		return &v
	}
	return nil
}
