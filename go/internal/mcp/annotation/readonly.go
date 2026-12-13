// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package annotation

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ApplyReadOnly sets the read-only annotations on every definition in tools and
// returns tools. It writes into the given slice, so pass a freshly built one.
// Each definition gets its own hint values.
func ApplyReadOnly(tools []toolcontract.ToolDefinition) []toolcontract.ToolDefinition {
	for i := range tools {
		// One backing array per tool keeps the four hints in one allocation
		// without sharing them between tools.
		hints := &[4]bool{true, false, true, false}
		tools[i].Annotations = &toolcontract.ToolAnnotations{
			Title:           Title(tools[i].Name),
			ReadOnlyHint:    &hints[0],
			DestructiveHint: &hints[1],
			IdempotentHint:  &hints[2],
			OpenWorldHint:   &hints[3],
		}
	}
	return tools
}
