// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrainventorytools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// IaCResourceTools returns the bounded Terraform/IaC resource browse MCP tool
// backed by GET /api/v0/iac/resources.
func IaCResourceTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_iac_resources",
			Description: "List current active-generation Terraform/IaC resources, modules (including source and version), data sources, state resources (state-resource), and backends (backend) via GET /api/v0/iac/resources. Supports full-inventory q search, kind/type/provider/module/repository filters, optional include_facets totals, and (after_name, after_id) keyset pagination.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{
						"type":        "string",
						"description": "IaC node kind to list: resource (default), module, data-source, state-resource, or backend.",
						"enum":        []string{"resource", "module", "data-source", "state-resource", "backend"},
						"default":     "resource",
					},
					"q": map[string]any{
						"type":        "string",
						"description": "Case-insensitive full-inventory search across name, source path, type, provider, module, repository id, and kind.",
					},
					"type": map[string]any{
						"type":        "string",
						"description": "Filter by Terraform resource type (for example aws_s3_bucket) or data source type.",
					},
					"provider": map[string]any{
						"type":        "string",
						"description": "Filter by provider name (for example aws).",
					},
					"module": map[string]any{
						"type":        "string",
						"description": "Filter by module name.",
					},
					"repository": map[string]any{
						"type":        "string",
						"description": "Filter by canonical repository id.",
					},
					"include_facets": map[string]any{
						"type":        "boolean",
						"description": "When true, include caller-authorized totals and bounded kind, type, provider, module, and repository facets.",
						"default":     false,
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum resources to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
					"after_name": map[string]any{
						"type":        "string",
						"description": "Keyset continuation cursor: name from the previous page's next_cursor.",
					},
					"after_id": map[string]any{
						"type":        "string",
						"description": "Keyset continuation cursor: id from the previous page's next_cursor.",
					},
				},
				"required": []string{},
			},
		},
	}
}
