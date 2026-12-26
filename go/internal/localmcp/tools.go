// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"fmt"
	"sort"
	"strings"
)

// Surface controls which tools are advertised in tools/list.
type Surface string

const (
	// SurfaceCoreRouter advertises the high-signal coding-agent tools plus the
	// find_tool/call_tool router (default).
	SurfaceCoreRouter Surface = "core_router"
	// SurfaceRouter advertises only find_tool and call_tool.
	SurfaceRouter Surface = "router"
	// SurfaceFull advertises all local domain tools plus find_tool and call_tool.
	SurfaceFull Surface = "full"
)

// ParseSurface validates and normalizes a surface name. An empty value
// defaults to SurfaceCoreRouter.
func ParseSurface(raw string) (Surface, error) {
	switch Surface(strings.ToLower(strings.TrimSpace(raw))) {
	case "", SurfaceCoreRouter:
		return SurfaceCoreRouter, nil
	case SurfaceRouter:
		return SurfaceRouter, nil
	case SurfaceFull:
		return SurfaceFull, nil
	default:
		return "", fmt.Errorf("unknown local MCP surface %q (want core_router, router, or full)", raw)
	}
}

// Tool name constants for the local MCP surface.
const (
	ToolDetectChanges         = "detect_changes"
	ToolGetRepoMap            = "get_repo_map"
	ToolFindSymbol            = "find_symbol"
	ToolGetCallers            = "get_callers"
	ToolGetCallees            = "get_callees"
	ToolFindFunctionCallChain = "find_function_call_chain"
	ToolFindDeadCode          = "find_dead_code"
	ToolGetIndexStatus        = "get_index_status"
	ToolFindTool              = "find_tool"
	ToolCallTool              = "call_tool"
)

// HostedCompatibleToolNames returns the local tools whose input schemas must
// stay strict compatible subsets of go/internal/apicontract/toolcatalog/tools.generated.json.
func HostedCompatibleToolNames() []string {
	return []string{
		ToolFindSymbol,
		ToolFindDeadCode,
		ToolFindFunctionCallChain,
		ToolGetIndexStatus,
	}
}

// LocalToolDefinitions returns the complete ordered catalog of local MCP tools.
func LocalToolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		detectChangesTool(),
		getRepoMapTool(),
		findSymbolTool(),
		getCallersTool(),
		getCalleesTool(),
		findFunctionCallChainTool(),
		findDeadCodeTool(),
		getIndexStatusTool(),
		findToolDefinition(),
		callToolDefinition(),
	}
}

// LookupTool finds a tool definition by exact name.
func LookupTool(name string) (ToolDefinition, bool) {
	for _, tool := range LocalToolDefinitions() {
		if tool.Name == name {
			return tool, true
		}
	}
	return ToolDefinition{}, false
}

// ValidateToolArgs checks that args contain no unknown/unsupported parameters
// and include every required field declared in tool.InputSchema.
func ValidateToolArgs(tool ToolDefinition, args map[string]any) error {
	props, _ := tool.InputSchema["properties"].(map[string]any)
	var unknown []string
	for key := range args {
		if _, ok := props[key]; !ok {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("unsupported parameter(s) for %s: %s", tool.Name, strings.Join(unknown, ", "))
	}

	required, _ := tool.InputSchema["required"].([]string)
	for _, req := range required {
		val, ok := args[req]
		if !ok || val == nil {
			return fmt.Errorf("missing required parameter %q for %s", req, tool.Name)
		}
		if s, isStr := val.(string); isStr && strings.TrimSpace(s) == "" {
			return fmt.Errorf("required parameter %q for %s must not be empty", req, tool.Name)
		}
	}
	return nil
}

func fieldsProperty() map[string]any {
	return map[string]any{
		"description": "Optional dot-path field names to include in each returned item (pagination and truth metadata are always preserved).",
		"items": map[string]any{
			"type": "string",
		},
		"maxItems": 64,
		"type":     "array",
	}
}

func findSymbolTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolFindSymbol,
		Description: "Find exact or fuzzy symbol definitions in the local worktree SQLite code graph.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"symbol"},
			"properties": map[string]any{
				"entity_type": map[string]any{
					"description": "Optional single entity type filter",
					"type":        "string",
				},
				"entity_types": map[string]any{
					"description": "Optional entity type filters such as function, class, component, or module",
					"items": map[string]any{
						"type": "string",
					},
					"type": "array",
				},
				"fields": fieldsProperty(),
				"language": map[string]any{
					"description": "Optional language filter",
					"type":        "string",
				},
				"limit": map[string]any{
					"default":     20,
					"description": "Maximum definitions to return",
					"maximum":     200,
					"minimum":     1,
					"type":        "integer",
				},
				"match_mode": map[string]any{
					"default":     "exact",
					"description": "Symbol match mode",
					"enum":        []string{"exact", "fuzzy"},
					"type":        "string",
				},
				"offset": map[string]any{
					"default":     0,
					"description": "Zero-based result offset for paging",
					"maximum":     10000,
					"minimum":     0,
					"type":        "integer",
				},
				"symbol": map[string]any{
					"description": "Symbol name to locate",
					"type":        "string",
				},
			},
		},
	}
}

func findFunctionCallChainTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolFindFunctionCallChain,
		Description: "Find bounded shortest call chains between two functions in the local code graph.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"end": map[string]any{
					"description": "Optional ending function name; use end_entity_id for an exact code graph entity selector",
					"type":        "string",
				},
				"end_entity_id": map[string]any{
					"description": "Optional exact ending code entity ID; avoids ambiguous name resolution when provided",
					"type":        "string",
				},
				"fields": fieldsProperty(),
				"limit": map[string]any{
					"default":     5,
					"description": "Maximum call chains to return (1-50, default 5)",
					"maximum":     50,
					"minimum":     1,
					"type":        "integer",
				},
				"max_depth": map[string]any{
					"default":     5,
					"description": "Maximum chain depth (1-10)",
					"maximum":     10,
					"minimum":     1,
					"type":        "integer",
				},
				"offset": map[string]any{
					"default":     0,
					"description": "Zero-based result offset for paging (0-1000, default 0)",
					"maximum":     1000,
					"minimum":     0,
					"type":        "integer",
				},
				"start": map[string]any{
					"description": "Optional starting function name; use start_entity_id for an exact code graph entity selector",
					"type":        "string",
				},
				"start_entity_id": map[string]any{
					"description": "Optional exact starting code entity ID; avoids ambiguous name resolution when provided",
					"type":        "string",
				},
			},
		},
	}
}

func findDeadCodeTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolFindDeadCode,
		Description: "Find potentially unused functions in the local worktree code graph with explicit static-analysis blind-spot disclosures.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{},
			"properties": map[string]any{
				"exclude_decorated_with": map[string]any{
					"default":     []string{},
					"description": "List of decorator names to exclude from dead code analysis",
					"items": map[string]any{
						"type": "string",
					},
					"type": "array",
				},
				"fields": fieldsProperty(),
				"limit": map[string]any{
					"default":     25,
					"description": "Maximum dead-code candidates to return",
					"maximum":     500,
					"minimum":     1,
					"type":        "integer",
				},
				"offset": map[string]any{
					"default":     0,
					"description": "Zero-based candidate offset for paging; use next_offset from a truncated reply. The candidate scan reads at most 2500 rows, so offsets stop at 2499",
					"maximum":     2499,
					"minimum":     0,
					"type":        "integer",
				},
			},
		},
	}
}

func getIndexStatusTool() ToolDefinition {
	return ToolDefinition{
		Name:        ToolGetIndexStatus,
		Description: "Return the local SQLite code-graph index status, worktree metadata, freshness state, and store counters.",
		InputSchema: map[string]any{
			"type":       "object",
			"required":   []string{},
			"properties": map[string]any{"fields": fieldsProperty()},
		},
	}
}
