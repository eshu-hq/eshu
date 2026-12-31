// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evaluate verifies end-to-end integration runs against a committed
// goldengate.Snapshot across all four assertion pillars: queue drains, live
// Neo4j graph truth, HTTP/MCP/CLI query truth and parity, and wall-time budget.
//
// All pure assertion semantics delegate directly to
// github.com/eshu-hq/eshu/go/tools/internal/goldengate without forking
// tolerance, correlation, query-shape, or timing evaluation logic.
package evaluate
