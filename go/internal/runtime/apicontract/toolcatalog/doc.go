// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package toolcatalog is core's read-only view of the MCP tool catalog that
// the eshu-mcp satellite serves.
//
// The satellite owns MCP transport, tool registration, and request dispatch.
// Core no longer registers, serves, or dispatches MCP tools (#13258 retired
// internal/mcp; #13261 retired internal/query and in-process HTTP dispatch).
// This package embeds the committed tools.generated.json snapshot (tool names,
// descriptions, input schemas, and recorded route metadata) and exposes
// ReadOnlyTools, ToolDefinition, and ToolAnnotations for capability inventory,
// CLI MCP setup checks, and offline contract tests.
//
// The package uses only the standard library and performs no filesystem or
// network I/O at runtime.
package toolcatalog
