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
	// DefaultCloudflareEdgeLimit is the default page size for
	// GET /api/v0/security/edge/cloudflare.
	DefaultCloudflareEdgeLimit = 25
	// MaxCloudflareEdgeLimit is the maximum page size for
	// GET /api/v0/security/edge/cloudflare.
	MaxCloudflareEdgeLimit = 100

	maxCloudflareInventoryItems = 100
)

var allowedOriginBypassStates = map[string]struct{}{
	"bypass_risk": {},
	"protected":   {},
	"unknown":     {},
}

var allowedCloudflareSections = map[string]struct{}{
	"all":          {},
	"dns_records":  {},
	"zones":        {},
	"waf_rulesets": {},
	"access_apps":  {},
}

// CloudflareEdgeFilters echoes validated query parameters for
// GET /api/v0/security/edge/cloudflare.
type CloudflareEdgeFilters struct {
	AccountID         string `json:"account_id,omitempty"`
	Section           string `json:"section,omitempty"`
	Proxied           *bool  `json:"proxied,omitempty"`
	OriginBypassRisk  *bool  `json:"origin_bypass_risk,omitempty"`
	OriginBypassState string `json:"origin_bypass_state,omitempty"`
	Query             string `json:"q,omitempty"`
}

// CloudflareSectionPage carries independent pagination state for one Cloudflare
// edge resource list (dns_records, zones, waf_rulesets, or access_apps).
type CloudflareSectionPage struct {
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	NextOffset *int                `json:"next_offset"`
	Truncated  bool                `json:"truncated"`
	Pagination pagination.Metadata `json:"pagination"`
}

// CloudflareDNSRecordPosture describes one Cloudflare DNS record with origin
// bypass posture and downstream toxic host count.
type CloudflareDNSRecordPosture struct {
	UID                      string `json:"uid"`
	ResourceID               string `json:"resource_id,omitempty"`
	Name                     string `json:"name,omitempty"`
	AccountID                string `json:"account_id,omitempty"`
	State                    string `json:"state,omitempty"`
	Proxied                  bool   `json:"proxied"`
	OriginBypassState        string `json:"origin_bypass_state,omitempty"`
	OriginBypassRisk         bool   `json:"origin_bypass_risk"`
	OriginBypassReason       string `json:"origin_bypass_reason,omitempty"`
	MatchedOriginUID         string `json:"matched_origin_uid,omitempty"`
	DownstreamToxicHostCount int    `json:"downstream_toxic_host_count"`
}

// CloudflareWAFRuleSummary describes one rule inside a Cloudflare WAF
// ruleset. Raw rule expressions are never served; only the opaque
// expression fingerprint the collector retained.
type CloudflareWAFRuleSummary struct {
	RuleID                string `json:"rule_id"`
	Ref                   string `json:"ref,omitempty"`
	Action                string `json:"action"`
	Enabled               bool   `json:"enabled"`
	Description           string `json:"description,omitempty"`
	Category              string `json:"category,omitempty"`
	ExpressionFingerprint string `json:"expression_fingerprint,omitempty"`
}

// CloudflareResourceRef describes a Cloudflare zone, WAF ruleset, or Access app.
// WAF ruleset entries additionally carry zone/phase/rule detail (#12491)
// hydrated from the scope-admitted CloudResource node, which the reducer
// stamped from the active cloudflare_waf_ruleset fact behind SourceFactID.
type CloudflareResourceRef struct {
	UID          string `json:"uid"`
	ResourceID   string `json:"resource_id,omitempty"`
	ResourceType string `json:"resource_type"`
	Name         string `json:"name,omitempty"`
	AccountID    string `json:"account_id,omitempty"`
	State        string `json:"state,omitempty"`
	// SourceFactID is the active fact that materialized this node.
	SourceFactID string `json:"source_fact_id,omitempty"`
	// ZoneID, ZoneName, and ZoneUID identify the parent zone of a
	// zone-scoped WAF ruleset.
	ZoneID   string `json:"zone_id,omitempty"`
	ZoneName string `json:"zone_name,omitempty"`
	ZoneUID  string `json:"zone_uid,omitempty"`
	// Phase and Kind are the Cloudflare ruleset execution phase and kind.
	Phase string `json:"phase,omitempty"`
	Kind  string `json:"kind,omitempty"`
	// RuleCount and EnabledRuleCount are nil when the collector fact did
	// not report them, distinct from an observed zero.
	RuleCount        *int `json:"rule_count,omitempty"`
	EnabledRuleCount *int `json:"enabled_rule_count,omitempty"`
	// ActionCounts summarizes rules by action (for example "block": 3).
	ActionCounts map[string]int `json:"action_counts,omitempty"`
	// ManagedRulesetRefs lists managed rulesets executed by this ruleset.
	ManagedRulesetRefs []string `json:"managed_ruleset_refs,omitempty"`
	// RuleSummaries lists bounded per-rule metadata for this ruleset.
	RuleSummaries []CloudflareWAFRuleSummary `json:"rule_summaries,omitempty"`
	// RuleSummariesTruncated is true when more rules existed than the bounded
	// projection/response cap (see rule_count for total rules).
	RuleSummariesTruncated bool `json:"rule_summaries_truncated,omitempty"`
}

// CloudflareEdgeSummary aggregates counts across Cloudflare DNS records, zones,
// WAF rulesets, and Access apps.
type CloudflareEdgeSummary struct {
	TotalDNSRecords     int `json:"total_dns_records"`
	ProxiedRecords      int `json:"proxied_records"`
	OriginBypassRisks   int `json:"origin_bypass_risks"`
	ProtectedRecords    int `json:"protected_records"`
	ZonesCount          int `json:"zones_count"`
	WAFRulesetsCount    int `json:"waf_rulesets_count"`
	AccessAppsCount     int `json:"access_apps_count"`
	DownstreamToxicHost int `json:"downstream_toxic_hosts"`
}

// CloudflareEdgeResponse is the data payload returned by
// GET /api/v0/security/edge/cloudflare.
type CloudflareEdgeResponse struct {
	DNSRecords        []CloudflareDNSRecordPosture     `json:"dns_records"`
	Zones             []CloudflareResourceRef          `json:"zones"`
	WAFRulesets       []CloudflareResourceRef          `json:"waf_rulesets"`
	AccessApps        []CloudflareResourceRef          `json:"access_apps"`
	Summary           CloudflareEdgeSummary            `json:"summary"`
	Count             int                              `json:"count"`
	Limit             int                              `json:"limit"`
	Offset            int                              `json:"offset"`
	NextOffset        *int                             `json:"next_offset"`
	Truncated         bool                             `json:"truncated"`
	Pagination        pagination.Metadata              `json:"pagination"`
	SectionPagination map[string]CloudflareSectionPage `json:"section_pagination"`
	Filters           CloudflareEdgeFilters            `json:"filters"`
	Scoped            bool                             `json:"scoped,omitempty"`
}

type parsedCloudflareEdgeQuery struct {
	Filters           CloudflareEdgeFilters
	Section           string
	Limit             int
	ExplicitLimit     bool
	Offset            int
	ZonesOffset       int
	WAFRulesetsOffset int
	AccessAppsOffset  int
}

func parseCloudflareEdgeParams(r *http.Request) (parsedCloudflareEdgeQuery, error) {
	q := r.URL.Query()
	pq := parsedCloudflareEdgeQuery{
		Limit:  DefaultCloudflareEdgeLimit,
		Offset: 0,
	}
	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedCloudflareEdgeQuery{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.AccountID = v
	}
	if q.Has("origin_bypass_state") {
		v := strings.ToLower(strings.TrimSpace(q.Get("origin_bypass_state")))
		if _, ok := allowedOriginBypassStates[v]; !ok {
			return parsedCloudflareEdgeQuery{}, fmt.Errorf("origin_bypass_state must be one of bypass_risk, protected, unknown")
		}
		pq.Filters.OriginBypassState = v
	}
	if q.Has("q") {
		v := strings.TrimSpace(q.Get("q"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedCloudflareEdgeQuery{}, fmt.Errorf("q must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.Query = v
	}
	for _, bf := range []struct {
		name string
		dst  **bool
	}{
		{"proxied", &pq.Filters.Proxied},
		{"origin_bypass_risk", &pq.Filters.OriginBypassRisk},
	} {
		if q.Has(bf.name) {
			raw := strings.ToLower(strings.TrimSpace(q.Get(bf.name)))
			if raw != "true" && raw != "false" {
				return parsedCloudflareEdgeQuery{}, fmt.Errorf("%s must be true or false", bf.name)
			}
			val := raw == "true"
			*bf.dst = &val
		}
	}
	if q.Has("section") {
		v := strings.ToLower(strings.TrimSpace(q.Get("section")))
		if _, ok := allowedCloudflareSections[v]; !ok {
			return parsedCloudflareEdgeQuery{}, fmt.Errorf("section must be one of all, dns_records, zones, waf_rulesets, access_apps")
		}
		pq.Section = v
		pq.Filters.Section = v
	}
	if q.Has("limit") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || v < 1 || v > MaxCloudflareEdgeLimit {
			return parsedCloudflareEdgeQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxCloudflareEdgeLimit)
		}
		pq.Limit = v
		pq.ExplicitLimit = true
	}
	for _, offParam := range []struct {
		name string
		dst  *int
	}{
		{"offset", &pq.Offset},
		{"zones_offset", &pq.ZonesOffset},
		{"waf_rulesets_offset", &pq.WAFRulesetsOffset},
		{"access_apps_offset", &pq.AccessAppsOffset},
	} {
		if q.Has(offParam.name) {
			v, err := strconv.Atoi(strings.TrimSpace(q.Get(offParam.name)))
			if err != nil || v < 0 || v > maxOffset {
				return parsedCloudflareEdgeQuery{}, fmt.Errorf("%s must be an integer between 0 and %d", offParam.name, maxOffset)
			}
			*offParam.dst = v
		}
	}
	return pq, nil
}

func buildCloudflareDNSPredicates(
	access querycontract.RepositoryAccessFilter,
	filters CloudflareEdgeFilters,
) ([]string, map[string]any) {
	params := map[string]any{}
	predicates := []string{"r.resource_type = 'cloudflare_dns_record'"}
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		predicates = append(predicates, "r.scope_id IN $allowed_scope_ids")
	}
	if filters.AccountID != "" {
		params["account_id"] = filters.AccountID
		predicates = append(predicates, "r.account_id = $account_id")
	}
	if filters.Proxied != nil {
		params["proxied"] = *filters.Proxied
		predicates = append(predicates, "coalesce(r.proxied, false) = $proxied")
	}
	if filters.OriginBypassRisk != nil {
		params["origin_bypass_risk"] = *filters.OriginBypassRisk
		predicates = append(predicates, "coalesce(r.origin_bypass_risk, false) = $origin_bypass_risk")
	}
	if filters.OriginBypassState != "" {
		params["origin_bypass_state"] = filters.OriginBypassState
		predicates = append(predicates, "coalesce(r.origin_bypass_state, '') = $origin_bypass_state")
	}
	if filters.Query != "" {
		params["query_lower"] = strings.ToLower(filters.Query)
		predicates = append(predicates, "(toLower(coalesce(r.name, '')) CONTAINS $query_lower OR toLower(coalesce(r.resource_id, '')) CONTAINS $query_lower OR toLower(coalesce(r.uid, '')) CONTAINS $query_lower)")
	}
	return predicates, params
}

func buildCloudflareDNSRecordsQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedCloudflareEdgeQuery,
) (string, map[string]any) {
	predicates, params := buildCloudflareDNSPredicates(access, pq.Filters)
	params["offset"] = pq.Offset
	params["limit_plus_one"] = pq.Limit + 1

	cypher := "MATCH (r:CloudResource {resource_type: 'cloudflare_dns_record'})\nWHERE " +
		strings.Join(predicates, " AND ") + "\n" +
		"RETURN r.uid AS uid,\n" +
		"       coalesce(r.resource_id, '') AS resource_id,\n" +
		"       coalesce(r.name, '') AS name,\n" +
		"       coalesce(r.account_id, '') AS account_id,\n" +
		"       coalesce(r.state, '') AS state,\n" +
		"       coalesce(r.proxied, false) AS proxied,\n" +
		"       coalesce(r.origin_bypass_state, '') AS origin_bypass_state,\n" +
		"       coalesce(r.origin_bypass_risk, false) AS origin_bypass_risk,\n" +
		"       coalesce(r.origin_bypass_reason, '') AS origin_bypass_reason,\n" +
		"       coalesce(r.matched_origin_uid, '') AS matched_origin_uid\n" +
		"ORDER BY coalesce(r.origin_bypass_risk, false) DESC, coalesce(r.proxied, false) DESC, r.name ASC, r.uid ASC\n" +
		"SKIP $offset LIMIT $limit_plus_one"
	return cypher, params
}

func buildCloudflareDNSSummaryQuery(
	access querycontract.RepositoryAccessFilter,
	filters CloudflareEdgeFilters,
) (string, map[string]any) {
	predicates, params := buildCloudflareDNSPredicates(access, filters)
	cypher := "MATCH (r:CloudResource {resource_type: 'cloudflare_dns_record'})\nWHERE " +
		strings.Join(predicates, " AND ") + "\n" +
		"RETURN count(r) AS total_dns_records,\n" +
		"       sum(CASE WHEN coalesce(r.proxied, false) THEN 1 ELSE 0 END) AS proxied_records,\n" +
		"       sum(CASE WHEN coalesce(r.origin_bypass_risk, false) THEN 1 ELSE 0 END) AS origin_bypass_risks,\n" +
		"       sum(CASE WHEN coalesce(r.origin_bypass_state, '') = 'protected' THEN 1 ELSE 0 END) AS protected_records"
	return cypher, params
}

// buildCloudflareEdgeInventoryTypeQuery fetches one Cloudflare inventory
// resource type with an independent per-type LIMIT+1 bound so high cardinality
// in one type (e.g., cloudflare_access_app) never starves zones or WAF rulesets.
func buildCloudflareEdgeInventoryTypeQuery(
	access querycontract.RepositoryAccessFilter,
	accountID string,
	resourceType string,
	offset int,
	limit int,
) (string, map[string]any) {
	if limit <= 0 {
		limit = maxCloudflareInventoryItems
	}
	params := map[string]any{
		"resource_type": resourceType,
		"offset":        offset,
		"inv_limit":     limit + 1,
	}
	predicates := []string{"r.resource_type = $resource_type"}
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		predicates = append(predicates, "r.scope_id IN $allowed_scope_ids")
	}
	if accountID != "" {
		params["account_id"] = accountID
		predicates = append(predicates, "r.account_id = $account_id")
	}
	cypher := "MATCH (r:CloudResource {resource_type: $resource_type})\nWHERE " + strings.Join(predicates, " AND ") + "\n" +
		"RETURN r.uid AS uid,\n" +
		"       coalesce(r.resource_id, '') AS resource_id,\n" +
		"       coalesce(r.resource_type, '') AS resource_type,\n" +
		"       coalesce(r.name, '') AS name,\n" +
		"       coalesce(r.account_id, '') AS account_id,\n" +
		"       coalesce(r.state, '') AS state,\n" +
		"       coalesce(r.source_fact_id, '') AS source_fact_id,\n" +
		"       coalesce(r.zone_id, '') AS zone_id,\n" +
		"       coalesce(r.zone_name, '') AS zone_name,\n" +
		"       coalesce(r.zone_uid, '') AS zone_uid,\n" +
		"       coalesce(r.phase, '') AS phase,\n" +
		"       coalesce(r.ruleset_kind, '') AS kind,\n" +
		"       r.rule_count AS rule_count,\n" +
		"       r.enabled_rule_count AS enabled_rule_count,\n" +
		"       coalesce(r.action_counts_json, '') AS action_counts_json,\n" +
		"       r.managed_ruleset_refs AS managed_ruleset_refs,\n" +
		"       coalesce(r.rule_summaries_json, '') AS rule_summaries_json,\n" +
		"       coalesce(r.rule_summaries_truncated, false) AS rule_summaries_truncated\n" +
		"ORDER BY r.name ASC, r.uid ASC\n" +
		"SKIP $offset LIMIT $inv_limit"
	return cypher, params
}

func (pq parsedCloudflareEdgeQuery) includesSection(sec string) bool {
	return pq.Section == "" || pq.Section == "all" || pq.Section == sec
}

func (pq parsedCloudflareEdgeQuery) inventoryBounds(sec string) (int, int) {
	if pq.Section == sec {
		return pq.Offset, pq.Limit
	}
	lim := maxCloudflareInventoryItems
	if pq.ExplicitLimit {
		lim = pq.Limit
	}
	switch sec {
	case "zones":
		return pq.ZonesOffset, lim
	case "waf_rulesets":
		return pq.WAFRulesetsOffset, lim
	case "access_apps":
		return pq.AccessAppsOffset, lim
	default:
		return 0, lim
	}
}

func buildCloudflareSectionPage(sec string, returned, limit, offset int, exactTotal *int, truncated bool) CloudflareSectionPage {
	nextOff := nextSecurityOffset(offset, returned, truncated, maxOffset)
	var pg pagination.Metadata
	if exactTotal != nil {
		pg = pagination.OffsetExact(returned, limit, offset, *exactTotal, truncated, "")
	} else if !truncated {
		pg = pagination.OffsetExact(returned, limit, offset, offset+returned, false, "")
	} else {
		pg = pagination.OffsetLowerBound(returned, limit, offset, truncated, "")
	}
	if nextOff == nil {
		pg.NextArgs = nil
	} else if sec != "dns_records" {
		pg.NextArgs = map[string]any{"section": sec, "offset": *nextOff, "limit": limit}
	}
	return CloudflareSectionPage{
		Count:      returned,
		Limit:      limit,
		Offset:     offset,
		NextOffset: nextOff,
		Truncated:  truncated,
		Pagination: pg,
	}
}

// buildCloudflareOriginExposedHostsQuery maps matched origin UIDs to downstream
// EC2/compute hosts exposed via EXPOSED_VIA edges, enforcing scope isolation
// on downstream hosts when access is scoped.
func buildCloudflareOriginExposedHostsQuery(
	access querycontract.RepositoryAccessFilter,
	originUIDs []string,
) (string, map[string]any) {
	if access.Empty() || len(originUIDs) == 0 {
		return "", nil
	}
	params := map[string]any{
		"origin_uids": originUIDs,
	}
	scopeFilter := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeFilter = "\nWHERE host.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $origin_uids AS target_origin_uid\n" +
		"MATCH (host:CloudResource)-[:EXPOSED_VIA]->(origin:CloudResource {uid: target_origin_uid})" + scopeFilter + "\n" +
		"RETURN target_origin_uid AS origin_uid,\n" +
		"       host.uid AS host_uid\n" +
		"ORDER BY origin_uid ASC, host_uid ASC"
	return cypher, params
}

// buildCloudflareToxicHostsQuery resolves active toxic combination hosts among
// candidate downstream host UIDs via the toxic_combination_finding_host_uid index.
func buildCloudflareToxicHostsQuery(
	access querycontract.RepositoryAccessFilter,
	candidateUIDs []string,
) (string, map[string]any) {
	params := map[string]any{
		"candidate_uids": candidateUIDs,
	}
	scopeFilter := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeFilter = "\nWHERE t.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $candidate_uids AS target_host_uid\n" +
		"MATCH (t:ToxicCombinationFinding {host_uid: target_host_uid})" + scopeFilter + "\n" +
		"RETURN DISTINCT target_host_uid AS host_uid\n" +
		"ORDER BY host_uid ASC"
	return cypher, params
}
