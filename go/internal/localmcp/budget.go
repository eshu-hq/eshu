// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
)

// DefaultResponseByteBudget is the hard 64 KiB cap on serialized MCP tool results.
const DefaultResponseByteBudget = 65536

// RepoMapResponseByteBudget enforces the hard 6,000-byte cap on structured
// get_repo_map MCP tool results (~1,500 estimated tokens at bytes/4).
const RepoMapResponseByteBudget = 6000

// ErrorCodeResponseOverBudget is returned when a non-list or single-row
// payload exceeds the hard MCP response byte budget.
const ErrorCodeResponseOverBudget apicontract.ErrorCode = "mcp_response_over_budget"

// RenderOptions configures how a ResponseEnvelope is serialized into an MCP
// ToolResult under a strict response byte budget.
type RenderOptions struct {
	Shape      resultshape.Mode
	Compact    bool
	ByteBudget int
}

// primaryListKeys lists candidate slice fields eligible for whole-row budget
// truncation in priority order.
var primaryListKeys = []string{
	"items",
	"symbols",
	"callers",
	"callees",
	"chains",
	"candidates",
	"changed_symbols",
	"hubs",
	"clusters",
	"tools",
}

// RenderEnvelope formats env into an MCP ToolResult while enforcing the hard
// response byte budget (default 64 KiB). It returns the rendered result,
// whether a budget cut or over-budget error occurred, and the final marshaled
// byte length of ToolResult.
func RenderEnvelope(toolName string, env apicontract.ResponseEnvelope, opts RenderOptions) (ToolResult, bool, int, error) {
	opts = normalizeRenderOptions(opts)
	if toolName == ToolGetRepoMap && opts.Shape == resultshape.Structured && opts.ByteBudget > RepoMapResponseByteBudget {
		opts.ByteBudget = RepoMapResponseByteBudget
	}

	result, rawLen, err := buildToolResult(toolName, env, opts)
	if err != nil {
		return ToolResult{}, false, 0, fmt.Errorf("render tool result for %s: %w", toolName, err)
	}
	if rawLen <= opts.ByteBudget {
		return result, false, rawLen, nil
	}

	if trimmed, trimmedLen, ok, trimErr := trimListEnvelope(toolName, env, opts); trimErr != nil {
		return ToolResult{}, true, 0, fmt.Errorf("trim tool result for %s: %w", toolName, trimErr)
	} else if ok {
		return trimmed, true, trimmedLen, nil
	}

	errEnv := overBudgetEnvelope(toolName, opts.ByteBudget, rawLen)
	errResult, errLen, err := buildToolResult(toolName, errEnv, opts)
	if err != nil {
		return ToolResult{}, true, 0, fmt.Errorf("render over-budget error for %s: %w", toolName, err)
	}
	return errResult, true, errLen, nil
}

func normalizeRenderOptions(opts RenderOptions) RenderOptions {
	if opts.Shape == "" {
		opts.Shape = resultshape.Structured
	}
	if opts.ByteBudget <= 0 {
		opts.ByteBudget = DefaultResponseByteBudget
	}
	return opts
}

func buildToolResult(toolName string, env apicontract.ResponseEnvelope, opts RenderOptions) (ToolResult, int, error) {
	summary := formatSummaryText(toolName, env, opts.Compact)
	content := []ContentBlock{
		{
			Type: "text",
			Text: summary,
		},
	}

	if opts.Shape == resultshape.Dual {
		envBytes, err := marshalEnvelopeJSON(env, opts.Compact)
		if err != nil {
			return ToolResult{}, 0, fmt.Errorf("marshal envelope resource: %w", err)
		}
		content = append(content, ContentBlock{
			Type: "resource",
			Resource: &EmbeddedResource{
				URI:      "eshu://local/" + toolName,
				MIMEType: apicontract.EnvelopeMIMEType,
				Text:     string(envBytes),
			},
		})
	}

	result := ToolResult{
		Content:           content,
		StructuredContent: env,
		IsError:           env.Error != nil,
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return ToolResult{}, 0, fmt.Errorf("marshal ToolResult: %w", err)
	}
	return result, len(raw), nil
}

func marshalEnvelopeJSON(env apicontract.ResponseEnvelope, compact bool) ([]byte, error) {
	if compact {
		b, err := json.Marshal(env)
		if err != nil {
			return nil, fmt.Errorf("json marshal compact envelope: %w", err)
		}
		return b, nil
	}
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("json marshal indented envelope: %w", err)
	}
	return b, nil
}

func formatSummaryText(toolName string, env apicontract.ResponseEnvelope, compact bool) string {
	if env.Error != nil {
		return fmt.Sprintf("%s error=%s: %s", toolName, env.Error.Code, env.Error.Message)
	}
	level := "unknown"
	truncated := false
	if env.Truth != nil {
		if env.Truth.Level != "" {
			level = string(env.Truth.Level)
		}
		truncated = env.Truth.Truncated
	}
	if compact {
		if truncated {
			return fmt.Sprintf("%s ok truth=%s truncated=true", toolName, level)
		}
		return fmt.Sprintf("%s ok truth=%s", toolName, level)
	}
	if truncated {
		return fmt.Sprintf("Tool %s completed (truth=%s, truncated=true; see structuredContent for rows and next_offset).", toolName, level)
	}
	return fmt.Sprintf("Tool %s completed (truth=%s; see structuredContent).", toolName, level)
}

func trimListEnvelope(toolName string, env apicontract.ResponseEnvelope, opts RenderOptions) (ToolResult, int, bool, error) {
	dataMap, err := toJSONObject(env.Data)
	if err != nil || dataMap == nil {
		return ToolResult{}, 0, false, nil
	}

	listKey, rows := findTrimmableSlice(dataMap)
	if listKey == "" || len(rows) <= 1 {
		return ToolResult{}, 0, false, nil
	}

	origLen := len(rows)
	baseOffset, _ := intFromAny(dataMap["offset"])

	// Binary search for the maximum non-zero row prefix k in [1, origLen-1]
	// that fits within opts.ByteBudget.
	lo, hi := 1, origLen-1
	bestK := 0
	var bestResult ToolResult
	bestLen := 0

	for lo <= hi {
		mid := lo + (hi-lo)/2
		candidate := buildBudgetCutEnvelope(env, dataMap, listKey, rows[:mid], origLen, baseOffset)
		res, size, buildErr := buildToolResult(toolName, candidate, opts)
		if buildErr != nil {
			return ToolResult{}, 0, false, buildErr
		}
		if size <= opts.ByteBudget {
			bestK = mid
			bestResult = res
			bestLen = size
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}

	if bestK == 0 {
		return ToolResult{}, 0, false, nil
	}
	return bestResult, bestLen, true, nil
}

func buildBudgetCutEnvelope(
	orig apicontract.ResponseEnvelope,
	dataMap map[string]any,
	listKey string,
	prefix []any,
	origLen int,
	baseOffset int,
) apicontract.ResponseEnvelope {
	clonedData := maps.Clone(dataMap)
	clonedData[listKey] = prefix
	if _, hasCount := clonedData["count"]; hasCount {
		clonedData["count"] = len(prefix)
	}
	clonedData["truncated"] = true
	clonedData["next_offset"] = baseOffset + len(prefix)

	var truth apicontract.TruthEnvelope
	if orig.Truth != nil {
		truth = *orig.Truth
		if len(orig.Truth.Omissions) > 0 {
			truth.Omissions = append([]apicontract.TruthOmission(nil), orig.Truth.Omissions...)
		}
	} else {
		truth.Profile = apicontract.ProfileLocalLightweight
		truth.Freshness = apicontract.TruthFreshness{State: apicontract.FreshnessFresh}
	}
	truth.Truncated = true
	truth.Level = apicontract.TruthLevelPartial
	truth.Omissions = append(truth.Omissions, apicontract.TruthOmission{
		Section: listKey,
		Detail:  "response_byte_budget",
		Total:   origLen,
	})

	return apicontract.ResponseEnvelope{
		Data:  clonedData,
		Truth: &truth,
		Error: orig.Error,
	}
}

func overBudgetEnvelope(toolName string, budgetBytes, actualBytes int) apicontract.ResponseEnvelope {
	return apicontract.ResponseEnvelope{
		Truth: &apicontract.TruthEnvelope{
			Level:      apicontract.TruthLevelPartial,
			Capability: "localgraph." + toolName,
			Profile:    apicontract.ProfileLocalLightweight,
			Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
			Truncated:  true,
			Reason:     fmt.Sprintf("response exceeded hard %d-byte MCP budget", budgetBytes),
		},
		Error: &apicontract.ErrorEnvelope{
			Code:       ErrorCodeResponseOverBudget,
			Capability: "localgraph." + toolName,
			Message: fmt.Sprintf(
				"response for %s (%d bytes) exceeds the %d-byte MCP response budget; narrow with fields, limit, or max_depth",
				toolName, actualBytes, budgetBytes,
			),
			Details: map[string]any{
				"tool":            toolName,
				"budget_bytes":    budgetBytes,
				"actual_bytes":    actualBytes,
				"narrowing_hints": []string{"fields", "limit", "max_depth"},
			},
		},
	}
}

func toJSONObject(v any) (map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal data to json: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal data object: %w", err)
	}
	return out, nil
}

func findTrimmableSlice(dataMap map[string]any) (string, []any) {
	for _, key := range primaryListKeys {
		if raw, ok := dataMap[key]; ok {
			if slice, isSlice := raw.([]any); isSlice && len(slice) > 1 {
				return key, slice
			}
		}
	}
	return "", nil
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i), true
		}
	}
	return 0, false
}
