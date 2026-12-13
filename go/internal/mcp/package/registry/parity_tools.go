// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packageregistrytools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// ParityTools returns the MCP tool definitions providing 1:1 parity for the
// package dependency chain, package dependency graph, and repository manifest
// dependency HTTP routes.
func ParityTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_package_dependency_chains",
			Description: "List consumer-repository to package to inferred publisher-repository dependency chains anchored by repository_id with keyset pagination. Consumption legs are canonical correlations; publisher legs are provenance-only and explicitly flagged.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repository_id": map[string]any{
						"type":        "string",
						"description": "Canonical repository ID or human repository selector (name, slug, path, or remote URL). Required.",
					},
					"after_correlation_id": map[string]any{
						"type":        "string",
						"description": "Correlation ID from next_cursor when continuing a truncated page.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum dependency chains to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
				},
				"required": []string{"repository_id"},
			},
		},
		{
			Name:        "list_dependencies",
			Description: "List package-native dependency edges from the authoritative graph in either forward ('what does package X depend on') or reverse ('who depends on package X') direction with deterministic keyset pagination. package is required for direction=reverse.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"direction": map[string]any{
						"type":        "string",
						"description": "Traversal direction: forward (default) lists dependencies of a package; reverse lists dependents of a package (requires package).",
						"enum":        []string{"forward", "reverse"},
						"default":     "forward",
					},
					"package": map[string]any{
						"type":        "string",
						"description": "Normalized package name anchor. Required when direction=reverse.",
					},
					"ecosystem": map[string]any{
						"type":        "string",
						"description": "Optional package ecosystem filter such as npm, pypi, maven, cargo, or golang.",
					},
					"after_name": map[string]any{
						"type":        "string",
						"description": "Cursor name from next_cursor; must be paired with after_edge.",
					},
					"after_edge": map[string]any{
						"type":        "string",
						"description": "Cursor edge ID from next_cursor; must be paired with after_name.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum dependency edges to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
				},
			},
		},
		{
			Name:        "list_repository_manifest_dependencies",
			Description: "List declared manifest dependencies for one repository from active-generation git content-entity facts with (observed_at, fact_id) keyset pagination. Ranges are declared, not resolved versions.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repository_id": map[string]any{
						"type":        "string",
						"description": "Canonical repository ID to list declared manifest dependencies for. Required.",
					},
					"include_dev_dependencies": map[string]any{
						"type":        "boolean",
						"description": "Include development-only dependencies in addition to runtime dependencies.",
						"default":     false,
					},
					"after_observed_at": map[string]any{
						"type":        "string",
						"description": "RFC 3339 timestamp from next_cursor; must be paired with after_fact_id.",
					},
					"after_fact_id": map[string]any{
						"type":        "string",
						"description": "Fact ID from next_cursor; must be paired with after_observed_at.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum manifest dependencies to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
				},
				"required": []string{"repository_id"},
			},
		},
	}
}
