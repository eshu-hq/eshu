// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
)

// AdvertisedTools returns the ordered tool definitions advertised by tools/list
// for the given surface mode.
//
//   - core_router (default): detect_changes, get_repo_map, find_symbol,
//     get_callers, get_callees, find_function_call_chain, find_dead_code,
//     find_tool, call_tool (get_index_status stays discoverable via find_tool
//     and callable via call_tool or direct tools/call).
//   - router: find_tool, call_tool only.
//   - full: all 8 local domain tools plus find_tool and call_tool.
func AdvertisedTools(surface Surface) []ToolDefinition {
	all := LocalToolDefinitions()
	switch surface {
	case SurfaceRouter:
		return filterToolsByName(all, map[string]bool{
			ToolFindTool: true,
			ToolCallTool: true,
		})
	case SurfaceFull:
		return all
	case SurfaceCoreRouter:
		return filterToolsByName(all, map[string]bool{
			ToolDetectChanges:         true,
			ToolGetRepoMap:            true,
			ToolFindSymbol:            true,
			ToolGetCallers:            true,
			ToolGetCallees:            true,
			ToolFindFunctionCallChain: true,
			ToolFindDeadCode:          true,
			ToolFindTool:              true,
			ToolCallTool:              true,
		})
	default:
		return filterToolsByName(all, map[string]bool{
			ToolDetectChanges:         true,
			ToolGetRepoMap:            true,
			ToolFindSymbol:            true,
			ToolGetCallers:            true,
			ToolGetCallees:            true,
			ToolFindFunctionCallChain: true,
			ToolFindDeadCode:          true,
			ToolFindTool:              true,
			ToolCallTool:              true,
		})
	}
}

func filterToolsByName(all []ToolDefinition, allowed map[string]bool) []ToolDefinition {
	out := make([]ToolDefinition, 0, len(allowed))
	for _, tool := range all {
		if allowed[tool.Name] {
			out = append(out, tool)
		}
	}
	return out
}

// HandleFindTool executes the local find_tool router call over the local
// domain tool catalog.
func HandleFindTool(args map[string]any) apicontract.ResponseEnvelope {
	query := ""
	if raw, ok := args["query"].(string); ok {
		query = strings.ToLower(strings.TrimSpace(raw))
	}
	limit := 20
	if n, ok := intFromAny(args["limit"]); ok && n > 0 {
		if n > 50 {
			n = 50
		}
		limit = n
	}

	var matches []ToolDefinition
	for _, tool := range LocalToolDefinitions() {
		if tool.Name == ToolFindTool || tool.Name == ToolCallTool {
			continue
		}
		if query == "" ||
			strings.Contains(strings.ToLower(tool.Name), query) ||
			strings.Contains(strings.ToLower(tool.Description), query) {
			matches = append(matches, tool)
		}
	}

	total := len(matches)
	truncated := false
	if len(matches) > limit {
		matches = matches[:limit]
		truncated = true
	}

	data := map[string]any{
		"store":     "sqlite",
		"tools":     matches,
		"total":     total,
		"truncated": truncated,
	}
	if truncated {
		data["next_offset"] = len(matches)
	}

	return apicontract.ResponseEnvelope{
		Data: data,
		Truth: &apicontract.TruthEnvelope{
			Level:      apicontract.TruthLevelExact,
			Capability: "localgraph.find_tool",
			Profile:    apicontract.ProfileLocalLightweight,
			Basis:      apicontract.TruthBasisRuntimeState,
			Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
			Reason:     "in-process local MCP tool catalog",
		},
	}
}

// ExtractCallToolTarget parses and validates the arguments passed to call_tool.
func ExtractCallToolTarget(args map[string]any) (string, map[string]any, error) {
	rawName, ok := args["name"].(string)
	if !ok || strings.TrimSpace(rawName) == "" {
		return "", nil, errors.New("call_tool requires a non-empty string parameter \"name\"")
	}
	name := strings.TrimSpace(rawName)
	if name == ToolCallTool {
		return "", nil, errors.New("call_tool cannot recursively invoke call_tool")
	}

	var forwarded map[string]any
	if rawArgs, exists := args["arguments"]; exists && rawArgs != nil {
		m, ok := rawArgs.(map[string]any)
		if !ok {
			return "", nil, fmt.Errorf("call_tool parameter \"arguments\" must be an object, got %T", rawArgs)
		}
		forwarded = m
	} else {
		forwarded = map[string]any{}
	}
	return name, forwarded, nil
}
