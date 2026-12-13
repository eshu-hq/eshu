// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

func entityWorkloadContextTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "resolve_entity",
			Description: "Resolve an exact case-sensitive entity name (or exact/prefix cloud_resource identifier such as name, resource_id, ARN, or UID). Omitting type (and repo_id) runs a global search across every kind (repository, workload, package, cloud_resource, and content entity) and returns one ranked list where each match carries its kind, canonical id, and next selector; names under 3 characters are refused. A supplied type narrows the global lookup to that index (workload and cloud_resource use their authoritative graph paths). Use resolve_entity to turn a known name, ARN, or ID into a canonical handle; use find_infra_resources for broader free-text or filtered cloud/IaC inventory searches. Repository, directory, and file types require repo_id. Canonical content-entity IDs keep their dedicated exact path.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based match offset for paging; use next_offset from a truncated reply. Resolve reads at most 200 ranked matches, so offsets stop at 199",
						"default":     0,
						"minimum":     0,
						"maximum":     199,
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Exact case-sensitive entity name or canonical content-entity ID; the route sends it as name",
					},
					"name": map[string]any{
						"type":        "string",
						"description": "Deprecated override for query; query must still be supplied — when non-empty, the route sends name instead of query.",
					},
					"type": map[string]any{
						"type":        "string",
						"description": "Single entity type (for example function, class, workload, or cloud_resource). Optional: omit it (with no repo_id) to search every kind; workload and cloud_resource use their authoritative graph paths.",
					},
					"types": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Deprecated compatibility alias; only the first value is used when type is absent",
					},
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Optional repository selector to scope the search: canonical ID, name, repo slug, or indexed path",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of results",
						"default":     10,
						"minimum":     1,
						"maximum":     100,
					},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "get_entity_context",
			Description: "Get context for a canonical entity ID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entity_id": map[string]any{
						"type":        "string",
						"description": "Canonical entity identifier",
					},
				},
				"required": []string{"entity_id"},
			},
		},
		{
			Name:        "get_workload_context",
			Description: "Get logical or environment-specific context for a canonical workload identifier.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workload_id": map[string]any{
						"type":        "string",
						"description": "Canonical workload identifier",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional environment context",
					},
					"evidence_detail": map[string]any{
						"type":        "string",
						"enum":        []string{"full", "handles"},
						"description": "Row detail for deployment evidence artifacts and API surface endpoints. handles (the default for this tool) returns identity rows only (id, relationship_type, resolved_id for artifacts; id, path, methods for endpoints), drops the evidence_index and the content-derived evidence lists (deployment_artifacts, delivery_paths, topology_story and similar), keeps every count, and names each reduced family with its total in truth.omissions; repeat the call with full for the rows. full returns every row in full and can exceed the response budget on a populated service.",
					},
				},
				"required": []string{"workload_id"},
			},
		},
		{
			Name:        "get_workload_story",
			Description: "Get a structured story for a workload.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workload_id": map[string]any{
						"type":        "string",
						"description": "Canonical workload identifier",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional environment context",
					},
				},
				"required": []string{"workload_id"},
			},
		},
	}
}
