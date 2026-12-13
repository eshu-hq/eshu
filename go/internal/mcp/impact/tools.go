// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impacttools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// HostTools returns the host blast-radius MCP tool definition registered at the
// tail of ReadOnlyTools so earlier registration positions stay stable.
func HostTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name: "investigate_host_blast_radius",
			Description: "Investigate a bounded seven-domain security blast radius for an EC2 host via POST /api/v0/impact/host-blast-radius. " +
				"Provide at least one selector (uid, arn, instance_id, or hostname). Covers ingress_edge, host_posture_and_cves (IMDS, SSM, EOL, CVEs, toxic findings), " +
				"iam_blast_radius, vpc_lateral_reachability, code_and_iac_ownership (authoritative separated from heuristic_tag_candidates), forensic_log_locations, and active_security_findings.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"uid": map[string]any{
						"type":        "string",
						"description": "Canonical CloudResource host UID (highest selector priority).",
					},
					"arn": map[string]any{
						"type":        "string",
						"description": "AWS EC2 host ARN.",
					},
					"instance_id": map[string]any{
						"type":        "string",
						"description": "EC2 instance ID (CloudResource.resource_id).",
					},
					"hostname": map[string]any{
						"type":        "string",
						"description": "Host display name (CloudResource.name).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     25,
						"minimum":     1,
						"maximum":     50,
						"description": "Bounded item limit per triage section (1..50, default 25).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Section offset for continuation: every triage section skips this many rows (0..200). Pass pagination.next_args.offset from the previous page.",
						"default":     0,
						"minimum":     0,
						"maximum":     200,
					},
				},
				"required": []string{},
			},
		},
	}
}
