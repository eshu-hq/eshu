// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package observabilityassettools defines tool definitions and pure route
// selection for the MCP fleet observability asset family (#12237):
//   - list_observability_dashboards -> GET /api/v0/observability/dashboards
//   - list_observability_rules      -> GET /api/v0/observability/rules
//   - list_observability_signals    -> GET /api/v0/observability/signals
//
// Route decides whether this package owns a tool and maps decoded arguments to
// a dependency-neutral internal HTTP request without executing it. The parent
// mcp package owns tool registration order, global route fanout, HTTP
// dispatch, authorization, timeouts, response budgets, truth envelopes, and
// telemetry. The query package internal/query/observability/assets owns filter
// validation, opaque cursor verification, grant enforcement, graph bindings,
// and Postgres reads.
package observabilityassettools
