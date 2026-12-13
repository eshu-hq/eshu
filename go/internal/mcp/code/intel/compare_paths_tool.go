// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeinteltools

import (
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

func compareCodePathsTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "compare_code_paths",
		Description: "Compare up to K distinct simple call paths between two functions in one repository, shortest first with weakest-edge confidence per path. Bounded breadth-first traversal over one-hop graph reads (depth at most 6, default 4; paths at most 20, default 5). Single-repo v1: repo_id is required and cross_repo is refused. Scoped tokens receive only paths whose every hop is in a granted repository; an ungranted repository selector is rejected.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"offset": map[string]any{
					"type":        "integer",
					"description": "Zero-based path offset for paging; use next_offset from a truncated reply",
					"default":     0,
					"minimum":     0,
					"maximum":     1000,
				},
				"start": map[string]any{
					"type":        "string",
					"description": "Optional starting function name; use start_entity_id for an exact code graph entity selector",
				},
				"end": map[string]any{
					"type":        "string",
					"description": "Optional ending function name; use end_entity_id for an exact code graph entity selector",
				},
				"repo_id": map[string]any{
					"type":        "string",
					"description": "Required canonical repository identifier scoping both entities",
				},
				"start_entity_id": map[string]any{
					"type":        "string",
					"description": "Optional exact starting code entity ID; avoids ambiguous name resolution when provided",
				},
				"end_entity_id": map[string]any{
					"type":        "string",
					"description": "Optional exact ending code entity ID; avoids ambiguous name resolution when provided",
				},
				"max_depth": map[string]any{
					"type":        "integer",
					"description": "Maximum path depth (1-6, default 4)",
					"default":     4,
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum distinct simple paths (1-20, default 5); standard pagination alias for max_paths",
					"default":     5,
					"minimum":     1,
					"maximum":     20,
				},
				"max_paths": map[string]any{
					"type":        "integer",
					"description": "Maximum distinct simple paths (1-20, default 5)",
					"default":     5,
					"minimum":     1,
					"maximum":     20,
				},
			},
			"required": []string{"repo_id"},
		},
	}
}
