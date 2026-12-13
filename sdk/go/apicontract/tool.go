// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

// ToolDefinition describes one MCP tool exposed to clients. It mirrors the
// dependency-neutral toolcontract.ToolDefinition the core MCP server builds
// its tools/list responses from, so a thin client can decode that response
// without importing the core. Tool ordering, routing, dispatch, and
// authorization stay server-side; only the advertised shape is published.
type ToolDefinition struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema any              `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
	// OutputSchema is the optional MCP structured-result schema. A tool that
	// sets it promises structuredContent on every successful result, which
	// MCP clients enforce.
	OutputSchema any `json:"outputSchema,omitempty"`
}

// ToolAnnotations carries the optional MCP tool annotations. They are
// client hints about a tool's behavior, never an authorization control. Each
// hint is a pointer so that an explicit false is sent on the wire.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}
