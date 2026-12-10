// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultSecurityGroupsLimit is the default page size for
	// GET /api/v0/security/network/security-groups.
	DefaultSecurityGroupsLimit = 25
	// MaxSecurityGroupsLimit is the maximum page size for
	// GET /api/v0/security/network/security-groups.
	MaxSecurityGroupsLimit = 100

	maxSecurityGroupsFetchLimit = 1000
	maxRulesPerGroup            = 100
	maxAttachmentsPerGroup      = 50
)

var allowedSecurityGroupRisks = map[string]struct{}{
	"public_non_web":    {},
	"public_all_egress": {},
	"ssh":               {},
	"db_ports":          {},
	"unused":            {},
}

var commonDatabasePorts = []int{1433, 1521, 3306, 5432, 5439, 5984, 6379, 9042, 9200, 9300, 11211, 27017}

// SecurityGroupsFilters echoes validated query parameters for
// GET /api/v0/security/network/security-groups.
type SecurityGroupsFilters struct {
	AccountID    string `json:"account_id,omitempty"`
	Region       string `json:"region,omitempty"`
	Risk         string `json:"risk,omitempty"`
	Query        string `json:"q,omitempty"`
	IncludeRules *bool  `json:"include_rules,omitempty"`
}

// SecurityGroupRuleSummary describes one materialized :SecurityGroupRule and its
// :CidrBlock / :PrefixList / referenced :CloudResource endpoint.
type SecurityGroupRuleSummary struct {
	RuleUID      string `json:"rule_uid"`
	Direction    string `json:"direction"`
	IPProtocol   string `json:"ip_protocol,omitempty"`
	FromPort     *int   `json:"from_port,omitempty"`
	ToPort       *int   `json:"to_port,omitempty"`
	SourceKind   string `json:"source_kind,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
	EndpointType string `json:"endpoint_type,omitempty"`
	IsInternet   bool   `json:"is_internet"`
}

// SecurityGroupAttachment describes one ENI/resource attachment for a security group.
type SecurityGroupAttachment struct {
	ENIUID       string `json:"eni_uid"`
	ENIID        string `json:"eni_id,omitempty"`
	ResourceUID  string `json:"resource_uid,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceName string `json:"resource_name,omitempty"`
}

// SecurityGroupItem represents one AWS EC2 security group with risk posture,
// ENI attachments, and expandable ingress/egress rules.
type SecurityGroupItem struct {
	UID                  string                     `json:"uid"`
	ARN                  string                     `json:"arn,omitempty"`
	ResourceID           string                     `json:"resource_id,omitempty"`
	Name                 string                     `json:"name,omitempty"`
	AccountID            string                     `json:"account_id,omitempty"`
	AccountName          string                     `json:"account_name,omitempty"`
	Region               string                     `json:"region,omitempty"`
	RiskFlags            []string                   `json:"risk_flags"`
	IngressRuleCount     int                        `json:"ingress_rule_count"`
	EgressRuleCount      int                        `json:"egress_rule_count"`
	InternetIngressCount int                        `json:"internet_ingress_count"`
	InternetEgressCount  int                        `json:"internet_egress_count"`
	AttachedENICount     int                        `json:"attached_eni_count"`
	Attachments          []SecurityGroupAttachment  `json:"attachments"`
	IngressRules         []SecurityGroupRuleSummary `json:"ingress_rules,omitempty"`
	EgressRules          []SecurityGroupRuleSummary `json:"egress_rules,omitempty"`
}

// SecurityGroupsResponse is the data payload returned by
// GET /api/v0/security/network/security-groups.
type SecurityGroupsResponse struct {
	SecurityGroups []SecurityGroupItem   `json:"security_groups"`
	Count          int                   `json:"count"`
	TotalMatched   int                   `json:"total_matched"`
	Limit          int                   `json:"limit"`
	Offset         int                   `json:"offset"`
	Truncated      bool                  `json:"truncated"`
	Filters        SecurityGroupsFilters `json:"filters"`
	Scoped         bool                  `json:"scoped,omitempty"`
}

type parsedSecurityGroupsQuery struct {
	Filters SecurityGroupsFilters
	Limit   int
	Offset  int
}

func (f SecurityGroupsFilters) includeRulesEnabled() bool {
	return f.IncludeRules == nil || *f.IncludeRules
}

func parseSecurityGroupsParams(r *http.Request) (parsedSecurityGroupsQuery, error) {
	q := r.URL.Query()
	pq := parsedSecurityGroupsQuery{
		Limit:  DefaultSecurityGroupsLimit,
		Offset: 0,
	}
	if q.Has("account_id") {
		v := strings.TrimSpace(q.Get("account_id"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("account_id must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.AccountID = v
	}
	if q.Has("region") {
		v := strings.TrimSpace(q.Get("region"))
		if v == "" || len(v) > 64 {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("region must be 1..64 characters")
		}
		pq.Filters.Region = v
	}
	if q.Has("risk") {
		v := strings.ToLower(strings.TrimSpace(q.Get("risk")))
		if _, ok := allowedSecurityGroupRisks[v]; !ok {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("risk must be one of public_non_web, public_all_egress, ssh, db_ports, unused")
		}
		pq.Filters.Risk = v
	}
	if q.Has("q") {
		v := strings.TrimSpace(q.Get("q"))
		if v == "" || len(v) > maxFilterValueLength {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("q must be 1..%d characters", maxFilterValueLength)
		}
		pq.Filters.Query = v
	}
	if q.Has("include_rules") {
		raw := strings.ToLower(strings.TrimSpace(q.Get("include_rules")))
		if raw != "true" && raw != "false" {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("include_rules must be true or false")
		}
		val := raw == "true"
		pq.Filters.IncludeRules = &val
	}
	if q.Has("limit") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || v < 1 || v > MaxSecurityGroupsLimit {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxSecurityGroupsLimit)
		}
		pq.Limit = v
	}
	if q.Has("offset") {
		v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
		if err != nil || v < 0 || v > maxOffset {
			return parsedSecurityGroupsQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", maxOffset)
		}
		pq.Offset = v
	}
	return pq, nil
}

// buildSecurityGroupsListQuery anchors strictly on the cloud_resource_type
// index ({resource_type: 'aws_ec2_security_group'}).
func buildSecurityGroupsListQuery(
	access querycontract.RepositoryAccessFilter,
	pq parsedSecurityGroupsQuery,
) (string, map[string]any) {
	params := map[string]any{
		"fetch_limit": maxSecurityGroupsFetchLimit,
	}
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
	if pq.Filters.Query != "" {
		params["query_lower"] = strings.ToLower(pq.Filters.Query)
		predicates = append(predicates, "(toLower(coalesce(sg.name, '')) CONTAINS $query_lower OR toLower(coalesce(sg.resource_id, '')) CONTAINS $query_lower OR toLower(coalesce(sg.uid, '')) CONTAINS $query_lower)")
	}
	cypher := "MATCH (sg:CloudResource {resource_type: 'aws_ec2_security_group'})\nWHERE " +
		strings.Join(predicates, " AND ") + "\n" +
		"RETURN sg.uid AS uid,\n" +
		"       coalesce(sg.arn, '') AS arn,\n" +
		"       coalesce(sg.resource_id, '') AS resource_id,\n" +
		"       coalesce(sg.name, '') AS name,\n" +
		"       coalesce(sg.account_id, '') AS account_id,\n" +
		"       coalesce(sg.region, '') AS region\n" +
		"ORDER BY sg.account_id ASC, sg.region ASC, sg.uid ASC\n" +
		"LIMIT $fetch_limit"
	return cypher, params
}

// securityGroupRulesCypher hydrates ingress/egress :SecurityGroupRule nodes and
// their :CidrBlock / :PrefixList / :CloudResource targets via CloudResource(uid).
const securityGroupRulesCypher = `UNWIND $sg_uids AS target_sg_uid
MATCH (sg:CloudResource {uid: target_sg_uid})-[allow:ALLOWS_INGRESS|ALLOWS_EGRESS]->(rule:SecurityGroupRule)-[:TO]->(ep)
WHERE ep:CidrBlock OR ep:PrefixList OR ep:CloudResource
RETURN target_sg_uid AS sg_uid,
       type(allow) AS rel_type,
       rule.uid AS rule_uid,
       coalesce(rule.direction, '') AS direction,
       coalesce(rule.ip_protocol, '') AS ip_protocol,
       rule.from_port AS from_port,
       rule.to_port AS to_port,
       coalesce(rule.source_kind, '') AS source_kind,
       coalesce(rule.is_internet, false) AS rule_is_internet,
       labels(ep) AS endpoint_labels,
       coalesce(ep.cidr, '') AS cidr,
       coalesce(ep.is_internet, false) AS cidr_is_internet,
       coalesce(ep.prefix_list_id, '') AS prefix_list_id,
       coalesce(ep.uid, '') AS endpoint_uid,
       coalesce(ep.resource_id, '') AS endpoint_resource_id,
       coalesce(ep.name, '') AS endpoint_name
ORDER BY target_sg_uid ASC, rel_type ASC, rule_uid ASC`

// securityGroupENIsCypher resolves ENIs referencing each security group via
// AWS_ec2_network_interface_uses_security_group.
const securityGroupENIsCypher = `UNWIND $sg_uids AS target_sg_uid
MATCH (eni:CloudResource)-[:AWS_ec2_network_interface_uses_security_group]->(sg:CloudResource {uid: target_sg_uid})
RETURN target_sg_uid AS sg_uid,
       eni.uid AS eni_uid,
       coalesce(eni.resource_id, '') AS eni_id
ORDER BY target_sg_uid ASC, eni_uid ASC`

// securityGroupENIAttachmentsCypher resolves compute/network resources attached
// to each ENI via AWS_ec2_network_interface_attached_to_resource.
const securityGroupENIAttachmentsCypher = `UNWIND $eni_uids AS target_eni_uid
MATCH (eni:CloudResource {uid: target_eni_uid})-[:AWS_ec2_network_interface_attached_to_resource]->(res:CloudResource)
RETURN target_eni_uid AS eni_uid,
       res.uid AS resource_uid,
       coalesce(res.resource_id, '') AS resource_id,
       coalesce(res.resource_type, '') AS resource_type,
       coalesce(res.name, '') AS resource_name
ORDER BY target_eni_uid ASC, resource_uid ASC`

func isAllTrafficRule(r SecurityGroupRuleSummary) bool {
	proto := strings.ToLower(strings.TrimSpace(r.IPProtocol))
	if proto == "-1" || proto == "all" || proto == "" {
		return true
	}
	return r.FromPort != nil && r.ToPort != nil && *r.FromPort <= 0 && *r.ToPort >= 65535
}

func ruleCoversPort(r SecurityGroupRuleSummary, port int) bool {
	if isAllTrafficRule(r) {
		return true
	}
	if r.FromPort == nil || r.ToPort == nil {
		return false
	}
	from, to := *r.FromPort, *r.ToPort
	if from < 0 && to < 0 {
		return true
	}
	return from <= port && port <= to
}

func ruleCoversAnyDBPort(r SecurityGroupRuleSummary) bool {
	for _, p := range commonDatabasePorts {
		if ruleCoversPort(r, p) {
			return true
		}
	}
	return false
}

func ruleAllowsNonWebPort(r SecurityGroupRuleSummary) bool {
	if isAllTrafficRule(r) {
		return true
	}
	if r.FromPort == nil || r.ToPort == nil {
		return true
	}
	from, to := *r.FromPort, *r.ToPort
	if from < 0 && to < 0 {
		return true
	}
	if from == 80 && to == 80 {
		return false
	}
	if from == 443 && to == 443 {
		return false
	}
	return true
}

func boolValue(raw any) bool {
	b, ok := raw.(bool)
	return ok && b
}

func optIntValue(raw any) *int {
	switch v := raw.(type) {
	case int:
		val := v
		return &val
	case int64:
		val := int(v)
		return &val
	case int32:
		val := int(v)
		return &val
	case float64:
		val := int(v)
		return &val
	default:
		return nil
	}
}
