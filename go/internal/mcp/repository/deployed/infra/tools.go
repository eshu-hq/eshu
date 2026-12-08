// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ToolName is the MCP tool exposed by this package.
const ToolName = "trace_repo_to_infrastructure"

// Tools returns the trace_repo_to_infrastructure MCP tool definition.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name: ToolName,
			Description: "Trace live deployed CloudResource, TerraformStateResource, and DNSRecord infrastructure owned by, provisioned by, built from, or consumed by a repository via GET /api/v0/repositories/{repo_id}/deployed-infrastructure. " +
				"Covers IaC ownership (MATCHES_STATE, TRACKS_STATE, APPLIED_AS, owning_repo_id), runtime container image provenance (BUILT_FROM, RUNS_IMAGE, AWS_lambda_function_uses_image, USES), workload instance usage (DEFINES, INSTANCE_OF, USES), and DNS hops (ROUTES_TO, IN_ZONE, owning_repo_id). " +
				"Supports provider, account_id, region, resource_type, environment, include_dns (default true), limit (1..200, default 50), and keyset cursor pagination.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Repository selector: canonical ID, name, repo slug, or indexed path.",
					},
					"provider": map[string]any{
						"type":        "string",
						"description": "Optional cloud provider filter (for example aws, gcp, azure).",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "Optional cloud account identifier filter.",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Optional cloud region filter.",
					},
					"resource_type": map[string]any{
						"type":        "string",
						"description": "Optional resource or DNS record type filter (for example aws_lb, A).",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional deployment environment filter.",
					},
					"include_dns": map[string]any{
						"type":        "boolean",
						"default":     true,
						"description": "Whether to include linked DNSRecord nodes via ROUTES_TO, IN_ZONE, or owning_repo_id. Defaults to true.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
						"description": "Maximum number of deployed-infrastructure items returned per page.",
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Opaque keyset pagination cursor returned by next_cursor.",
					},
				},
				"required": []string{"repo_id"},
			},
		},
	}
}
