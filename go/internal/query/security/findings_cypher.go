// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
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

func parseFindingsQueryParams(r *http.Request) (parsedFindingsQuery, error) {
	q := r.URL.Query()
	pq := parsedFindingsQuery{
		Limit:  DefaultFindingsLimit,
		Offset: 0,
		Filters: SecurityFindingsFilters{
			Status: "ACTIVE",
		},
	}

	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedFindingsQuery{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.AccountID = v
	}
	if q.Has("region") {
		v := strings.TrimSpace(q.Get("region"))
		if v == "" || len(v) > 64 {
			return parsedFindingsQuery{}, fmt.Errorf("region must be 1..64 characters")
		}
		pq.Filters.Region = v
	}
	if q.Has("source_service") {
		v := strings.ToLower(strings.TrimSpace(q.Get("source_service")))
		if v == "" || len(v) > 64 {
			return parsedFindingsQuery{}, fmt.Errorf("source_service must be 1..64 characters")
		}
		pq.Filters.SourceService = v
	}
	if q.Has("category") {
		v := strings.ToLower(strings.TrimSpace(q.Get("category")))
		if v == "" || len(v) > 64 {
			return parsedFindingsQuery{}, fmt.Errorf("category must be 1..64 characters")
		}
		pq.Filters.Category = v
	}
	if q.Has("severity") {
		v := strings.ToUpper(strings.TrimSpace(q.Get("severity")))
		if _, ok := allowedFindingSeverities[v]; !ok {
			return parsedFindingsQuery{}, fmt.Errorf("severity must be one of CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL")
		}
		pq.Filters.Severity = v
	}
	if q.Has("status") {
		v := strings.ToUpper(strings.TrimSpace(q.Get("status")))
		if _, ok := allowedFindingStatuses[v]; !ok {
			return parsedFindingsQuery{}, fmt.Errorf("status must be one of ACTIVE, ARCHIVED, ALL")
		}
		pq.Filters.Status = v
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

// buildCloudSecurityFindingsQuery selects a strictly indexed :CloudSecurityFinding
// entry anchor before applying secondary predicates, sorting deterministically,
// and collecting resolved :AFFECTS CloudResource targets.
func buildCloudSecurityFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (string, map[string]any) {
	statuses := allowedFindingStatuses[pq.Filters.Status]
	if len(statuses) == 0 {
		statuses = []string{"ACTIVE"}
	}
	params := map[string]any{
		"record_states":  statuses,
		"offset":         pq.Offset,
		"limit_plus_one": pq.Limit + 1,
	}

	var predicates []string
	var sourceIsAnchor bool
	switch {
	case access.Scoped():
		predicates = append(predicates, "f.scope_id IN $allowed_scope_ids")
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
	case pq.Filters.AccountID != "":
		predicates = append(predicates, "f.account_id = $account_id")
		params["account_id"] = pq.Filters.AccountID
	case pq.Filters.SourceService != "":
		predicates = append(predicates, "f.source_service = $source_service")
		params["source_service"] = pq.Filters.SourceService
		sourceIsAnchor = true
	case pq.Filters.Severity != "":
		predicates = append(predicates, "f.severity_label = $severity")
		params["severity"] = pq.Filters.Severity
	case pq.Filters.Category != "":
		predicates = append(predicates, "f.category = $category")
		params["category"] = pq.Filters.Category
	default:
		predicates = append(predicates, "f.record_state IN $record_states")
	}

	if pq.Filters.AccountID != "" && !hasPrefixIn(predicates, "f.account_id =") {
		predicates = append(predicates, "f.account_id = $account_id")
		params["account_id"] = pq.Filters.AccountID
	}
	if pq.Filters.Region != "" {
		predicates = append(predicates, "f.region = $region")
		params["region"] = pq.Filters.Region
	}
	if pq.Filters.SourceService != "" && !sourceIsAnchor {
		predicates = append(predicates, "(f.source_service = $source_service OR $source_service IN coalesce(f.source_services, []))")
		params["source_service"] = pq.Filters.SourceService
	}
	if pq.Filters.Severity != "" && !hasPrefixIn(predicates, "f.severity_label =") {
		predicates = append(predicates, "f.severity_label = $severity")
		params["severity"] = pq.Filters.Severity
	}
	if pq.Filters.Category != "" && !hasPrefixIn(predicates, "f.category =") {
		predicates = append(predicates, "f.category = $category")
		params["category"] = pq.Filters.Category
	}
	if !hasPrefixIn(predicates, "f.record_state IN") {
		predicates = append(predicates, "f.record_state IN $record_states")
	}

	whereClause := "WHERE " + strings.Join(predicates, " AND ")

	var cypher strings.Builder
	cypher.WriteString("MATCH (f:CloudSecurityFinding)\n")
	cypher.WriteString(whereClause)
	cypher.WriteString("\n")

	if pq.Filters.Resource != "" {
		params["resource"] = pq.Filters.Resource
		cypher.WriteString(`OPTIONAL MATCH (f)-[:AFFECTS]->(rf:CloudResource)
WITH f, rf
WHERE (coalesce(f.affected_resources_json, '') CONTAINS $resource
   OR coalesce(rf.arn, '') CONTAINS $resource
   OR coalesce(rf.resource_id, '') CONTAINS $resource
   OR coalesce(rf.uid, '') = $resource)
WITH DISTINCT f
`)
	} else {
		cypher.WriteString("WITH f\n")
	}

	cypher.WriteString(`ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC
SKIP $offset LIMIT $limit_plus_one
OPTIONAL MATCH (f)-[:AFFECTS]->(r:CloudResource)
WITH f, collect({
  uid: coalesce(r.uid, ''),
  arn: coalesce(r.arn, ''),
  resource_id: coalesce(r.resource_id, ''),
  resource_type: coalesce(r.resource_type, '')
}) AS linked_resources
RETURN f.uid AS uid,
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
       linked_resources`)

	return cypher.String(), params
}

func hasPrefixIn(items []string, prefix string) bool {
	for _, s := range items {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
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

func floatPtrValue(raw any) *float64 {
	switch v := raw.(type) {
	case float64:
		c := v
		return &c
	case float32:
		c := float64(v)
		return &c
	case int64:
		c := float64(v)
		return &c
	case int:
		c := float64(v)
		return &c
	default:
		return nil
	}
}

func int64PtrValue(raw any) *int64 {
	switch v := raw.(type) {
	case int64:
		c := v
		return &c
	case int:
		c := int64(v)
		return &c
	case float64:
		c := int64(v)
		return &c
	default:
		return nil
	}
}
