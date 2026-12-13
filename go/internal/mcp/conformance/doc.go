// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package conformance gates the MCP tool surface through the real
// mcp.Server transport.
//
// The package holds tests only. They drive POST /mcp/message on a server
// built by mcp.NewServer over a recording fake query API, and check that:
// every mcp.ReadOnlyTools() tool declares bounded list pagination or is on
// the scalar allowlist (backed by an HTTP scalar route) or the shrink-only
// pending ledger; every tool, including find_tool and call_tool, carries
// read-only annotations, the fields projection argument, valid integer
// bounds, and no outputSchema; tools/list pages stay bounded and walk the
// registry in order; and oversized results are paged or refused within the
// 64 KiB response budget.
//
// The pending ledger may only shrink against the git revision named by
// ESHU_PAGINATION_LEDGER_BASE. The budget tests assume the default budget, so
// ESHU_MCP_RESPONSE_BYTE_BUDGET must be unset when they run.
package conformance
