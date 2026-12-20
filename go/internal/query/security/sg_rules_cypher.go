// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultSGRulesLimit is the default page size for
	// GET /api/v0/cloud/security-groups/rules.
	DefaultSGRulesLimit = 50
	// MaxSGRulesLimit is the maximum page size for
	// GET /api/v0/cloud/security-groups/rules.
	MaxSGRulesLimit = 200

	routeSGRules = "/api/v0/cloud/security-groups/rules"
)

var allowedExposureClasses = map[string]struct{}{
	querycontract.CIDRClassPublicAny:      {},
	querycontract.CIDRClassPublicSpecific: {},
	querycontract.CIDRClassRFC1918:        {},
	querycontract.CIDRClassLinkLocal:      {},
	querycontract.CIDRClassPrivateOther:   {},
	querycontract.CIDRClassUnknown:        {},
}

var allowedPeerKinds = map[string]struct{}{
	"cidr":           {},
	"security_group": {},
	"prefix_list":    {},
}

// SGRulesFilters echoes validated query parameters for
// GET /api/v0/cloud/security-groups/rules.
type SGRulesFilters struct {
	AccountID         string `json:"account_id,omitempty"`
	Region            string `json:"region,omitempty"`
	VPCID             string `json:"vpc_id,omitempty"`
	SecurityGroupID   string `json:"security_group_id,omitempty"`
	SecurityGroupName string `json:"security_group_name,omitempty"`
	Direction         string `json:"direction,omitempty"`
	Protocol          string `json:"protocol,omitempty"`
	Port              *int   `json:"port,omitempty"`
	PeerKind          string `json:"peer_kind,omitempty"`
	PublicOnly        *bool  `json:"public_only,omitempty"`
	IsPublic          *bool  `json:"is_public,omitempty"`
	ExposureClass     string `json:"exposure_class,omitempty"`
	CIDRScope         string `json:"cidr_scope,omitempty"`
}

// SGRuleItem is one structured security-group rule with its resolved peer.
type SGRuleItem struct {
	RuleUID               string `json:"rule_uid"`
	SecurityGroupUID      string `json:"security_group_uid"`
	SecurityGroupID       string `json:"security_group_id,omitempty"`
	SecurityGroupName     string `json:"security_group_name,omitempty"`
	AccountID             string `json:"account_id,omitempty"`
	Region                string `json:"region,omitempty"`
	VPCID                 string `json:"vpc_id,omitempty"`
	Direction             string `json:"direction"`
	Protocol              string `json:"protocol,omitempty"`
	IPProtocol            string `json:"ip_protocol,omitempty"`
	FromPort              *int   `json:"from_port,omitempty"`
	ToPort                *int   `json:"to_port,omitempty"`
	PeerKind              string `json:"peer_kind"`
	CIDR                  string `json:"cidr,omitempty"`
	CIDRScope             string `json:"cidr_scope,omitempty"`
	ExposureClass         string `json:"exposure_class,omitempty"`
	IsPublic              bool   `json:"is_public"`
	IsInternet            bool   `json:"is_internet"`
	PeerSecurityGroupID   string `json:"peer_security_group_id,omitempty"`
	PeerSecurityGroupName string `json:"peer_security_group_name,omitempty"`
	PeerPrefixListID      string `json:"peer_prefix_list_id,omitempty"`
	AttachedENICount      int    `json:"attached_eni_count"`

	vpcUID string
}

// SGRulesResponse is the data payload for
// GET /api/v0/cloud/security-groups/rules.
type SGRulesResponse struct {
	Rules        []SGRuleItem        `json:"rules"`
	Count        int                 `json:"count"`
	TotalMatched int                 `json:"total_matched"`
	Limit        int                 `json:"limit"`
	NextCursor   string              `json:"next_cursor,omitempty"`
	Truncated    bool                `json:"truncated"`
	Pagination   pagination.Metadata `json:"pagination"`
	Filters      SGRulesFilters      `json:"filters"`
	Scoped       bool                `json:"scoped,omitempty"`
}

type parsedSGRulesQuery struct {
	Filters SGRulesFilters
	Limit   int
	Cursor  *sgRuleKeyset
}

// parseSGRulesParams validates every filter for the rules endpoint. It
// accepts both the issue spellings (is_public, peer_kind, cidr_scope) and
// the brief spellings (public_only, exposure_class).
func parseSGRulesParams(r *http.Request) (parsedSGRulesQuery, error) {
	q := r.URL.Query()
	pq := parsedSGRulesQuery{Limit: DefaultSGRulesLimit}
	str := func(key string, max int, dst *string) error {
		if !q.Has(key) {
			return nil
		}
		v := strings.TrimSpace(q.Get(key))
		if v == "" || len(v) > max {
			return fmt.Errorf("%s must be 1..%d characters", key, max)
		}
		*dst = v
		return nil
	}
	if err := str("account_id", maxFilterValueLength, &pq.Filters.AccountID); err != nil {
		return parsedSGRulesQuery{}, err
	}
	if err := str("region", 64, &pq.Filters.Region); err != nil {
		return parsedSGRulesQuery{}, err
	}
	if err := str("vpc_id", maxFilterValueLength, &pq.Filters.VPCID); err != nil {
		return parsedSGRulesQuery{}, err
	}
	if err := str("security_group_id", maxFilterValueLength, &pq.Filters.SecurityGroupID); err != nil {
		return parsedSGRulesQuery{}, err
	}
	if err := str("security_group_name", maxFilterValueLength, &pq.Filters.SecurityGroupName); err != nil {
		return parsedSGRulesQuery{}, err
	}
	if q.Has("direction") {
		v := strings.ToLower(strings.TrimSpace(q.Get("direction")))
		if v != "ingress" && v != "egress" {
			return parsedSGRulesQuery{}, fmt.Errorf("direction must be ingress or egress")
		}
		pq.Filters.Direction = v
	}
	if q.Has("protocol") {
		v := strings.ToLower(strings.TrimSpace(q.Get("protocol")))
		if v == "" || len(v) > 32 {
			return parsedSGRulesQuery{}, fmt.Errorf("protocol must be 1..32 characters")
		}
		pq.Filters.Protocol = v
	}
	if q.Has("port") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("port")))
		if err != nil || v < 0 || v > 65535 {
			return parsedSGRulesQuery{}, fmt.Errorf("port must be an integer between 0 and 65535")
		}
		pq.Filters.Port = &v
	}
	if q.Has("peer_kind") {
		v := strings.ToLower(strings.TrimSpace(q.Get("peer_kind")))
		if _, ok := allowedPeerKinds[v]; !ok {
			return parsedSGRulesQuery{}, fmt.Errorf("peer_kind must be one of cidr, security_group, prefix_list")
		}
		pq.Filters.PeerKind = v
	}
	for _, key := range []string{"public_only", "is_public"} {
		if !q.Has(key) {
			continue
		}
		raw := strings.ToLower(strings.TrimSpace(q.Get(key)))
		if raw != "true" && raw != "false" {
			return parsedSGRulesQuery{}, fmt.Errorf("%s must be true or false", key)
		}
		val := raw == "true"
		if key == "public_only" {
			pq.Filters.PublicOnly = &val
		} else {
			pq.Filters.IsPublic = &val
		}
	}
	for _, key := range []string{"exposure_class", "cidr_scope"} {
		if !q.Has(key) {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(q.Get(key)))
		if _, ok := allowedExposureClasses[v]; !ok {
			return parsedSGRulesQuery{}, fmt.Errorf("%s must be one of public_any, public_specific, rfc1918, link_local, private_other, unknown", key)
		}
		if key == "exposure_class" {
			pq.Filters.ExposureClass = v
		} else {
			pq.Filters.CIDRScope = v
		}
	}
	if q.Has("limit") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || v < 1 || v > MaxSGRulesLimit {
			return parsedSGRulesQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxSGRulesLimit)
		}
		pq.Limit = v
	}
	if pq.Filters.ExposureClass != "" && pq.Filters.CIDRScope != "" &&
		pq.Filters.ExposureClass != pq.Filters.CIDRScope {
		return parsedSGRulesQuery{}, fmt.Errorf("exposure_class and cidr_scope must not conflict")
	}
	if q.Has("offset") {
		return parsedSGRulesQuery{}, fmt.Errorf("offset is not supported on this endpoint; use cursor")
	}
	if q.Has("cursor") {
		raw := strings.TrimSpace(q.Get("cursor"))
		if raw == "" {
			return parsedSGRulesQuery{}, fmt.Errorf("cursor must not be empty")
		}
		cursor, err := decodeSGRuleCursor(raw, pq.Filters)
		if err != nil {
			return parsedSGRulesQuery{}, err
		}
		pq.Cursor = cursor
	}
	return pq, nil
}

// buildSGRulesSGListQuery anchors strictly on the cloud_resource_type index.
func buildSGRulesSGListQuery(access querycontract.RepositoryAccessFilter, pq parsedSGRulesQuery) (string, map[string]any) {
	params := map[string]any{"fetch_limit": maxSecurityGroupsFetchLimit}
	predicates := []string{"sg.resource_type = 'aws_ec2_security_group'"}
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		predicates = append(predicates, "sg.scope_id IN $allowed_scope_ids")
	}
	if pq.Filters.AccountID != "" {
		params["account_id"] = pq.Filters.AccountID
		predicates = append(predicates, "sg.account_id = $account_id")
	}
	if pq.Filters.Region != "" {
		params["region"] = pq.Filters.Region
		predicates = append(predicates, "sg.region = $region")
	}
	if pq.Filters.SecurityGroupID != "" {
		params["security_group_id"] = pq.Filters.SecurityGroupID
		predicates = append(predicates, "(sg.resource_id = $security_group_id OR sg.uid = $security_group_id)")
	}
	if pq.Filters.SecurityGroupName != "" {
		params["security_group_name"] = pq.Filters.SecurityGroupName
		predicates = append(predicates, "sg.name = $security_group_name")
	}
	matchClause := "MATCH (sg:CloudResource {resource_type: 'aws_ec2_security_group'})"
	if pq.Filters.VPCID != "" {
		params["vpc_id"] = pq.Filters.VPCID
		vpcAnchor := "(vpc:CloudResource {resource_id: $vpc_id})"
		if strings.HasPrefix(pq.Filters.VPCID, "cloud:") {
			vpcAnchor = "(vpc:CloudResource {uid: $vpc_id})"
		}
		matchClause = "MATCH " + vpcAnchor + "<-[:AWS_ec2_security_group_in_vpc]-(sg:CloudResource {resource_type: 'aws_ec2_security_group'})"
		if access.Scoped() {
			predicates = append(predicates, "vpc.scope_id IN $allowed_scope_ids")
		}
	}
	cypher := matchClause + "\nWHERE " +
		strings.Join(predicates, " AND ") + "\n" +
		"RETURN sg.uid AS uid,\n" +
		"       coalesce(sg.resource_id, '') AS resource_id,\n" +
		"       coalesce(sg.name, '') AS name,\n" +
		"       coalesce(sg.account_id, '') AS account_id,\n" +
		"       coalesce(sg.region, '') AS region\n" +
		"ORDER BY sg.account_id ASC, sg.region ASC, sg.uid ASC\n" +
		"LIMIT $fetch_limit"
	return cypher, params
}

// buildSGVPCQuery resolves each security group's VPC via the
// AWS_ec2_security_group_in_vpc edge (never a scalar property).
func buildSGVPCQuery(access querycontract.RepositoryAccessFilter, sgUIDs []string) (string, map[string]any) {
	params := map[string]any{"sg_uids": sgUIDs, "row_limit": maxSecurityGroupSecondaryFetchLimit}
	scopeClause := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeClause = "\nWHERE vpc.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $sg_uids AS target_sg_uid\n" +
		"MATCH (sg:CloudResource {uid: target_sg_uid})-[:AWS_ec2_security_group_in_vpc]->(vpc:CloudResource)" + scopeClause + "\n" +
		"RETURN target_sg_uid AS sg_uid,\n" +
		"       coalesce(vpc.resource_id, '') AS vpc_id,\n" +
		"       coalesce(vpc.uid, '') AS vpc_uid\n" +
		"ORDER BY target_sg_uid ASC, vpc_uid ASC\n" +
		"LIMIT $row_limit"
	return cypher, params
}

// buildSGENICountQuery counts ENIs per security group via
// AWS_ec2_network_interface_uses_security_group.
func buildSGENICountQuery(access querycontract.RepositoryAccessFilter, sgUIDs []string) (string, map[string]any) {
	params := map[string]any{"sg_uids": sgUIDs, "row_limit": maxSecurityGroupSecondaryFetchLimit}
	scopeClause := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeClause = "\nWHERE eni.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $sg_uids AS target_sg_uid\n" +
		"MATCH (eni:CloudResource)-[:AWS_ec2_network_interface_uses_security_group]->(sg:CloudResource {uid: target_sg_uid})" + scopeClause + "\n" +
		"RETURN target_sg_uid AS sg_uid, count(eni) AS eni_count\n" +
		"ORDER BY target_sg_uid ASC\n" +
		"LIMIT $row_limit"
	return cypher, params
}

// decodeSGRules joins SG, rule, VPC, and ENI-count rows into redacted items.
func decodeSGRules(sgRows, ruleRows, vpcRows, eniCountRows []map[string]any) []SGRuleItem {
	sgByUID := make(map[string]map[string]any, len(sgRows))
	for _, row := range sgRows {
		if uid := stringValue(row["uid"]); uid != "" {
			sgByUID[uid] = row
		}
	}
	vpcBySG := make(map[string]string, len(vpcRows))
	vpcUIDBySG := make(map[string]string, len(vpcRows))
	for _, row := range vpcRows {
		sgUID := stringValue(row["sg_uid"])
		if sgUID == "" {
			continue
		}
		if _, exists := vpcBySG[sgUID]; !exists {
			vpcUIDBySG[sgUID] = stringValue(row["vpc_uid"])
			vpcBySG[sgUID] = stringValue(row["vpc_id"])
			if vpcBySG[sgUID] == "" {
				vpcBySG[sgUID] = stringValue(row["vpc_uid"])
			}
		}
	}
	eniBySG := make(map[string]int, len(eniCountRows))
	for _, row := range eniCountRows {
		if sgUID := stringValue(row["sg_uid"]); sgUID != "" {
			if n := optIntValue(row["eni_count"]); n != nil {
				eniBySG[sgUID] = *n
			}
		}
	}
	out := make([]SGRuleItem, 0, len(ruleRows))
	for _, row := range ruleRows {
		sgUID := stringValue(row["sg_uid"])
		sg := sgByUID[sgUID]
		if sg == nil {
			continue
		}
		dir := strings.ToLower(stringValue(row["direction"]))
		if dir == "" {
			if strings.EqualFold(stringValue(row["rel_type"]), "ALLOWS_EGRESS") {
				dir = "egress"
			} else {
				dir = "ingress"
			}
		}
		rawCIDR := stringValue(row["cidr"])
		prefixList := stringValue(row["prefix_list_id"])
		labels := stringSliceValue(row["endpoint_labels"])
		peerKind := ""
		for _, l := range labels {
			switch l {
			case "CidrBlock":
				peerKind = "cidr"
			case "PrefixList":
				peerKind = "prefix_list"
			case "CloudResource":
				peerKind = "security_group"
			}
		}
		if peerKind == "" {
			peerKind = "cidr"
			if rawCIDR == "" && prefixList != "" {
				peerKind = "prefix_list"
			} else if rawCIDR == "" {
				peerKind = "security_group"
			}
		}
		class := querycontract.ClassifyCIDR(rawCIDR)
		proto := strings.ToLower(stringValue(row["ip_protocol"]))
		item := SGRuleItem{
			RuleUID:           stringValue(row["rule_uid"]),
			SecurityGroupUID:  sgUID,
			SecurityGroupID:   stringValue(sg["resource_id"]),
			SecurityGroupName: stringValue(sg["name"]),
			AccountID:         stringValue(sg["account_id"]),
			Region:            stringValue(sg["region"]),
			VPCID:             vpcBySG[sgUID],
			vpcUID:            vpcUIDBySG[sgUID],
			Direction:         dir,
			Protocol:          proto,
			IPProtocol:        proto,
			FromPort:          optIntValue(row["from_port"]),
			ToPort:            optIntValue(row["to_port"]),
			PeerKind:          peerKind,
			AttachedENICount:  eniBySG[sgUID],
		}
		switch peerKind {
		case "cidr":
			item.CIDR = querycontract.RedactCIDR(rawCIDR)
			item.CIDRScope = class
			item.ExposureClass = class
			item.IsPublic = querycontract.IsPublicCIDR(rawCIDR)
			item.IsInternet = boolValue(row["rule_is_internet"]) || boolValue(row["cidr_is_internet"]) || class == querycontract.CIDRClassPublicAny
		case "prefix_list":
			item.PeerPrefixListID = prefixList
			if item.PeerPrefixListID == "" {
				item.PeerPrefixListID = stringValue(row["endpoint_resource_id"])
			}
		default:
			// Never emit a CidrBlock uid (deterministic hash oracle).
			isCidrBlock := false
			for _, l := range labels {
				if l == "CidrBlock" {
					isCidrBlock = true
				}
			}
			if !isCidrBlock {
				item.PeerSecurityGroupID = stringValue(row["endpoint_resource_id"])
				item.PeerSecurityGroupName = stringValue(row["endpoint_name"])
			}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SecurityGroupUID != out[j].SecurityGroupUID {
			return out[i].SecurityGroupUID < out[j].SecurityGroupUID
		}
		if out[i].Direction != out[j].Direction {
			return out[i].Direction < out[j].Direction
		}
		return out[i].RuleUID < out[j].RuleUID
	})
	return out
}

// filterSGRules applies direction/protocol/port/peer/exposure/VPC filters.
func filterSGRules(items []SGRuleItem, pq parsedSGRulesQuery) []SGRuleItem {
	wantExposure := pq.Filters.ExposureClass
	if wantExposure == "" {
		wantExposure = pq.Filters.CIDRScope
	}
	out := make([]SGRuleItem, 0, len(items))
	for _, it := range items {
		if pq.Filters.VPCID != "" && it.VPCID != pq.Filters.VPCID && it.vpcUID != pq.Filters.VPCID {
			continue
		}
		if pq.Filters.Direction != "" && it.Direction != pq.Filters.Direction {
			continue
		}
		if pq.Filters.Protocol != "" && it.Protocol != pq.Filters.Protocol {
			continue
		}
		if pq.Filters.PeerKind != "" && it.PeerKind != pq.Filters.PeerKind {
			continue
		}
		if wantExposure != "" && it.ExposureClass != wantExposure {
			continue
		}
		if pq.Filters.PublicOnly != nil && *pq.Filters.PublicOnly && !it.IsPublic {
			continue
		}
		if pq.Filters.IsPublic != nil && it.IsPublic != *pq.Filters.IsPublic {
			continue
		}
		if pq.Filters.Port != nil {
			probe := SecurityGroupRuleSummary{IPProtocol: it.Protocol, FromPort: it.FromPort, ToPort: it.ToPort}
			if !ruleCoversPort(probe, *pq.Filters.Port) {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// paginateSGRules separates scan truncation (bounded fetch cap) from page
// truncation so the final page never emits a bogus continuation.
func paginateSGRules(items []SGRuleItem, pq parsedSGRulesQuery, hitFetchCap bool) (page []SGRuleItem, total int, scanTruncated, pageTruncated bool) {
	total = len(items)
	scanTruncated = hitFetchCap
	start := 0
	if pq.Cursor != nil {
		start = sort.Search(len(items), func(i int) bool { return sgRuleAfterCursor(items[i], pq.Cursor) })
	}
	if start >= len(items) {
		return []SGRuleItem{}, total, scanTruncated, false
	}
	window := items[start:]
	if len(window) > pq.Limit {
		pageTruncated = true
		window = window[:pq.Limit]
	}
	return window, total, scanTruncated, pageTruncated
}
