// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

func detectChangesTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolDetectChanges,
		Description: "Compute 1-call git-diff blast radius: changed files, enclosing symbols, bounded upstream callers, affected tests, and risk level.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"base_ref": map[string]any{
					"type":        "string",
					"default":     "HEAD",
					"description": "Git reference to diff against (default HEAD)",
				},
				"staged": map[string]any{
					"type":        "boolean",
					"default":     false,
					"description": "Inspect staged changes instead of unstaged working tree changes",
				},
				"include_untracked": map[string]any{
					"type":        "boolean",
					"default":     false,
					"description": "Include untracked files in changed file analysis",
				},
				"max_depth": map[string]any{
					"type":        "integer",
					"default":     3,
					"minimum":     1,
					"maximum":     6,
					"description": "Maximum upstream caller traversal depth (1-6)",
				},
				"max_callers_per_symbol": map[string]any{
					"type":        "integer",
					"default":     15,
					"minimum":     1,
					"maximum":     100,
					"description": "Maximum upstream callers returned per changed symbol",
				},
				"limit": map[string]any{
					"type":        "integer",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
					"description": "Maximum changed symbols to return",
				},
				"offset": map[string]any{
					"type":        "integer",
					"default":     0,
					"minimum":     0,
					"maximum":     10000,
					"description": "Zero-based result offset for paging",
				},
				"fields": fieldsProperty(),
			},
		},
	}
}

func getRepoMapTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolGetRepoMap,
		Description: "Return a compact codebase map of top hub symbols and module clusters budgeted under 6,000 bytes.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"max_hubs": map[string]any{
					"type":        "integer",
					"default":     20,
					"minimum":     1,
					"maximum":     100,
					"description": "Maximum top fan-in hub symbols to include",
				},
				"max_clusters": map[string]any{
					"type":        "integer",
					"default":     15,
					"minimum":     1,
					"maximum":     100,
					"description": "Maximum directory/module clusters to include",
				},
				"max_bytes": map[string]any{
					"type":        "integer",
					"default":     6000,
					"minimum":     512,
					"maximum":     6000,
					"description": "Target maximum serialized byte size (ceiling 6000)",
				},
				"fields": fieldsProperty(),
			},
		},
	}
}

func getCallersTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolGetCallers,
		Description: "Find bounded transitive upstream callers of a symbol in the local code graph.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"symbol": map[string]any{
					"type":        "string",
					"description": "Target symbol name; use entity_id for exact disambiguation",
				},
				"entity_id": map[string]any{
					"type":        "string",
					"description": "Exact symbol UID in the local code graph",
				},
				"max_depth": map[string]any{
					"type":        "integer",
					"default":     3,
					"minimum":     1,
					"maximum":     10,
					"description": "Maximum upstream call depth (1-10)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"default":     25,
					"minimum":     1,
					"maximum":     200,
					"description": "Maximum caller entries to return",
				},
				"offset": map[string]any{
					"type":        "integer",
					"default":     0,
					"minimum":     0,
					"maximum":     10000,
					"description": "Zero-based result offset for paging",
				},
				"fields": fieldsProperty(),
			},
		},
	}
}

func getCalleesTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolGetCallees,
		Description: "Find bounded transitive downstream callees of a symbol in the local code graph.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"symbol": map[string]any{
					"type":        "string",
					"description": "Source symbol name; use entity_id for exact disambiguation",
				},
				"entity_id": map[string]any{
					"type":        "string",
					"description": "Exact symbol UID in the local code graph",
				},
				"max_depth": map[string]any{
					"type":        "integer",
					"default":     3,
					"minimum":     1,
					"maximum":     10,
					"description": "Maximum downstream call depth (1-10)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"default":     25,
					"minimum":     1,
					"maximum":     200,
					"description": "Maximum callee entries to return",
				},
				"offset": map[string]any{
					"type":        "integer",
					"default":     0,
					"minimum":     0,
					"maximum":     10000,
					"description": "Zero-based result offset for paging",
				},
				"fields": fieldsProperty(),
			},
		},
	}
}

func findToolDefinition() ToolDefinition {
	return ToolDefinition{
		Name:        ToolFindTool,
		Description: "Discover available local code-graph tools and their input schemas by keyword.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Optional substring filter matching tool names or descriptions",
				},
				"limit": map[string]any{
					"type":        "integer",
					"default":     20,
					"minimum":     1,
					"maximum":     50,
					"description": "Maximum matching tools to return",
				},
			},
		},
	}
}

func callToolDefinition() ToolDefinition {
	return ToolDefinition{
		Name:        ToolCallTool,
		Description: "Invoke any local code-graph tool by exact name with a structured arguments object.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"name"},
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "Exact name of the local code-graph tool to invoke",
				},
				"arguments": map[string]any{
					"type":        "object",
					"description": "Arguments object forwarded to the target tool",
				},
			},
		},
	}
}
