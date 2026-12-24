// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package resultshape names the two wire layouts of an MCP tools/call result
// and carries a connection's choice through a request context.
//
// Dual is the default layout: a text summary, the envelope again as an
// embedded resource, and structuredContent. Structured sends one text summary
// and structuredContent, so a tool result's payload crosses the wire once.
// The package owns only the value, its parsing, and the context carrier.
// Rendering a result and counting it against a response budget belong to the
// eshu-mcp satellite, which serves the MCP transport; core keeps this value
// type because the CLI setup surface and the golden-corpus gate still name
// the shape when they configure or probe that satellite.
package resultshape
