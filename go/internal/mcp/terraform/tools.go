// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformtools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

const (
	// ProvidersToolName is the MCP tool name for GET /api/v0/terraform/providers.
	ProvidersToolName = "list_terraform_providers"
	// ModulesToolName is the MCP tool name for GET /api/v0/terraform/modules.
	ModulesToolName = "list_terraform_modules"
)

// Tools returns the Terraform catalog MCP tool definitions in stable order.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		providersTool(),
		modulesTool(),
	}
}

func providersTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        ProvidersToolName,
		Description: "List active-generation Terraform provider declarations across lockfiles, required_providers blocks, provider blocks, and applied Terraform state bindings, with version-skew filtering (version_below, major_below), exclusion reporting for ranges and unresolved constraints, grouped rollups, and keyset cursor pagination.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"provider_source": map[string]any{
					"type":        "string",
					"description": "Optional provider source filter (e.g. hashicorp/aws or registry.terraform.io/hashicorp/aws).",
				},
				"repo_id": map[string]any{
					"type":        "string",
					"description": "Optional repository ID filter.",
				},
				"source_kind": map[string]any{
					"type":        "string",
					"enum":        []string{"lockfile", "required_providers", "provider_block", "applied_state"},
					"description": "Optional declaration source kind filter.",
				},
				"version_below": map[string]any{
					"type":        "string",
					"description": "Optional dotted semver upper bound (e.g. 5, 5.10, or 5.42.0). Mutually exclusive with major_below.",
				},
				"major_below": map[string]any{
					"type":        "integer",
					"description": "Optional major version upper bound (e.g. 5). Mutually exclusive with version_below.",
				},
				"group_by": map[string]any{
					"type":        "string",
					"enum":        []string{"none", "provider_source", "version", "repo"},
					"description": "Optional rollup grouping mode (default none).",
					"default":     "none",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum items to return (default 50, max 200).",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque keyset pagination cursor from a prior next_cursor response.",
				},
			},
		},
	}
}

func modulesTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        ModulesToolName,
		Description: "List active-generation Terraform and Terragrunt module declarations with normalized source classification (registry, git, local), semver comparison (version_below), consumer counts, active USES_MODULE internal repository resolution, grouped rollups, and keyset cursor pagination.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"source": map[string]any{
					"type":        "string",
					"description": "Optional module source filter (normalized or raw, e.g. terraform-aws-modules/vpc/aws).",
				},
				"source_kind": map[string]any{
					"type":        "string",
					"enum":        []string{"registry", "git", "local"},
					"description": "Optional module source kind filter.",
				},
				"version_below": map[string]any{
					"type":        "string",
					"description": "Optional dotted semver upper bound (e.g. 5, 5.10, or 5.5.0).",
				},
				"repo_id": map[string]any{
					"type":        "string",
					"description": "Optional consumer repository ID filter.",
				},
				"group_by": map[string]any{
					"type":        "string",
					"enum":        []string{"none", "source", "source_version", "repo"},
					"description": "Optional rollup grouping mode (default none).",
					"default":     "none",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum items to return (default 50, max 200).",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque keyset pagination cursor from a prior next_cursor response.",
				},
			},
		},
	}
}
