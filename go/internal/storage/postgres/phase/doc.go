// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package phase persists and queries graph-write readiness rows in
// graph_projection_phase_state, including batched UNNEST/JOIN readiness
// prefetch and transaction-deferred waiting-wake accounting (#7724, #10876,
// #11104, #12299).
package phase
