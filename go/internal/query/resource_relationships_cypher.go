// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	cloudResourceRelDirectionBoth     = "both"
	cloudResourceRelDirectionInbound  = "inbound"
	cloudResourceRelDirectionOutbound = "outbound"

	cloudResourceRelAppSyncExclusion = "coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'"
	cloudResourcePeerAppSyncExclude  = "coalesce(peer.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(peer.data_type, '') <> 'aws_appsync_api_key'"
)

// cloudResourceAnchorLookupProps orders exact single-property indexed seeks
// against :CloudResource (uid unique constraint, arn index, resource_id index).
var cloudResourceAnchorLookupProps = []string{"uid", "arn", "resource_id"}

// cloudResourceRelFilter captures the validated query parameters for
// GET /api/v0/cloud/resources/{id}/relationships.
type cloudResourceRelFilter struct {
	ID               string
	Direction        string
	RelationshipType string
	TargetType       string
	AccountID        string
	Limit            int
}

// buildCloudResourceRelAnchorQuery builds an exact single-property indexed seek
// on :CloudResource (uid, arn, or resource_id) with optional account_id and
// scoped-grant visibility predicates.
func buildCloudResourceRelAnchorQuery(
	prop string,
	id string,
	accountID string,
	access querycontract.RepositoryAccessFilter,
) (string, map[string]any) {
	params := map[string]any{"id": id}
	predicates := []string{cloudResourceRelAppSyncExclusion}
	if accountID != "" {
		predicates = append(predicates, "n.account_id = $account_id")
		params["account_id"] = accountID
	}
	if access.Scoped() {
		params = access.GraphParams(params)
		predicates = append(predicates, cloudResourceRelAnchorScopePredicate(access))
	}
	cypher := "MATCH (n:CloudResource {" + prop + ": $id})\n" +
		"WHERE " + strings.Join(predicates, "\n  AND ") + "\n" +
		"RETURN n.uid AS uid,\n" +
		"       coalesce(n.id, n.uid, '') AS id,\n" +
		"       coalesce(n.name, '') AS name,\n" +
		"       coalesce(n.resource_type, '') AS resource_type,\n" +
		"       coalesce(n.account_id, '') AS account_id,\n" +
		"       coalesce(n.region, '') AS region,\n" +
		"       coalesce(n.arn, '') AS arn,\n" +
		"       coalesce(n.resource_id, '') AS resource_id,\n" +
		"       coalesce(n.collector_kind, '') AS provider\n" +
		"ORDER BY n.uid ASC\n" +
		"LIMIT 2"
	return cypher, params
}

func cloudResourceRelAnchorScopePredicate(access querycontract.RepositoryAccessFilter) string {
	disjuncts := []string{
		"n.scope_id IN $allowed_scope_ids",
		"n.repo_id IN $allowed_repository_ids",
		"n.repo_id IN $allowed_scope_ids",
		"n.owning_repo_id IN $allowed_repository_ids",
	}
	if len(access.GrantedRepositoryIDs()) > 0 {
		disjuncts = append(disjuncts, "EXISTS { MATCH (n)<-[:USES]-(wi:WorkloadInstance) WHERE wi.repo_id IN $allowed_repository_ids }")
	}
	return "(" + strings.Join(disjuncts, " OR ") + ")"
}

const (
	cloudResourceRelPeerKeyExpr = "CASE WHEN 'CidrBlock' IN labels(peer) THEN 'cidr:' + coalesce(peer.address_family, 'unknown') ELSE coalesce(peer.uid, peer.id, peer.name, '') END"

	cloudResourceRelPeerScopePredicate = "((r.scope_id IS NULL OR r.scope_id IN $allowed_scope_ids) " +
		"AND (CASE WHEN 'CloudResource' IN labels(peer) " +
		"THEN (peer.scope_id IN $allowed_scope_ids OR peer.repo_id IN $allowed_repository_ids OR peer.repo_id IN $allowed_scope_ids OR peer.owning_repo_id IN $allowed_repository_ids) " +
		"ELSE ((peer.scope_id IS NULL OR peer.scope_id IN $allowed_scope_ids) AND (r.scope_id IN $allowed_scope_ids OR peer.scope_id IN $allowed_scope_ids OR peer.repo_id IN $allowed_repository_ids OR peer.repo_id IN $allowed_scope_ids OR peer.owning_repo_id IN $allowed_repository_ids)) END))"

	cloudResourceRuleEndpointScopePredicate = "((r.scope_id IS NULL OR r.scope_id IN $allowed_scope_ids) " +
		"AND (CASE WHEN 'CloudResource' IN labels(ep) " +
		"THEN (ep.scope_id IN $allowed_scope_ids OR ep.repo_id IN $allowed_repository_ids OR ep.repo_id IN $allowed_scope_ids OR ep.owning_repo_id IN $allowed_repository_ids) " +
		"ELSE (r.scope_id IN $allowed_scope_ids AND (ep.scope_id IS NULL OR ep.scope_id IN $allowed_scope_ids)) END))"
)

var cloudResourceRelOuterColumns = []string{
	"direction", "relationship_type", "peer_key", "edge_id",
	"peer_uid", "peer_name", "peer_resource_type", "peer_account_id", "peer_region", "peer_arn",
	"peer_labels", "peer_cidr", "peer_address_family", "peer_prefix_list_id",
	"rule_direction", "rule_ip_protocol", "rule_from_port", "rule_to_port", "rule_source_kind", "rule_is_internet",
	"wildcard_scope_kind", "wildcard_service", "wildcard_resource_pattern",
	"actions", "action_count", "evaluation_scope", "grant_sources", "wildcard_tier", "conditioned", "condition_keys",
	"principal_kind", "primitives", "primitive_count", "protocols", "port_ranges",
	"reachability_scope", "target_auth_posture", "resolution_mode", "confidence_tier", "evidence_source",
	"edge_relationship_type", "rationale", "source_tool",
}

// buildCloudResourceRelationshipsQuery builds a bounded, keyset-paginated 1-hop
// traversal anchored strictly on CloudResource(uid) (cloud_resource_uid_unique).
// Projects only allowlisted non-secret edge and neighbor attributes.
func buildCloudResourceRelationshipsQuery(
	anchorUID string,
	filter cloudResourceRelFilter,
	cursor *cloudResourceRelCursor,
	access querycontract.RepositoryAccessFilter,
) (string, map[string]any) {
	params := map[string]any{
		"uid":   anchorUID,
		"limit": filter.Limit + 1,
	}
	if filter.RelationshipType != "" {
		params["relationship_type_upper"] = strings.ToUpper(filter.RelationshipType)
	}
	if filter.TargetType != "" {
		params["target_type_lower"] = strings.ToLower(filter.TargetType)
	}
	if cursor != nil {
		params["cursor_rel_type"] = cursor.RelationshipType
		params["cursor_peer_key"] = cursor.PeerKey
		params["cursor_edge_id"] = cursor.EdgeID
	}
	if access.Scoped() {
		params = access.GraphParams(params)
	}

	includeInbound := filter.Direction == cloudResourceRelDirectionInbound || filter.Direction == cloudResourceRelDirectionBoth
	includeOutbound := filter.Direction == cloudResourceRelDirectionOutbound || filter.Direction == cloudResourceRelDirectionBoth
	if cursor != nil && cursor.Direction == cloudResourceRelDirectionOutbound {
		includeInbound = false
	}

	var branches []string
	if includeInbound {
		applyCursor := cursor != nil && cursor.Direction == cloudResourceRelDirectionInbound
		branches = append(branches, cloudResourceRelBranchCypher(cloudResourceRelDirectionInbound, filter, applyCursor, access))
	}
	if includeOutbound {
		applyCursor := cursor != nil && cursor.Direction == cloudResourceRelDirectionOutbound
		branches = append(branches, cloudResourceRelBranchCypher(cloudResourceRelDirectionOutbound, filter, applyCursor, access))
	}

	if len(branches) == 1 {
		return branches[0], params
	}
	cypher := "CALL {\n" +
		strings.Join(branches, "\nUNION ALL\n") +
		"\n}\nRETURN " + strings.Join(cloudResourceRelOuterColumns, ",\n       ") + "\n" +
		"ORDER BY direction ASC, relationship_type ASC, peer_key ASC, edge_id ASC\n" +
		"LIMIT $limit"
	return cypher, params
}

func cloudResourceRelBranchCypher(
	dir string,
	filter cloudResourceRelFilter,
	applyCursor bool,
	access querycontract.RepositoryAccessFilter,
) string {
	pattern := "MATCH (n:CloudResource {uid: $uid})-[r]->(peer)"
	if dir == cloudResourceRelDirectionInbound {
		pattern = "MATCH (n:CloudResource {uid: $uid})<-[r]-(peer)"
	}

	predicates := []string{cloudResourcePeerAppSyncExclude}
	if filter.RelationshipType != "" {
		predicates = append(predicates, "toUpper(type(r)) = $relationship_type_upper")
	}
	if filter.TargetType != "" {
		predicates = append(predicates, "toLower(coalesce(peer.resource_type, labels(peer)[0], '')) = $target_type_lower")
	}
	if access.Scoped() {
		predicates = append(predicates, cloudResourceRelPeerScopePredicate)
	}
	if applyCursor {
		predicates = append(predicates,
			"(type(r) > $cursor_rel_type OR (type(r) = $cursor_rel_type AND "+cloudResourceRelPeerKeyExpr+" > $cursor_peer_key) OR (type(r) = $cursor_rel_type AND "+cloudResourceRelPeerKeyExpr+" = $cursor_peer_key AND elementId(r) > $cursor_edge_id))")
	}

	return pattern + "\n" +
		"WHERE " + strings.Join(predicates, "\n  AND ") + "\n" +
		"RETURN '" + dir + "' AS direction,\n" +
		"       type(r) AS relationship_type,\n" +
		"       " + cloudResourceRelPeerKeyExpr + " AS peer_key,\n" +
		"       elementId(r) AS edge_id,\n" +
		"       coalesce(peer.uid, peer.id, '') AS peer_uid,\n" +
		"       coalesce(peer.name, peer.prefix_list_id, peer.resource_pattern, '') AS peer_name,\n" +
		"       coalesce(peer.resource_type, '') AS peer_resource_type,\n" +
		"       coalesce(peer.account_id, '') AS peer_account_id,\n" +
		"       coalesce(peer.region, '') AS peer_region,\n" +
		"       coalesce(peer.arn, '') AS peer_arn,\n" +
		"       labels(peer) AS peer_labels,\n" +
		"       coalesce(peer.cidr, '') AS peer_cidr,\n" +
		"       coalesce(peer.address_family, '') AS peer_address_family,\n" +
		"       coalesce(peer.prefix_list_id, '') AS peer_prefix_list_id,\n" +
		"       coalesce(peer.direction, '') AS rule_direction,\n" +
		"       coalesce(peer.ip_protocol, '') AS rule_ip_protocol,\n" +
		"       peer.from_port AS rule_from_port,\n" +
		"       peer.to_port AS rule_to_port,\n" +
		"       coalesce(peer.source_kind, '') AS rule_source_kind,\n" +
		"       peer.is_internet AS rule_is_internet,\n" +
		"       coalesce(peer.scope_kind, '') AS wildcard_scope_kind,\n" +
		"       coalesce(peer.service, '') AS wildcard_service,\n" +
		"       coalesce(peer.resource_pattern, '') AS wildcard_resource_pattern,\n" +
		"       r.actions AS actions,\n" +
		"       r.action_count AS action_count,\n" +
		"       coalesce(r.evaluation_scope, '') AS evaluation_scope,\n" +
		"       r.grant_sources AS grant_sources,\n" +
		"       coalesce(r.wildcard_tier, '') AS wildcard_tier,\n" +
		"       r.conditioned AS conditioned,\n" +
		"       r.condition_keys AS condition_keys,\n" +
		"       coalesce(r.principal_kind, '') AS principal_kind,\n" +
		"       r.primitives AS primitives,\n" +
		"       r.primitive_count AS primitive_count,\n" +
		"       r.protocols AS protocols,\n" +
		"       r.port_ranges AS port_ranges,\n" +
		"       coalesce(r.reachability_scope, '') AS reachability_scope,\n" +
		"       coalesce(r.target_auth_posture, '') AS target_auth_posture,\n" +
		"       coalesce(r.resolution_mode, '') AS resolution_mode,\n" +
		"       coalesce(r.confidence_tier, '') AS confidence_tier,\n" +
		"       coalesce(r.evidence_source, '') AS evidence_source,\n" +
		"       coalesce(r.relationship_type, '') AS edge_relationship_type,\n" +
		"       coalesce(r.rationale, '') AS rationale,\n" +
		"       coalesce(r.source_tool, '') AS source_tool\n" +
		"ORDER BY relationship_type ASC, peer_key ASC, edge_id ASC\n" +
		"LIMIT $limit"
}

// buildCloudResourceRuleEndpointsQuery hydrates the TO endpoint for an already
// bounded page of SecurityGroupRule peers (anchored on security_group_rule_uid_unique).
func buildCloudResourceRuleEndpointsQuery(
	ruleUIDs []string,
	access querycontract.RepositoryAccessFilter,
) (string, map[string]any) {
	params := map[string]any{
		"rule_uids": ruleUIDs,
		"limit":     len(ruleUIDs) * 4,
	}
	predicates := []string{
		"('CidrBlock' IN labels(ep) OR 'PrefixList' IN labels(ep) OR 'CloudResource' IN labels(ep))",
	}
	if access.Scoped() {
		params = access.GraphParams(params)
		predicates = append(predicates, cloudResourceRuleEndpointScopePredicate)
	}
	cypher := "UNWIND $rule_uids AS rule_uid\n" +
		"MATCH (rule:SecurityGroupRule {uid: rule_uid})-[r:TO]->(ep)\n" +
		"WHERE " + strings.Join(predicates, "\n  AND ") + "\n" +
		"RETURN rule_uid,\n" +
		"       labels(ep) AS endpoint_labels,\n" +
		"       coalesce(ep.uid, ep.id, '') AS endpoint_uid,\n" +
		"       coalesce(ep.name, '') AS endpoint_name,\n" +
		"       coalesce(ep.resource_type, '') AS endpoint_resource_type,\n" +
		"       coalesce(ep.account_id, '') AS endpoint_account_id,\n" +
		"       coalesce(ep.cidr, '') AS endpoint_cidr,\n" +
		"       coalesce(ep.address_family, '') AS endpoint_addr_fam,\n" +
		"       coalesce(ep.prefix_list_id, '') AS endpoint_prefix_list_id\n" +
		"ORDER BY rule_uid ASC\n" +
		"LIMIT $limit"
	return cypher, params
}

func redactRuleEndpointRow(row map[string]any) map[string]any {
	labels := stringSliceVal(row, "endpoint_labels")
	switch {
	case hasGraphLabel(labels, "CidrBlock"):
		rawCIDR := StringVal(row, "endpoint_cidr")
		exposureClass := querycontract.ClassifyCIDR(rawCIDR)
		out := map[string]any{
			"kind":           "cidr_block",
			"exposure_class": exposureClass,
			"is_public":      querycontract.IsPublicCIDR(rawCIDR),
		}
		if redacted := querycontract.RedactCIDR(rawCIDR); redacted != "" {
			out["cidr"] = redacted
		}
		if af := StringVal(row, "endpoint_addr_fam"); af != "" {
			out["address_family"] = af
		}
		return out
	case hasGraphLabel(labels, "PrefixList"):
		out := map[string]any{"kind": "prefix_list"}
		if pl := StringVal(row, "endpoint_prefix_list_id"); pl != "" {
			out["prefix_list_id"] = pl
		}
		return out
	default:
		out := map[string]any{"kind": "cloud_resource"}
		if uid := StringVal(row, "endpoint_uid"); uid != "" {
			out["uid"] = uid
		}
		if name := StringVal(row, "endpoint_name"); name != "" {
			out["name"] = name
		}
		if rt := StringVal(row, "endpoint_resource_type"); rt != "" {
			out["resource_type"] = rt
		}
		if acct := StringVal(row, "endpoint_account_id"); acct != "" {
			out["account_id"] = acct
		}
		return out
	}
}

func decodeCloudResourceRelEdge(
	anchor CloudResourceRelationshipNode,
	row map[string]any,
	ruleEndpoints map[string][]map[string]any,
) CloudResourceRelationshipEdge {
	direction := StringVal(row, "direction")
	relType := StringVal(row, "relationship_type")
	peer := decodeCloudResourceRelPeer(row, ruleEndpoints)
	edgeAttrs := extractAllowlistedRelEdgeAttrs(row)

	source, target := anchor, peer
	if direction == cloudResourceRelDirectionInbound {
		source, target = peer, anchor
	}
	return CloudResourceRelationshipEdge{
		Direction:        direction,
		RelationshipType: relType,
		Source:           source,
		Target:           target,
		Attributes:       edgeAttrs,
	}
}

func decodeCloudResourceRelPeer(row map[string]any, ruleEndpoints map[string][]map[string]any) CloudResourceRelationshipNode {
	labels := stringSliceVal(row, "peer_labels")
	primaryLabel := ""
	if len(labels) > 0 {
		primaryLabel = labels[0]
	}
	node := CloudResourceRelationshipNode{
		UID:          StringVal(row, "peer_uid"),
		Name:         StringVal(row, "peer_name"),
		ResourceType: StringVal(row, "peer_resource_type"),
		AccountID:    StringVal(row, "peer_account_id"),
		Region:       StringVal(row, "peer_region"),
		ARN:          StringVal(row, "peer_arn"),
		Label:        primaryLabel,
	}
	if node.ResourceType == "" && primaryLabel != "" {
		node.ResourceType = primaryLabel
	}

	attrs := map[string]any{}
	switch {
	case hasGraphLabel(labels, "CidrBlock"):
		rawCIDR := StringVal(row, "peer_cidr")
		exposureClass := querycontract.ClassifyCIDR(rawCIDR)
		attrs["exposure_class"] = exposureClass
		attrs["is_public"] = querycontract.IsPublicCIDR(rawCIDR)
		if redacted := querycontract.RedactCIDR(rawCIDR); redacted != "" {
			attrs["cidr"] = redacted
			node.Name = redacted
		} else {
			node.UID = ""
			node.Name = exposureClass
		}
		if af := StringVal(row, "peer_address_family"); af != "" {
			attrs["address_family"] = af
		}
	case hasGraphLabel(labels, "PrefixList"):
		if pl := StringVal(row, "peer_prefix_list_id"); pl != "" {
			attrs["prefix_list_id"] = pl
		}
	case hasGraphLabel(labels, "SecurityGroupRule"):
		setNonEmptyAttr(attrs, "direction", StringVal(row, "rule_direction"))
		setNonEmptyAttr(attrs, "ip_protocol", StringVal(row, "rule_ip_protocol"))
		setPresentAttr(attrs, "from_port", row["rule_from_port"])
		setPresentAttr(attrs, "to_port", row["rule_to_port"])
		setNonEmptyAttr(attrs, "source_kind", StringVal(row, "rule_source_kind"))
		setPresentAttr(attrs, "is_internet", row["rule_is_internet"])
		if eps := ruleEndpoints[node.UID]; len(eps) > 0 {
			attrs["endpoints"] = eps
		}
	case hasGraphLabel(labels, "IAMWildcardScope"):
		setNonEmptyAttr(attrs, "scope_kind", StringVal(row, "wildcard_scope_kind"))
		setNonEmptyAttr(attrs, "service", StringVal(row, "wildcard_service"))
		setNonEmptyAttr(attrs, "resource_pattern", StringVal(row, "wildcard_resource_pattern"))
	}
	if len(attrs) > 0 {
		node.Attributes = attrs
	}
	return node
}

func extractAllowlistedRelEdgeAttrs(row map[string]any) map[string]any {
	attrs := map[string]any{}
	setNonEmptySliceAttr(attrs, "actions", row["actions"])
	setPresentAttr(attrs, "action_count", row["action_count"])
	setNonEmptyAttr(attrs, "evaluation_scope", StringVal(row, "evaluation_scope"))
	setNonEmptySliceAttr(attrs, "grant_sources", row["grant_sources"])
	setNonEmptyAttr(attrs, "wildcard_tier", StringVal(row, "wildcard_tier"))
	setPresentAttr(attrs, "conditioned", row["conditioned"])
	setNonEmptySliceAttr(attrs, "condition_keys", row["condition_keys"])
	setNonEmptyAttr(attrs, "principal_kind", StringVal(row, "principal_kind"))
	setNonEmptySliceAttr(attrs, "primitives", row["primitives"])
	setPresentAttr(attrs, "primitive_count", row["primitive_count"])
	setNonEmptySliceAttr(attrs, "protocols", row["protocols"])
	setNonEmptySliceAttr(attrs, "port_ranges", row["port_ranges"])
	setNonEmptyAttr(attrs, "reachability_scope", StringVal(row, "reachability_scope"))
	setNonEmptyAttr(attrs, "target_auth_posture", StringVal(row, "target_auth_posture"))
	setNonEmptyAttr(attrs, "resolution_mode", StringVal(row, "resolution_mode"))
	setNonEmptyAttr(attrs, "confidence_tier", StringVal(row, "confidence_tier"))
	setNonEmptyAttr(attrs, "evidence_source", StringVal(row, "evidence_source"))
	setNonEmptyAttr(attrs, "relationship_type", StringVal(row, "edge_relationship_type"))
	setNonEmptyAttr(attrs, "rationale", StringVal(row, "rationale"))
	setNonEmptyAttr(attrs, "source_tool", StringVal(row, "source_tool"))
	if len(attrs) == 0 {
		return nil
	}
	return attrs
}

func setNonEmptyAttr(dst map[string]any, key, value string) {
	if value != "" {
		dst[key] = value
	}
}

func setPresentAttr(dst map[string]any, key string, value any) {
	if value != nil {
		dst[key] = value
	}
}

func setNonEmptySliceAttr(dst map[string]any, key string, value any) {
	switch v := value.(type) {
	case []string:
		if len(v) > 0 {
			dst[key] = v
		}
	case []any:
		if len(v) > 0 {
			dst[key] = v
		}
	}
}

func stringSliceVal(row map[string]any, key string) []string {
	switch v := row[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func hasGraphLabel(labels []string, target string) bool {
	for _, label := range labels {
		if label == target {
			return true
		}
	}
	return false
}
