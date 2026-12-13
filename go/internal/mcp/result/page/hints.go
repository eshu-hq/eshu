// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package page

import (
	"encoding/json"
	"maps"

	mcpfields "github.com/eshu-hq/eshu/go/internal/mcp/fields"
)

// HintsKey is the data key that carries the narrowing hints.
const HintsKey = "response_hints"

// maxEchoedArgumentBytes bounds the arguments a recommended next call echoes,
// so a large request cannot spend the page's own byte budget.
const maxEchoedArgumentBytes = 2048

// Annotate returns a copy of data with narrowing hints when data says it is
// truncated and carries none yet. It reports false, and returns data, otherwise.
func Annotate(data map[string]any) (map[string]any, bool) {
	if data["truncated"] != true {
		return data, false
	}
	if _, present := data[HintsKey]; present {
		return data, false
	}
	out := maps.Clone(data)
	out[HintsKey] = hints(data)
	return out, true
}

func hints(data map[string]any) map[string]any {
	out := map[string]any{"fields_hint": mcpfields.Hint}
	pagination, _ := data["pagination"].(map[string]any)
	if rollup, ok := pagination["suggested_rollup_tool"].(string); ok && rollup != "" {
		out["suggested_rollup_tool"] = rollup
	}
	return out
}

// nextCall returns the same tool call continued at offset, or false when the
// arguments are too large to echo.
func nextCall(tool string, args map[string]any, offset int) (map[string]any, bool) {
	next := make(map[string]any, len(args)+1)
	maps.Copy(next, args)
	next["offset"] = offset
	encoded, err := json.Marshal(next)
	if err != nil || len(encoded) > maxEchoedArgumentBytes {
		return nil, false
	}
	return map[string]any{"tool": tool, "arguments": next}, true
}
