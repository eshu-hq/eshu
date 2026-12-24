// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package toolcatalog is core's read-only view of the MCP tool surface the
// eshu-mcp satellite serves, plus the in-process dispatch Ask Eshu uses to
// run those tools against the query HTTP handlers directly.
//
// The satellite owns the MCP transport, tool registration, and dispatch
// truth. Core no longer registers or serves MCP tools (#13258 retired
// internal/mcp). What core still needs is narrower: the tool names,
// descriptions, and input schemas (for the Ask engine's provider toolset,
// the capability inventory, and CLI setup verification), and a way for the
// Ask engine to execute a named tool in-process through the same
// authenticated query mux an HTTP caller would hit. Both come from the
// committed tools.generated.json artifact in this package, captured from
// the live registry at extraction time. Each entry also records the HTTP
// route the tool resolves to (method, path template, query keys, and body
// keys), so Resolve can build the inner request without the satellite's
// dispatch table.
//
// Dispatch here is deliberately thin: a bounded child context (30s), one
// synchronous ServeHTTP call, and canonical-envelope parsing. Response
// budgets, result shaping, field filtering, and transport auth are the
// satellite's concerns and are not reproduced here; inner reads still run
// through the full query auth middleware on the supplied handler, so scope
// enforcement is unchanged.
package toolcatalog
