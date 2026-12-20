// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ToolName is the MCP tool exposed by this package.
const ToolName = "list_toxic_exposure_combinations"

// Tools returns the security posture MCP tool definitions in canonical order.
func Tools() []toolcontract.ToolDefinition {
	tools := []toolcontract.ToolDefinition{
		{
			Name: ToolName,
			Description: "List pre-materialized toxic exposure combination findings across EC2 hosts via GET /api/v0/security/toxic-combinations. " +
				"Supports account, environment, min_factors (1..20), severity (critical|high|medium|low), limit (1..100, default 25), and offset pagination. " +
				"Returns ranked findings with active factor breakdowns, host identity, and truth.omissions for absent optional collectors (ssm, code_or_iac, wafv2_or_cloudflare).",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"account": map[string]any{
						"type":        "string",
						"description": "Optional AWS account ID filter.",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional deployment environment filter.",
					},
					"min_factors": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     20,
						"description": "Optional minimum active factor count threshold (1..20).",
					},
					"severity": map[string]any{
						"type":        "string",
						"enum":        []string{"critical", "high", "medium", "low"},
						"description": "Optional severity filter (critical, high, medium, low).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     25,
						"minimum":     1,
						"maximum":     100,
						"description": "Maximum findings returned per page (1..100, default 25).",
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
	tools = append(tools, computePostureTools()...)
	tools = append(tools, remediationProgressTools()...)
	tools = append(tools, trustedAdvisorTools()...)
	tools = append(tools, sgRulesTools()...)
	return tools
}
