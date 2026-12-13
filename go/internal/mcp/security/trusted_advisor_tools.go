// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

const (
	// ToolCountTrustedAdvisorChecks summarizes AWS Trusted Advisor checks.
	ToolCountTrustedAdvisorChecks = "count_trusted_advisor_checks"
	// ToolListTrustedAdvisorChecks lists bounded AWS Trusted Advisor checks.
	ToolListTrustedAdvisorChecks = "list_trusted_advisor_checks"
	// ToolListTrustedAdvisorResources lists bounded flagged Trusted Advisor resources.
	ToolListTrustedAdvisorResources = "list_trusted_advisor_resources"
)

func trustedAdvisorTools() []toolcontract.ToolDefinition {
	checkProps := func() map[string]any {
		return map[string]any{
			"account_id": map[string]any{
				"type":        "string",
				"description": "Optional AWS account ID filter.",
			},
			"check_id": map[string]any{
				"type":        "string",
				"description": "Optional Trusted Advisor check ID filter.",
			},
			"status": map[string]any{
				"type":        "string",
				"enum":        []string{"ERROR", "WARNING", "OK"},
				"description": "Optional check status filter (ERROR, WARNING, OK).",
			},
			"source": map[string]any{
				"type":        "string",
				"enum":        []string{"ta_check", "security_hub", "rds", "well_architected", "compute_optimizer", "cost_optimization_hub", "other"},
				"description": "Optional recommendation source filter.",
			},
			"aws_service": map[string]any{
				"type":        "string",
				"description": "Optional AWS service filter.",
			},
			"category": map[string]any{
				"type":        "string",
				"description": "Optional Trusted Advisor category filter.",
			},
		}
	}

	summaryProps := checkProps()
	summaryProps["group_by"] = map[string]any{
		"type":        "string",
		"enum":        []string{"status", "source", "account_id", "aws_service", "category"},
		"description": "Optional grouping dimension (status, source, account_id, aws_service, category).",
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

	listCheckProps := checkProps()
	listCheckProps["limit"] = map[string]any{
		"type":        "integer",
		"default":     25,
		"minimum":     1,
		"maximum":     100,
		"description": "Maximum checks returned per page (1..100, default 25).",
	}
	listCheckProps["offset"] = map[string]any{
		"type":        "integer",
		"default":     0,
		"minimum":     0,
		"description": "Zero-based pagination offset.",
	}

	return []toolcontract.ToolDefinition{
		{
			Name: ToolCountTrustedAdvisorChecks,
			Description: "Summarize AWS Trusted Advisor checks and affected resource totals via GET /api/v0/security/trusted-advisor/checks/summary. " +
				"Supports account_id, check_id, status, source, aws_service, category, and group_by (status|source|account_id|aws_service|category). " +
				"Prefer this rollup before paging list_trusted_advisor_checks or list_trusted_advisor_resources.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           summaryProps,
				"required":             []string{},
			},
		},
		{
			Name: ToolListTrustedAdvisorChecks,
			Description: "List bounded AWS Trusted Advisor checks via GET /api/v0/security/trusted-advisor/checks in deterministic order. " +
				"Supports account_id, check_id, status, source, aws_service, category, limit (1..100, default 25), and offset pagination.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           listCheckProps,
				"required":             []string{},
			},
		},
		{
			Name: ToolListTrustedAdvisorResources,
			Description: "List bounded AWS Trusted Advisor flagged resources via GET /api/v0/security/trusted-advisor/resources in deterministic order. " +
				"Supports account_id, check_id, status, target_resource_id, resource_arn, include_excluded (default false), limit (1..100, default 25), and offset pagination.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"account_id": map[string]any{
						"type":        "string",
						"description": "Optional AWS account ID filter.",
					},
					"check_id": map[string]any{
						"type":        "string",
						"description": "Optional Trusted Advisor check ID filter.",
					},
					"status": map[string]any{
						"type":        "string",
						"enum":        []string{"ERROR", "WARNING", "OK"},
						"description": "Optional flagged resource status filter (ERROR, WARNING, OK).",
					},
					"target_resource_id": map[string]any{
						"type":        "string",
						"description": "Optional target AWS resource ID filter.",
					},
					"resource_arn": map[string]any{
						"type":        "string",
						"description": "Optional target AWS resource ARN filter.",
					},
					"include_excluded": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "When true, include resources marked excluded in Trusted Advisor.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     25,
						"minimum":     1,
						"maximum":     100,
						"description": "Maximum resources returned per page (1..100, default 25).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"default":     0,
						"minimum":     0,
						"description": "Zero-based pagination offset.",
					},
				},
				"required": []string{},
			},
		},
	}
}
