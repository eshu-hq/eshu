// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ToolListSecurityGroupRules lists structured security-group rules.
const ToolListSecurityGroupRules = "list_security_group_rules"

func sgRulesTools() []toolcontract.ToolDefinition {
	props := map[string]any{
		"account_id":          map[string]any{"type": "string", "description": "Optional AWS account ID filter."},
		"region":              map[string]any{"type": "string", "description": "Optional AWS region filter."},
		"vpc_id":              map[string]any{"type": "string", "description": "Optional VPC ID filter (resolved via the security-group-in-VPC edge)."},
		"security_group_id":   map[string]any{"type": "string", "description": "Optional security group ID (sg-*) or UID filter."},
		"security_group_name": map[string]any{"type": "string", "description": "Optional security group name filter."},
		"direction":           map[string]any{"type": "string", "enum": []string{"ingress", "egress"}, "description": "Optional rule direction filter."},
		"protocol":            map[string]any{"type": "string", "description": "Optional IP protocol filter (for example tcp, udp, -1)."},
		"port":                map[string]any{"type": "integer", "minimum": 0, "maximum": 65535, "description": "Optional port matched against the rule from_port..to_port range or all-ports rules."},
		"peer_kind":           map[string]any{"type": "string", "enum": []string{"cidr", "security_group", "prefix_list"}, "description": "Optional peer kind filter."},
		"public_only":         map[string]any{"type": "boolean", "description": "When true, return only publicly exposed CIDR rules."},
		"is_public":           map[string]any{"type": "boolean", "description": "Optional public-exposure filter."},
		"exposure_class":      map[string]any{"type": "string", "enum": []string{"public_any", "public_specific", "rfc1918", "link_local", "private_other", "unknown"}, "description": "Optional CIDR exposure class filter."},
		"cidr_scope":          map[string]any{"type": "string", "enum": []string{"public_any", "public_specific", "rfc1918", "link_local", "private_other", "unknown"}, "description": "Alias for exposure_class."},
		"limit":               map[string]any{"type": "integer", "default": 50, "minimum": 1, "maximum": 200, "description": "Maximum rules returned per page (1..200, default 50)."},
		"offset":              map[string]any{"type": "integer", "default": 0, "minimum": 0, "description": "Zero-based pagination offset."},
		"cursor":              map[string]any{"type": "string", "description": "Optional pagination cursor (next offset) returned by a prior page."},
	}
	return []toolcontract.ToolDefinition{
		{
			Name: ToolListSecurityGroupRules,
			Description: "List structured AWS security-group ingress/egress rules with public-exposure classification via GET /api/v0/cloud/security-groups/rules. " +
				"Supports account_id, region, vpc_id, security_group_id, security_group_name, direction, protocol, port-range, peer_kind, public_only/is_public and exposure_class filters with bounded deterministic pagination (limit default 50, max 200). " +
				"Private CIDRs are redacted; only public CIDRs are returned raw alongside cidr_scope/exposure_class and is_public.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           props,
				"required":             []string{},
			},
		},
	}
}
