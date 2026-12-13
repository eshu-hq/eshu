// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// SSMHostInventoryTools returns the admitted SSM host inventory observation
// readback tool. It mirrors the GET /api/v0/cloud/ssm-host-inventory route:
// a bounded, host-paged, truth-labeled list of committed SSMHostApplication
// and SSMHostPlatform observation nodes with the read-time capture status
// overlay, filterable by instance, account, region, and status. The tool is
// read-only and surfaces observations only: it never synthesizes
// vulnerability, package-correlation, or supply-chain findings from host
// data (#9209 owns correlation).
func SSMHostInventoryTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_ssm_host_inventory",
			Description: "List admitted SSM host inventory observations with capture status and OS EOL classification by bounded instance, account, region, status, platform_name, platform_version, and eol_only filters. Returns committed allowlisted application rows and platform observations per EC2 managed host with a read-time status overlay (successful, partial, stale, unknown) and OS EOL status. Statuses partial/stale/unknown preserve the prior generation's rows; the response never synthesizes vulnerability or supply-chain findings. Unsupported on lightweight local and authoritative runtimes (graph-backed reads).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"instance_id": map[string]any{
						"type":        "string",
						"description": "Exact EC2 managed node instance id filter.",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "Exact AWS account id filter.",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Exact AWS region filter.",
					},
					"status": map[string]any{
						"type":        "string",
						"description": "Read-time capture status filter: successful, partial, stale, or unknown. Applies after host paging, so a filtered page may be short.",
						"enum":        []string{"successful", "partial", "stale", "unknown"},
					},
					"platform_name": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive OS platform name filter (for example, Ubuntu, Amazon Linux, CentOS). Evaluated before host paging over the bounded host scan window.",
					},
					"platform_version": map[string]any{
						"type":        "string",
						"description": "Optional OS platform version exact or prefix filter (for example, 20.04, 2023, 7). Evaluated before host paging over the bounded host scan window.",
					},
					"eol_only": map[string]any{
						"type":        "boolean",
						"description": "When true, return only hosts classified end-of-life. Evaluated before host paging over the bounded host scan window.",
					},
					"limit": map[string]any{
						"type":    "integer",
						"default": 10,
						"minimum": 1,
						"maximum": 100,
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Continuation cursor: non-negative integer host offset from the previous page's next_cursor",
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "count_ssm_host_inventory",
			Description: "Summarize SSM managed host OS and EOL counts with optional group_by (platform_name|platform_version|account_id|region|status|eol_status) via GET /api/v0/cloud/ssm-host-inventory/summary. Supports instance_id, account_id, region, status, platform_name, platform_version, and eol_only filters. Prefer this rollup before paging list_ssm_host_inventory. Unsupported on lightweight local and authoritative runtimes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"instance_id": map[string]any{
						"type":        "string",
						"description": "Exact EC2 managed node instance id filter.",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "Exact AWS account id filter.",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Exact AWS region filter.",
					},
					"status": map[string]any{
						"type":        "string",
						"description": "Read-time capture status filter.",
						"enum":        []string{"successful", "partial", "stale", "unknown"},
					},
					"platform_name": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive OS platform name filter.",
					},
					"platform_version": map[string]any{
						"type":        "string",
						"description": "Optional OS platform version exact or prefix filter.",
					},
					"eol_only": map[string]any{
						"type":        "boolean",
						"description": "When true, restrict counts to end-of-life OS hosts.",
					},
					"group_by": map[string]any{
						"type":        "string",
						"enum":        []string{"platform_name", "platform_version", "account_id", "region", "status", "eol_status"},
						"description": "Optional rollup grouping dimension.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
						"description": "Maximum grouped buckets returned (1..200, default 50).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
						"description": "Zero-based grouped bucket offset for continuation (0..10000, default 0).",
					},
				},
				"required": []string{},
			},
		},
	}
}
