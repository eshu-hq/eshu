// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

const (
	// ToolCountComputePosture is the fleet compute vulnerability posture rollup MCP tool.
	ToolCountComputePosture = "count_compute_posture"
	// ToolListComputePosture is the per-resource fleet compute vulnerability posture MCP tool.
	ToolListComputePosture = "list_compute_posture"
)

func computePostureTools() []toolcontract.ToolDefinition {
	sharedProps := func() map[string]any {
		return map[string]any{
			"account_id": map[string]any{
				"type":        "string",
				"description": "Optional cloud account ID filter.",
			},
			"env": map[string]any{
				"type":        "string",
				"enum":        []string{"PROD", "NON-PROD", "UNKNOWN"},
				"description": "Optional account environment classification filter (PROD, NON-PROD, UNKNOWN).",
			},
			"region": map[string]any{
				"type":        "string",
				"description": "Optional cloud region filter.",
			},
			"resource_type": map[string]any{
				"type":        "string",
				"description": "Optional compute resource type filter (for example, AWS_EC2_INSTANCE, AWS_ECR_CONTAINER_IMAGE).",
			},
			"platform": map[string]any{
				"type":        "string",
				"description": "Optional OS platform filter.",
			},
			"eol_only": map[string]any{
				"type":        "boolean",
				"description": "When true, restrict to end-of-life OS resources.",
			},
			"exposure_tier": map[string]any{
				"type":        "string",
				"description": "Optional internet exposure tier filter.",
			},
			"has_public_exploit": map[string]any{
				"type":        "boolean",
				"description": "When set, filter by whether resources have findings with public exploits.",
			},
			"fix_available": map[string]any{
				"type":        "boolean",
				"description": "When set, filter by whether resources have available patches/fixes.",
			},
			"image_digest": map[string]any{
				"type":        "string",
				"description": "Optional OCI image sha256 digest filter.",
			},
			"scan_status": map[string]any{
				"type":        "string",
				"enum":        []string{"ACTIVE", "INACTIVE", "UNSUPPORTED", "SUSPENDED", "TRUNCATED", "UNKNOWN"},
				"description": "Optional scanner coverage status filter.",
			},
		}
	}

	summaryProps := sharedProps()
	summaryProps["group_by"] = map[string]any{
		"type":        "string",
		"enum":        []string{"platform", "account_id", "env", "resource_type", "exposure_tier", "eol_status"},
		"description": "Optional rollup grouping dimension (platform, account_id, env, resource_type, exposure_tier, eol_status).",
	}
	summaryProps["limit"] = map[string]any{
		"type":        "integer",
		"default":     50,
		"minimum":     1,
		"maximum":     200,
		"description": "Maximum grouped buckets returned (1..200, default 50).",
	}
	summaryProps["offset"] = map[string]any{
		"type":        "integer",
		"default":     0,
		"minimum":     0,
		"maximum":     100000,
		"description": "Zero-based pagination offset for grouped rollup buckets.",
	}

	listProps := sharedProps()
	listProps["limit"] = map[string]any{
		"type":        "integer",
		"default":     25,
		"minimum":     1,
		"maximum":     100,
		"description": "Maximum compute posture rows returned per page (1..100, default 25).",
	}
	listProps["offset"] = map[string]any{
		"type":        "integer",
		"default":     0,
		"minimum":     0,
		"description": "Zero-based pagination offset.",
	}

	return []toolcontract.ToolDefinition{
		{
			Name: ToolCountComputePosture,
			Description: "Summarize fleet compute vulnerability posture, OS EOL counts, and patchability breakdowns via GET /api/v0/security/compute-posture/summary. " +
				"Supports account_id, env, region, resource_type, platform, eol_only, exposure_tier, has_public_exploit, fix_available, image_digest, scan_status, and group_by (platform|account_id|env|resource_type|exposure_tier|eol_status). " +
				"Prefer this rollup before paging list_compute_posture.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           summaryProps,
				"required":             []string{},
			},
		},
		{
			Name: ToolListComputePosture,
			Description: "List bounded per-resource fleet compute vulnerability posture rows via GET /api/v0/security/compute-posture. " +
				"Supports account_id, env, region, resource_type, platform, eol_only, exposure_tier, has_public_exploit, fix_available, image_digest, scan_status, limit (1..100, default 25), and offset pagination, enriched with account environment/alias and optional ECR runtime exposure.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           listProps,
				"required":             []string{},
			},
		},
	}
}
